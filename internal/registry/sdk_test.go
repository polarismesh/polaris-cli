package registry_test

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/polarismesh/polaris-cli/internal/config"
	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/registry"
	"github.com/polarismesh/polaris-cli/internal/registry/grpctest"
)

const (
	goodToken = "tok-GOOD-7f3a9c1e"
	badToken  = "tok-BAD-0b8d2e44"
	ns        = "default"
)

// SDK 日志是进程级全局配置（registry.New 内 sync.Once），所有用例共用一个日志目录，
// 避免日志写进已被 t.TempDir 清理的目录。
var sharedLogDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "polaris-cli-sdk-test-logs-")
	if err != nil {
		panic(err)
	}
	sharedLogDir = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func resolved(t *testing.T, addr, token string) *config.Resolved {
	t.Helper()
	home := t.TempDir()
	return &config.Resolved{
		Home:            home,
		ConfigPath:      filepath.Join(home, "config.yaml"),
		SkillAddress:    addr,
		DiscoverAddress: "127.0.0.1:1",
		Token:           token,
		Namespace:       ns,
		SkillsDir:       filepath.Join(home, "skills"),
		CacheDir:        filepath.Join(home, "cache"),
		SDKDataDir:      filepath.Join(home, "sdk"),
		LogDir:          sharedLogDir,
		LoggedIn:        true,
	}
}

func newClient(t *testing.T, addr, token string) (registry.Client, *config.Resolved) {
	t.Helper()
	cfg := resolved(t, addr, token)
	c, err := registry.New(cfg, registry.Options{})
	if err != nil {
		t.Fatalf("registry.New: %v", err)
	}
	t.Cleanup(c.Close)
	return c, cfg
}

func demoSkill(name, active string, versions ...grpctest.Version) grpctest.Skill {
	return grpctest.Skill{Namespace: ns, Name: name, Description: "desc of " + name, ActiveVersion: active, Versions: versions}
}

func ver(v, topDir string) grpctest.Version {
	return grpctest.Version{Version: v, TopDir: topDir, ContentDigest: "digest-" + v, Files: map[string]string{
		"SKILL.md":       "# skill " + v,
		"scripts/run.sh": "echo " + v,
	}, Modes: map[string]os.FileMode{"scripts/run.sh": 0o755}}
}

func startServer(t *testing.T) *grpctest.Server {
	srv := grpctest.Start(t)
	srv.SetToken(goodToken)
	srv.PutSkill(demoSkill("demo", "1.0.0", ver("1.0.0", "demo"), ver("1.1.0", "demo")))
	return srv
}

// assertErr 断言错误码、SDKCode，并确认消息中不含任何 token。
func assertErr(t *testing.T, err error, code errs.Code, sdkCode string) *errs.Error {
	t.Helper()
	var e *errs.Error
	if !errors.As(err, &e) {
		t.Fatalf("want *errs.Error %s, got %T %v", code, err, err)
	}
	if e.Code != code {
		t.Fatalf("code = %s, want %s (%v)", e.Code, code, e)
	}
	if sdkCode != "" && e.SDKCode != sdkCode {
		t.Fatalf("sdkCode = %q, want %q (%v)", e.SDKCode, sdkCode, e)
	}
	for _, tok := range []string{goodToken, badToken} {
		if strings.Contains(e.Error(), tok) || strings.Contains(e.Hint, tok) {
			t.Fatalf("error leaks token: %v", e)
		}
	}
	return e
}

func TestNewRequiresLogin(t *testing.T) {
	cfg := resolved(t, "127.0.0.1:1", "")
	cfg.LoggedIn = false
	_, err := registry.New(cfg, registry.Options{})
	assertErr(t, err, errs.CodeNotLoggedIn, "")
	_, err = registry.New(nil, registry.Options{})
	assertErr(t, err, errs.CodeNotLoggedIn, "")
}

func TestPingAndTokenSent(t *testing.T) {
	srv := startServer(t)
	c, _ := newClient(t, srv.Addr(), goodToken)
	if err := c.Ping(ns); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if srv.LastToken() != goodToken {
		t.Fatalf("server saw token %q", srv.LastToken())
	}
	if r := srv.LastListRequest(); r == nil || r.GetLimit() != 1 || r.GetNamespace() != ns {
		t.Fatalf("ping request = %v", r)
	}
}

