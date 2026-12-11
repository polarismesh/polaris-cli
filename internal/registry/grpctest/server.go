// Package grpctest 提供可编程的内存 PolarisSkill gRPC 服务端（specification v1.9.0-RC1
// skill_manage.PolarisSkillServer），供 registry 的 SDK 集成测试与 e2e 测试使用。
//
// 典型用法（测试中）：
//
//	srv := grpctest.Start(t)                 // 监听 127.0.0.1:0，t.Cleanup 自动关闭
//	srv.SetToken("good-token")               // 要求请求带 x-polaris-token: good-token
//	srv.PutSkill(grpctest.Skill{
//		Namespace: "default", Name: "demo", ActiveVersion: "1.0.0",
//		Versions: []grpctest.Version{{Version: "1.0.0", TopDir: "demo",
//			Files: map[string]string{"SKILL.md": "# demo"}}},
//	})
//	addr := srv.Addr()
//
// 非测试入口（e2e 中以协程或独立进程运行）：
//
//	srv := grpctest.NewServer()
//	addr, err := srv.Listen("127.0.0.1:0")   // 或固定地址
//	go srv.Serve()                           // 阻塞直到 Close
//	defer srv.Close()
//
// 行为约定：
//   - GetSkill：Version 为空返回 activeVersion；Skill 不存在/无 activeVersion/版本不存在 →
//     响应体 code=400202(NotFoundResource)。
//   - GetSkillList：按 namespace、name(精确)、keyword(name/description 子串)、tag 过滤；
//     OrderBy "download_count"/"mtime" 排序（OrderType "asc" 升序，否则降序），默认按 name 升序；
//     Total 为过滤后总数，Offset/Limit 分页（Limit 为 0 表示不限）。服务端不过滤状态与
//     activeVersion（由 SDK 过滤），以便模拟真实服务端的返回。
//   - DownloadSkill：返回 ZIP（按 ChunkSize 分帧）；Version.ZIP 非空时原样返回该字节。
//   - 鉴权：SetToken 非空时校验 metadata x-polaris-token，不匹配默认返回 gRPC Unauthenticated；
//     SetAuthFailureCode 非 0 时改为在响应体返回该 code（如 401004）。
//   - 故障注入：InjectFault(method, &Fault{...}) 对某个方法返回 gRPC 错误或响应体错误码。
package grpctest

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	apimodel "github.com/polarismesh/specification/source/go/api/v1/model"
	sm "github.com/polarismesh/specification/source/go/api/v1/skill_manage"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// 方法名常量，用于 InjectFault / Calls。
const (
	MethodGetSkill      = "GetSkill"
	MethodGetSkillList  = "GetSkillList"
	MethodDownloadSkill = "DownloadSkill"
)

// TokenHeader 是 SDK 发送 token 使用的 gRPC metadata key。
const TokenHeader = "x-polaris-token"

// StatusPublished 是已发布状态（Skill/Version.Status 为空时视为该值）。
const StatusPublished = "published"

// Version 是一个 Skill 版本。
type Version struct {
	Version string
	// Status 为空表示 "published"。非 published 版本 GetSkill 时 SDK 会报 NOT_FOUND。
	Status      string
	Description string
	// Files 是包内文件：相对路径（/ 分隔）→ 内容。生成 ZIP 时按路径排序。
	Files map[string]string
	// Modes 可选：相对路径 → 文件权限（如 0o755 可执行）；默认 0o644。
	Modes map[string]fs.FileMode
	// TopDir 非空时 ZIP 内所有文件放在 "<TopDir>/" 下（模拟带顶层目录的包）。
	TopDir string
	// ZIP 非空时 DownloadSkill 原样返回该字节，忽略 Files/TopDir（用于构造非法包）。
	ZIP []byte
	// ContentDigest 透传到 GetSkill 的 Version.Storage.ContentDigest。
	ContentDigest string
	DownloadCount int64
	ModifyTime    string
}

// Skill 是一个 Skill 定义。
type Skill struct {
	Namespace   string
	Name        string
	Description string
	// Status 为空表示 "published"。
	Status        string
	Tags          []string
	Owner         string
	Scope         string
	ActiveVersion string
	DownloadCount int64
	ModifyTime    string // 用于 mtime 排序（字符串比较），如 "2026-12-01 10:00:00"
	// Versions 按发布顺序排列；最后一个视为 latestVersion。
	Versions []Version
}