func TestAuthFailedGRPC(t *testing.T) {
	srv := startServer(t)
	c, _ := newClient(t, srv.Addr(), badToken)
	e := assertErr(t, c.Ping(ns), errs.CodeAuthFailed, "2007")
	if e.Hint == "" {
		t.Fatal("expected hint for AUTH_FAILED")
	}
	_, err := c.Resolve(ns, "demo", "")
	assertErr(t, err, errs.CodeAuthFailed, "2007")
	_, err = c.Fetch(ns, "demo", "1.0.0", t.TempDir())
	assertErr(t, err, errs.CodeAuthFailed, "2007")

	// gRPC PermissionDenied 同样是 AUTH_FAILED
	srv.SetToken("")
	srv.InjectFault(grpctest.MethodGetSkillList, &grpctest.Fault{GRPC: status.Error(codes.PermissionDenied, "denied")})
	assertErr(t, c.Ping(ns), errs.CodeAuthFailed, "2007")
}

func TestAuthFailedResponseCode(t *testing.T) {
	srv := startServer(t)
	srv.SetAuthFailureCode(401004)
	c, _ := newClient(t, srv.Addr(), badToken)
	assertErr(t, c.Ping(ns), errs.CodeAuthFailed, "1006")

	srv.SetToken("")
	for _, code := range []uint32{400102, 401001, 401003, 401004, 403001, 403002} {
		srv.InjectFault(grpctest.MethodGetSkill, &grpctest.Fault{Code: code, Info: "auth"})
		_, err := c.Resolve(ns, "demo", "")
		e := assertErr(t, err, errs.CodeAuthFailed, "")
		if e.SDKCode != "1006" {
			t.Fatalf("code %d: sdkCode = %q", code, e.SDKCode)
		}
	}
	// 非鉴权类的服务端错误 → SERVER_ERROR
	srv.InjectFault(grpctest.MethodGetSkill, &grpctest.Fault{Code: 400103, Info: "bad param"})
	_, err := c.Resolve(ns, "demo", "")
	assertErr(t, err, errs.CodeServer, "1006")
	srv.InjectFault(grpctest.MethodGetSkill, &grpctest.Fault{Code: 500000, Info: "boom"})
	_, err = c.Resolve(ns, "demo", "")
	assertErr(t, err, errs.CodeServer, "1016")
	// gRPC Internal → SERVER_ERROR
	srv.InjectFault(grpctest.MethodGetSkill, &grpctest.Fault{GRPC: status.Error(codes.Internal, "x")})
	_, err = c.Resolve(ns, "demo", "")
	assertErr(t, err, errs.CodeServer, "")
}

func TestNotFound(t *testing.T) {
	srv := startServer(t)
	c, _ := newClient(t, srv.Addr(), goodToken)
	_, err := c.Resolve(ns, "nope", "")
	assertErr(t, err, errs.CodeNotFound, "1026")
	_, err = c.Resolve(ns, "demo", "9.9.9")
	assertErr(t, err, errs.CodeNotFound, "1026")
	_, err = c.Fetch(ns, "nope", "1.0.0", t.TempDir())
	assertErr(t, err, errs.CodeNotFound, "1026")

	srv.InjectFault(grpctest.MethodGetSkill, &grpctest.Fault{GRPC: status.Error(codes.NotFound, "gone")})
	_, err = c.Resolve(ns, "demo", "")
	assertErr(t, err, errs.CodeNotFound, "1026")

	// 未发布版本 → NOT_FOUND
	if err := srv.AddVersion(ns, "demo", grpctest.Version{Version: "2.0.0", Status: "draft",
		Files: map[string]string{"SKILL.md": "x"}}, false); err != nil {
		t.Fatal(err)
	}
	srv.ClearFaults()
	_, err = c.Resolve(ns, "demo", "2.0.0")
	assertErr(t, err, errs.CodeNotFound, "1026")
}

func TestNetworkUnreachable(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := lis.Addr().String()
	_ = lis.Close()
	c, _ := newClient(t, addr, goodToken)
	start := time.Now()
	e := assertErr(t, c.Ping(ns), errs.CodeNetwork, "1007")
	if e.Hint == "" || !strings.Contains(e.Hint, addr) {
		t.Fatalf("hint = %q", e.Hint)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("network error took %v", d)
	}
}

func TestSearchPaginationAndMapping(t *testing.T) {
	srv := startServer(t)
	srv.RemoveSkill(ns, "demo")
	for i, name := range []string{"alpha", "bravo", "charlie", "delta", "echo"} {
		sk := demoSkill(name, "1.0.0", ver("1.0.0", ""), ver("1.2.0", ""))
		sk.Tags = []string{"t" + name}
		sk.Owner = "owner-" + name
		sk.Scope = "PUBLIC"
		sk.DownloadCount = int64(10 * (i + 1))
		sk.ModifyTime = "2026-12-0" + string(rune('1'+i))
		srv.PutSkill(sk)
	}
	// 无 activeVersion 的条目由 SDK 过滤，但计入服务端 Total
	srv.PutSkill(demoSkill("zulu", "", ver("0.1.0", "")))
	srv.PutSkill(grpctest.Skill{Namespace: "other", Name: "alpha", ActiveVersion: "1.0.0", Versions: []grpctest.Version{ver("1.0.0", "")}})

	c, _ := newClient(t, srv.Addr(), goodToken)
	res, err := c.Search(registry.SearchRequest{Namespace: ns, Offset: 2, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 6 || len(res.Items) != 2 || res.Items[0].Name != "charlie" || res.Items[1].Name != "delta" {
		t.Fatalf("page = %+v", res)
	}
	got := res.Items[0]
	want := registry.SkillSummary{Namespace: ns, Name: "charlie", Description: "desc of charlie", Tags: []string{"tcharlie"},
		ActiveVersion: "1.0.0", LatestVersion: "1.2.0", Owner: "owner-charlie", Scope: "PUBLIC", DownloadCount: 30, ModifyTime: "2026-12-03"}
	if got.Namespace != want.Namespace || got.Name != want.Name || got.Description != want.Description ||
		len(got.Tags) != 1 || got.Tags[0] != want.Tags[0] || got.ActiveVersion != want.ActiveVersion ||
		got.LatestVersion != want.LatestVersion || got.Owner != want.Owner || got.Scope != want.Scope ||
		got.DownloadCount != want.DownloadCount || got.ModifyTime != want.ModifyTime {
		t.Fatalf("item = %+v\nwant %+v", got, want)
	}

	// 最后一页：zulu 被 SDK 过滤
	res, err = c.Search(registry.SearchRequest{Namespace: ns, Offset: 4, Limit: 2})
	if err != nil || res.Total != 6 || len(res.Items) != 1 || res.Items[0].Name != "echo" {
		t.Fatalf("last page = %+v, %v", res, err)
	}
	// 越界页：空 items（非 nil）
	res, err = c.Search(registry.SearchRequest{Namespace: ns, Offset: 100, Limit: 2})
	if err != nil || res.Items == nil || len(res.Items) != 0 {
		t.Fatalf("empty page = %+v, %v", res, err)
	}

	// 参数透传 + 排序
	res, err = c.Search(registry.SearchRequest{Namespace: ns, Keyword: "e", Tag: "techo", OrderBy: "download_count", OrderType: "desc", Limit: 20})
	if err != nil || len(res.Items) != 1 || res.Items[0].Name != "echo" {
		t.Fatalf("filtered = %+v, %v", res, err)
	}
	r := srv.LastListRequest()
	if r.GetKeyword() != "e" || r.GetTag() != "techo" || r.GetOrderBy() != "download_count" || r.GetOrderType() != "desc" || r.GetLimit() != 20 {
		t.Fatalf("request = %v", r)
	}
	res, err = c.Search(registry.SearchRequest{Namespace: ns, OrderBy: "download_count", OrderType: "desc", Limit: 2})
	if err != nil || len(res.Items) != 2 || res.Items[0].Name != "echo" || res.Items[1].Name != "delta" {
		t.Fatalf("sorted = %+v, %v", res, err)
	}

	_, err = c.Search(registry.SearchRequest{Namespace: "bad/ns"})
	assertErr(t, err, errs.CodeInvalidArgument, "")
}

func TestResolve(t *testing.T) {
	srv := startServer(t)
	c, _ := newClient(t, srv.Addr(), goodToken)
	v, err := c.Resolve(ns, "demo", "")
	if err != nil {
		t.Fatal(err)
	}
	if v.Version != "1.0.0" || v.ActiveVersion != "1.0.0" || v.ContentDigest != "digest-1.0.0" ||
		v.Namespace != ns || v.Name != "demo" || v.Description != "desc of demo" {
		t.Fatalf("latest = %+v", v)
	}
	v, err = c.Resolve(ns, "demo", "1.1.0")
	if err != nil || v.Version != "1.1.0" || v.ActiveVersion != "1.0.0" || v.ContentDigest != "digest-1.1.0" {
		t.Fatalf("explicit = %+v, %v", v, err)
	}
	if err := srv.SetActiveVersion(ns, "demo", "1.1.0"); err != nil {
		t.Fatal(err)
	}
	if v, err = c.Resolve(ns, "demo", ""); err != nil || v.Version != "1.1.0" {
		t.Fatalf("after publish = %+v, %v", v, err)
	}
	// 无 ContentDigest 时为空
	if err := srv.AddVersion(ns, "demo", grpctest.Version{Version: "1.2.0", Files: map[string]string{"SKILL.md": "x"}}, false); err != nil {
		t.Fatal(err)
	}
	if v, err = c.Resolve(ns, "demo", "1.2.0"); err != nil || v.ContentDigest != "" {
		t.Fatalf("no digest = %+v, %v", v, err)
	}
	for _, bad := range [][2]string{{"a/b", ""}, {"..", ""}, {"demo", "1.0@x"}, {" demo", ""}, {"de\x01mo", ""}} {
		_, err = c.Resolve(ns, bad[0], bad[1])
		assertErr(t, err, errs.CodeInvalidArgument, "")
	}
}

func TestFetchRootDir(t *testing.T) {
	srv := startServer(t)
	srv.SetChunkSize(100) // 多帧下载
	srv.PutSkill(demoSkill("flat", "1.0.0", ver("1.0.0", "")))
	c, cfg := newClient(t, srv.Addr(), goodToken)

	cases := []struct {
		name, topDir string
	}{{"demo", "demo"}, {"flat", ""}}
	for _, tc := range cases {
		pkg, err := c.Fetch(ns, tc.name, "1.0.0", cfg.CacheDir)
		if err != nil {
			t.Fatalf("%s: Fetch: %v", tc.name, err)
		}
		if !filepath.IsAbs(pkg.RootDir) {
			t.Fatalf("%s: RootDir not absolute: %s", tc.name, pkg.RootDir)
		}
		if tc.topDir != "" && filepath.Base(pkg.RootDir) != tc.topDir {
			t.Fatalf("%s: RootDir = %s, want .../%s", tc.name, pkg.RootDir, tc.topDir)
		}
		if tc.topDir == "" {
			if _, err := os.Stat(filepath.Join(pkg.RootDir, ".polaris-skill.json")); err != nil {
				t.Fatalf("%s: RootDir should be SDK install dir: %v", tc.name, err)
			}
		}
		realCache, _ := filepath.EvalSymlinks(cfg.CacheDir)
		if !strings.HasPrefix(pkg.RootDir, realCache+string(filepath.Separator)) {
			t.Fatalf("%s: RootDir %s not under cache %s", tc.name, pkg.RootDir, realCache)
		}
		b, err := os.ReadFile(filepath.Join(pkg.RootDir, "SKILL.md"))
		if err != nil || string(b) != "# skill 1.0.0" {
			t.Fatalf("%s: SKILL.md = %q, %v", tc.name, b, err)
		}
		st, err := os.Stat(filepath.Join(pkg.RootDir, "scripts", "run.sh"))
		if err != nil || st.Mode().Perm()&0o100 == 0 {
			t.Fatalf("%s: run.sh mode = %v, %v", tc.name, st, err)
		}
		wantDigest, _ := srv.ZIPDigest(ns, tc.name, "1.0.0")
		if pkg.Digest != wantDigest || pkg.Version != "1.0.0" || pkg.Name != tc.name || pkg.Namespace != ns || pkg.CacheHit {
			t.Fatalf("%s: pkg = %+v (want digest %s)", tc.name, pkg, wantDigest)
		}
		again, err := c.Fetch(ns, tc.name, "1.0.0", cfg.CacheDir)
		if err != nil || !again.CacheHit || again.RootDir != pkg.RootDir || again.Digest != pkg.Digest {
			t.Fatalf("%s: second fetch = %+v, %v", tc.name, again, err)
		}
	}
	if got := srv.Calls(grpctest.MethodDownloadSkill); got != 2 {
		t.Fatalf("download calls = %d, want 2 (cache hits must not download)", got)
	}

	_, err := c.Fetch(ns, "demo", "", cfg.CacheDir)
	assertErr(t, err, errs.CodeInvalidArgument, "")
	_, err = c.Fetch(ns, "demo", "1.0.0", "")
	assertErr(t, err, errs.CodeInvalidArgument, "")
}

func TestFetchPackageInvalid(t *testing.T) {
	srv := startServer(t)
	noSkillMD, err := grpctest.BuildZIP(map[string]string{"README.md": "x"}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	srv.PutSkill(demoSkill("broken", "1.0.0", grpctest.Version{Version: "1.0.0", ZIP: noSkillMD}))
	srv.PutSkill(demoSkill("garbage", "1.0.0", grpctest.Version{Version: "1.0.0", ZIP: []byte("not a zip")}))
	c, cfg := newClient(t, srv.Addr(), goodToken)
	_, err = c.Fetch(ns, "broken", "1.0.0", cfg.CacheDir)
	assertErr(t, err, errs.CodePackageInvalid, "1027")
	_, err = c.Fetch(ns, "garbage", "1.0.0", cfg.CacheDir)
	assertErr(t, err, errs.CodePackageInvalid, "1027")

	// 下载阶段注入鉴权错误（GetSkill 正常）
	srv.InjectFault(grpctest.MethodDownloadSkill, &grpctest.Fault{GRPC: status.Error(codes.Unauthenticated, "no")})
	_, err = c.Fetch(ns, "demo", "1.1.0", cfg.CacheDir)
	assertErr(t, err, errs.CodeAuthFailed, "2007")
}

func TestCloseIdempotent(t *testing.T) {
	srv := startServer(t)
	c, _ := newClient(t, srv.Addr(), goodToken)
	c.Close()
	c.Close()
	assertErr(t, c.Ping(ns), errs.CodeInternal, "")
}

func TestNoFilesInCwd(t *testing.T) {
	srv := startServer(t)
	cwd := t.TempDir()
	t.Chdir(cwd)
	cfg := resolved(t, srv.Addr(), goodToken)
	c, err := registry.New(cfg, registry.Options{Verbose: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Ping(ns); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Search(registry.SearchRequest{Namespace: ns, Limit: 10}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Resolve(ns, "demo", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Fetch(ns, "demo", "1.0.0", cfg.CacheDir); err != nil {
		t.Fatal(err)
	}
	_, _ = c.Resolve(ns, "missing", "")
	c.Close()
	entries, err := os.ReadDir(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("SDK created files in cwd: %v", names)
	}
	// 持久化目录被重定向到 <Home>/sdk
	if _, err := os.Stat(filepath.Join(cfg.SDKDataDir, "skill")); err != nil {
		t.Fatalf("sdk dir: %v", err)
	}
	// SDK 日志中不得出现 token 原文
	logFiles := 0
	_ = filepath.Walk(sharedLogDir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		logFiles++
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), goodToken) || strings.Contains(string(b), badToken) {
			t.Errorf("token found in SDK log %s", p)
		}
		return nil
	})
	if logFiles == 0 {
		t.Errorf("no SDK log files written to %s", sharedLogDir)
	}
}

func TestValidateSegment(t *testing.T) {
	for _, ok := range []string{"demo", "1.0.0", "a-b_c", "中文"} {
		if err := registry.ValidateSegment("name", ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", " a", "a ", ".", "..", "a/b", `a\b`, "a:b", "a@b", "a\nb", "a\x7fb"} {
		if errs.CodeOf(registry.ValidateSegment("name", bad)) != errs.CodeInvalidArgument {
			t.Errorf("%q: expected INVALID_ARGUMENT", bad)
		}
	}
}