// Fault 是注入的错误。GRPC 非 nil 时以 gRPC 错误返回（如 status.Error(codes.Unauthenticated, "x")）；
// 否则 Code 非 0 时在响应体返回该 code 与 Info。
type Fault struct {
	GRPC error
	Code uint32
	Info string
	// Times > 0 表示只生效该次数，之后自动清除；0 表示一直生效。
	Times int
}

// Server 是可编程的 PolarisSkill 服务端，所有方法并发安全。
type Server struct {
	sm.UnimplementedPolarisSkillServer

	mu           sync.Mutex
	token        string
	authCode     uint32
	chunkSize    int
	skills       map[string]*Skill
	faults       map[string]*Fault
	calls        map[string]int
	lastList     *sm.ListSkillsRequest
	lastToken    string
	lis          net.Listener
	grpc         *grpc.Server
	closed       bool
	serveStarted bool
}

// NewServer 创建未监听的服务端。
func NewServer() *Server {
	s := &Server{
		chunkSize: 64 * 1024,
		skills:    map[string]*Skill{},
		faults:    map[string]*Fault{},
		calls:     map[string]int{},
		grpc:      grpc.NewServer(),
	}
	sm.RegisterPolarisSkillServer(s.grpc, s)
	return s
}

// Start 是测试入口：创建服务端并在 127.0.0.1:0 上服务，测试结束时自动关闭。
func Start(t testing.TB) *Server {
	t.Helper()
	s := NewServer()
	if _, err := s.Start(); err != nil {
		t.Fatalf("grpctest: start server: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// Listen 绑定地址（空串表示 "127.0.0.1:0"），返回实际地址 host:port。
func (s *Server) Listen(addr string) (string, error) {
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", errors.New("grpctest: server closed")
	}
	if s.lis != nil {
		return "", errors.New("grpctest: already listening")
	}
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	s.lis = lis
	return lis.Addr().String(), nil
}

// Serve 阻塞式服务，直到 Close；未 Listen 时先监听 127.0.0.1:0。Close 后返回 nil。
func (s *Server) Serve() error {
	s.mu.Lock()
	lis := s.lis
	s.mu.Unlock()
	if lis == nil {
		if _, err := s.Listen(""); err != nil {
			return err
		}
		s.mu.Lock()
		lis = s.lis
		s.mu.Unlock()
	}
	s.mu.Lock()
	if s.serveStarted {
		s.mu.Unlock()
		return errors.New("grpctest: already serving")
	}
	s.serveStarted = true
	s.mu.Unlock()
	err := s.grpc.Serve(lis)
	if errors.Is(err, grpc.ErrServerStopped) {
		return nil
	}
	return err
}

// Start 监听 127.0.0.1:0（若尚未 Listen）并在后台协程中服务，返回地址。
func (s *Server) Start() (string, error) {
	s.mu.Lock()
	needListen := s.lis == nil
	s.mu.Unlock()
	if needListen {
		if _, err := s.Listen(""); err != nil {
			return "", err
		}
	}
	go func() { _ = s.Serve() }()
	return s.Addr(), nil
}

// Addr 返回监听地址；未监听时为空串。
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lis == nil {
		return ""
	}
	return s.lis.Addr().String()
}

// Close 停止服务并释放端口；可重复调用。
func (s *Server) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	lis := s.lis
	started := s.serveStarted
	s.mu.Unlock()
	done := make(chan struct{})
	go func() {
		s.grpc.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		s.grpc.Stop()
	}
	if !started && lis != nil {
		_ = lis.Close()
	}
}

// Stop 是 Close 的别名。
func (s *Server) Stop() { s.Close() }

// SetToken 设置期望的 token；空串表示不校验。
func (s *Server) SetToken(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = token
}

// SetAuthFailureCode 设置 token 不匹配时的响应体 code（如 401004）；0 表示返回 gRPC Unauthenticated。
func (s *Server) SetAuthFailureCode(code uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.authCode = code
}

// SetChunkSize 设置 DownloadSkill 每帧最大字节数（默认 64KiB，SDK 上限 1MiB）。
func (s *Server) SetChunkSize(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n > 0 {
		s.chunkSize = n
	}
}

// PutSkill 新增或整体替换 Skill（深拷贝保存）。
func (s *Server) PutSkill(sk Skill) {
	c := cloneSkill(&sk)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.skills[key(sk.Namespace, sk.Name)] = c
}

// AddVersion 为已有 Skill 追加（或替换同名）版本；activate 为 true 时同时设为 activeVersion。
// Skill 不存在时返回错误。
func (s *Server) AddVersion(namespace, name string, v Version, activate bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sk, ok := s.skills[key(namespace, name)]
	if !ok {
		return fmt.Errorf("grpctest: skill %s/%s not found", namespace, name)
	}
	cv := cloneVersion(v)
	replaced := false
	for i := range sk.Versions {
		if sk.Versions[i].Version == v.Version {
			sk.Versions[i] = cv
			replaced = true
		}
	}
	if !replaced {
		sk.Versions = append(sk.Versions, cv)
	}
	if activate {
		sk.ActiveVersion = v.Version
	}
	return nil
}

// SetActiveVersion 修改 activeVersion（空串表示无 activeVersion）。
func (s *Server) SetActiveVersion(namespace, name, version string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sk, ok := s.skills[key(namespace, name)]
	if !ok {
		return fmt.Errorf("grpctest: skill %s/%s not found", namespace, name)
	}
	sk.ActiveVersion = version
	return nil
}

// RemoveSkill 删除 Skill。
func (s *Server) RemoveSkill(namespace, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.skills, key(namespace, name))
}

// InjectFault 为方法注入错误；f 为 nil 时清除。
func (s *Server) InjectFault(method string, f *Fault) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f == nil {
		delete(s.faults, method)
		return
	}
	c := *f
	s.faults[method] = &c
}

// ClearFaults 清除全部注入的错误。
func (s *Server) ClearFaults() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults = map[string]*Fault{}
}

// Calls 返回某方法被调用的次数（含鉴权失败的调用）。
func (s *Server) Calls(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[method]
}

// LastListRequest 返回最近一次 GetSkillList 请求的副本；无则 nil。
func (s *Server) LastListRequest() *sm.ListSkillsRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastList == nil {
		return nil
	}
	return cloneListRequest(s.lastList)
}

// LastToken 返回最近一次请求携带的 token（用于断言 SDK 确实发送了 token）。
func (s *Server) LastToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastToken
}

// ZIPBytes 返回某版本下载时的 ZIP 字节（与 DownloadSkill 返回一致）。
func (s *Server) ZIPBytes(namespace, name, version string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.findVersion(namespace, name, version)
	if v == nil {
		return nil, fmt.Errorf("grpctest: %s/%s@%s not found", namespace, name, version)
	}
	return packageBytes(v)
}

// ZIPDigest 返回某版本 ZIP 的 sha256 hex（应等于 SDK InstalledSkill.Digest）。
func (s *Server) ZIPDigest(namespace, name, version string) (string, error) {
	b, err := s.ZIPBytes(namespace, name, version)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// BuildZIP 按 Files/Modes/TopDir 生成确定性的 ZIP（文件按路径排序、固定修改时间）。
func BuildZIP(files map[string]string, modes map[string]fs.FileMode, topDir string) ([]byte, error) {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	mtime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, p := range paths {
		name := strings.TrimPrefix(p, "/")
		if topDir != "" {
			name = strings.TrimSuffix(topDir, "/") + "/" + name
		}
		h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: mtime}
		mode := fs.FileMode(0o644)
		if m, ok := modes[p]; ok {
			mode = m
		}
		h.SetMode(mode)
		fw, err := w.CreateHeader(h)
		if err != nil {
			return nil, err
		}
		if _, err := fw.Write([]byte(files[p])); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ---- PolarisSkillServer 实现 ----

// GetSkill 实现 sm.PolarisSkillServer。
func (s *Server) GetSkill(ctx context.Context, r *sm.GetSkillRequest) (*sm.GetSkillResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rej := s.precheck(ctx, MethodGetSkill); rej != nil {
		if rej.err != nil {
			return nil, rej.err
		}
		return &sm.GetSkillResponse{Code: rej.code, Info: rej.info}, nil
	}
	sk, ok := s.skills[key(r.GetNamespace(), r.GetName())]
	if !ok {
		return notFoundGet("skill not found"), nil
	}
	ver := r.GetVersion()
	if ver == "" {
		ver = sk.ActiveVersion
	}
	if ver == "" {
		return notFoundGet("skill has no active version"), nil
	}
	v := sk.version(ver)
	if v == nil {
		return notFoundGet("version not found"), nil
	}
	return &sm.GetSkillResponse{
		Code:     uint32(apimodel.Code_ExecuteSuccess),
		Info:     "execute success",
		Resource: sk.resource(),
		Version: &sm.SkillResourceVersion{
			Name: sk.Name, Namespace: sk.Namespace, Version: v.Version,
			Description: v.Description, Status: statusOr(v.Status),
			Storage:       &sm.StorageInfo{Provider: "skill_native", ContentDigest: v.ContentDigest, Files: sortedKeys(v.Files)},
			DownloadCount: v.DownloadCount, ModifyTime: v.ModifyTime,
		},
		Content: v.Files["SKILL.md"],
	}, nil
}

// GetSkillList 实现 sm.PolarisSkillServer。
func (s *Server) GetSkillList(ctx context.Context, r *sm.ListSkillsRequest) (*sm.ListSkillsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastList = cloneListRequest(r)
	if rej := s.precheck(ctx, MethodGetSkillList); rej != nil {
		if rej.err != nil {
			return nil, rej.err
		}
		return &sm.ListSkillsResponse{Code: rej.code, Info: rej.info}, nil
	}
	var matched []*Skill
	for _, sk := range s.skills {
		if sk.Namespace != r.GetNamespace() {
			continue
		}
		if r.GetName() != "" && sk.Name != r.GetName() {
			continue
		}
		if kw := r.GetKeyword(); kw != "" && !strings.Contains(sk.Name, kw) && !strings.Contains(sk.Description, kw) {
			continue
		}
		if tag := r.GetTag(); tag != "" && !containsString(sk.Tags, tag) {
			continue
		}
		matched = append(matched, sk)
	}
	asc := strings.EqualFold(r.GetOrderType(), "asc")
	sort.SliceStable(matched, func(i, j int) bool {
		a, b := matched[i], matched[j]
		switch r.GetOrderBy() {
		case "download_count":
			if a.DownloadCount != b.DownloadCount {
				if asc {
					return a.DownloadCount < b.DownloadCount
				}
				return a.DownloadCount > b.DownloadCount
			}
		case "mtime":
			if a.ModifyTime != b.ModifyTime {
				if asc {
					return a.ModifyTime < b.ModifyTime
				}
				return a.ModifyTime > b.ModifyTime
			}
		}
		return a.Name < b.Name
	})
	total := len(matched)
	start := int(r.GetOffset())
	if start > total {
		start = total
	}
	end := total
	if l := int(r.GetLimit()); l > 0 && start+l < end {
		end = start + l
	}
	resp := &sm.ListSkillsResponse{Code: uint32(apimodel.Code_ExecuteSuccess), Info: "execute success", Total: uint32(total)}
	for _, sk := range matched[start:end] {
		resp.Resources = append(resp.Resources, sk.resource())
	}
	return resp, nil
}

// DownloadSkill 实现 sm.PolarisSkillServer。
func (s *Server) DownloadSkill(r *sm.DownloadSkillRequest, stream sm.PolarisSkill_DownloadSkillServer) error {
	s.mu.Lock()
	if rej := s.precheck(stream.Context(), MethodDownloadSkill); rej != nil {
		s.mu.Unlock()
		if rej.err != nil {
			return rej.err
		}
		return stream.Send(&sm.DownloadSkillResponse{Code: rej.code, Info: rej.info})
	}
	nf := &sm.DownloadSkillResponse{Code: uint32(apimodel.Code_NotFoundResource), Info: "not found"}
	sk, ok := s.skills[key(r.GetNamespace(), r.GetName())]
	if !ok {
		s.mu.Unlock()
		return stream.Send(nf)
	}
	ver := r.GetVersion()
	if ver == "" {
		ver = sk.ActiveVersion
	}
	v := sk.version(ver)
	if v == nil || !strings.EqualFold(statusOr(v.Status), StatusPublished) {
		s.mu.Unlock()
		return stream.Send(nf)
	}
	data, err := packageBytes(v)
	chunk := s.chunkSize
	version := v.Version
	filename := sk.Name + "-" + version + ".zip"
	s.mu.Unlock()
	if err != nil {
		return status.Errorf(codes.Internal, "build zip: %v", err)
	}
	for off := 0; off < len(data) || off == 0; off += chunk {
		end := off + chunk
		if end > len(data) {
			end = len(data)
		}
		msg := &sm.DownloadSkillResponse{Code: uint32(apimodel.Code_ExecuteSuccess), Version: version, ZipChunk: data[off:end]}
		if off == 0 {
			msg.ContentType = "application/zip"
			msg.Filename = filename
			msg.TotalSize = int64(len(data))
		}
		if err := stream.Send(msg); err != nil {
			return err
		}
		if end >= len(data) {
			break
		}
	}
	return nil
}

// rejection 表示请求被拒绝：err 非 nil 时返回 gRPC 错误，否则返回带 code/info 的响应体。
type rejection struct {
	err  error
	code uint32
	info string
}

// precheck 记录调用、校验 token、应用注入的错误。调用方须持有 s.mu。
func (s *Server) precheck(ctx context.Context, method string) *rejection {
	s.calls[method]++
	md, _ := metadata.FromIncomingContext(ctx)
	got := ""
	if v := md.Get(TokenHeader); len(v) > 0 {
		got = v[0]
	}
	s.lastToken = got
	if s.token != "" && got != s.token {
		if s.authCode != 0 {
			return &rejection{code: s.authCode, info: "invalid token"}
		}
		return &rejection{err: status.Error(codes.Unauthenticated, "invalid token")}
	}
	if f, ok := s.faults[method]; ok {
		if f.Times > 0 {
			f.Times--
			if f.Times == 0 {
				delete(s.faults, method)
			}
		}
		if f.GRPC != nil {
			return &rejection{err: f.GRPC}
		}
		if f.Code != 0 {
			return &rejection{code: f.Code, info: f.Info}
		}
	}
	return nil
}

func (s *Server) findVersion(namespace, name, version string) *Version {
	sk, ok := s.skills[key(namespace, name)]
	if !ok {
		return nil
	}
	if version == "" {
		version = sk.ActiveVersion
	}
	return sk.version(version)
}

func (sk *Skill) version(v string) *Version {
	for i := range sk.Versions {
		if sk.Versions[i].Version == v {
			return &sk.Versions[i]
		}
	}
	return nil
}

func (sk *Skill) resource() *sm.SkillResource {
	r := &sm.SkillResource{
		Name: sk.Name, Namespace: sk.Namespace, Description: sk.Description,
		Status: statusOr(sk.Status), Tags: append([]string(nil), sk.Tags...),
		Owner: sk.Owner, Scope: sk.Scope, DownloadCount: sk.DownloadCount, ModifyTime: sk.ModifyTime,
	}
	latest := ""
	if n := len(sk.Versions); n > 0 {
		latest = sk.Versions[n-1].Version
	}
	if sk.ActiveVersion != "" || latest != "" {
		r.VersionInfo = &sm.VersionInfo{ActiveVersion: sk.ActiveVersion, LatestVersion: latest, TotalVersions: int32(len(sk.Versions))}
	}
	return r
}

func packageBytes(v *Version) ([]byte, error) {
	if len(v.ZIP) > 0 {
		return append([]byte(nil), v.ZIP...), nil
	}
	return BuildZIP(v.Files, v.Modes, v.TopDir)
}

func notFoundGet(info string) *sm.GetSkillResponse {
	return &sm.GetSkillResponse{Code: uint32(apimodel.Code_NotFoundResource), Info: info}
}

func statusOr(s string) string {
	if s == "" {
		return StatusPublished
	}
	return s
}

func key(namespace, name string) string { return namespace + "/" + name }

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func cloneSkill(sk *Skill) *Skill {
	c := *sk
	c.Tags = append([]string(nil), sk.Tags...)
	c.Versions = make([]Version, 0, len(sk.Versions))
	for _, v := range sk.Versions {
		c.Versions = append(c.Versions, cloneVersion(v))
	}
	return &c
}

func cloneVersion(v Version) Version {
	c := v
	c.Files = make(map[string]string, len(v.Files))
	for k, x := range v.Files {
		c.Files[k] = x
	}
	if v.Modes != nil {
		c.Modes = make(map[string]fs.FileMode, len(v.Modes))
		for k, x := range v.Modes {
			c.Modes[k] = x
		}
	}
	c.ZIP = append([]byte(nil), v.ZIP...)
	return c
}

func cloneListRequest(r *sm.ListSkillsRequest) *sm.ListSkillsRequest {
	return &sm.ListSkillsRequest{
		Namespace: r.GetNamespace(), Name: r.GetName(), Tag: r.GetTag(), Owner: r.GetOwner(),
		Scope: r.GetScope(), Keyword: r.GetKeyword(), OrderBy: r.GetOrderBy(), OrderType: r.GetOrderType(),
		Offset: r.GetOffset(), Limit: r.GetLimit(),
	}
}
