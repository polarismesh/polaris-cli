package registry

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/polarismesh/polaris-go/api"
	sdkconfig "github.com/polarismesh/polaris-go/pkg/config"
	"github.com/polarismesh/polaris-go/pkg/model"
	apimodel "github.com/polarismesh/specification/source/go/api/v1/model"

	"github.com/polarismesh/polaris-cli/internal/config"
	"github.com/polarismesh/polaris-cli/internal/errs"
)

// Options 是创建 SDK Client 的附加选项。
type Options struct {
	// Verbose 为 true 时 SDK 日志级别为 debug（日志仍写 cfg.LogDir，不写 stdout）。
	Verbose bool
}

// SDK 日志配置是进程级全局状态，只允许配置一次（以第一次 New 的 LogDir/级别为准）。
var (
	loggerOnce sync.Once
	loggerErr  error
)

// authServerCodes 是服务端响应体中表示鉴权失败的 code，统一映射为 AUTH_FAILED。
var authServerCodes = map[uint32]bool{
	uint32(apimodel.Code_InvalidUserToken):       true, // 400102
	uint32(apimodel.Code_NotAllowedAccess):       true, // 401001
	uint32(apimodel.Code_TokenDisabled):          true, // 401003
	uint32(apimodel.Code_TokenNotExisted):        true, // 401004
	uint32(apimodel.Code_AuthTokenForbidden):     true, // 403001
	uint32(apimodel.Code_OperationRoleForbidden): true, // 403002
}

// New 基于 polaris-go v1.8.0 SkillAPI 创建 Client。
// 要求 cfg.LoggedIn 为 true，否则返回 NOT_LOGGED_IN。
func New(cfg *config.Resolved, opts Options) (Client, error) {
	if cfg == nil || !cfg.LoggedIn {
		return nil, errs.New(errs.CodeNotLoggedIn, "not logged in: skill address, discover address and token are required").
			WithHint("run 'polaris-cli login --server <host>'")
	}
	if cfg.SDKDataDir == "" || cfg.LogDir == "" {
		return nil, errs.New(errs.CodeInternal, "SDK data dir and log dir must be set")
	}
	dirs := []string{
		cfg.LogDir,
		filepath.Join(cfg.SDKDataDir, "skill"),
		filepath.Join(cfg.SDKDataDir, "backup"),
		filepath.Join(cfg.SDKDataDir, "config"),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, errs.Wrap(errs.CodeDisk, err, "create SDK dir %s", d)
		}
	}

	loggerOnce.Do(func() {
		level := api.InfoLog
		if opts.Verbose {
			level = api.DebugLog
		}
		loggerErr = api.ConfigLoggers(cfg.LogDir, level)
	})
	if loggerErr != nil {
		return nil, errs.Wrap(errs.CodeDisk, loggerErr, "configure SDK logs in %s", cfg.LogDir)
	}

	sc := sdkconfig.NewDefaultConfiguration([]string{cfg.DiscoverAddress})
	sc.GetGlobal().GetStatReporter().SetEnable(false)
	sc.GetGlobal().GetServerConnector().SetToken(cfg.Token)
	sc.GetConsumer().GetLocalCache().SetPersistDir(filepath.Join(cfg.SDKDataDir, "backup"))
	sc.GetConfigFile().GetLocalCache().SetPersistDir(filepath.Join(cfg.SDKDataDir, "config"))
	skill := sc.GetSkill()
	skill.SetEnable(true)
	skill.SetAddresses([]string{cfg.SkillAddress})
	skill.SetToken(cfg.Token)
	skill.SetPersistDir(filepath.Join(cfg.SDKDataDir, "skill"))
	skill.SetPersistEnable(false)
	skill.SetFallbackToLocalCache(false)
	if cfg.ConnectTimeout > 0 {
		skill.SetConnectTimeout(cfg.ConnectTimeout)
	}
	if cfg.MessageTimeout > 0 {
		skill.SetMessageTimeout(cfg.MessageTimeout)
	}
	if cfg.DownloadTimeout > 0 {
		skill.SetDownloadTimeout(cfg.DownloadTimeout)
	}

	sdk, err := api.NewSkillAPIByConfig(sc)
	if err != nil {
		msg := scrub(err.Error(), cfg.Token)
		if model.GetErrorCodeFromError(err) == model.ErrCodeAPIInvalidConfig {
			return nil, errs.New(errs.CodeInvalidArgument, "invalid SDK configuration: %s", msg).
				WithHint("check skillAddress/discoverAddress (host:port) in " + cfg.ConfigPath)
		}
		return nil, errs.New(errs.CodeInternal, "initialize polaris SDK: %s", msg)
	}
	return &sdkClient{api: sdk, token: cfg.Token, addr: cfg.SkillAddress}, nil
}

// sdkClient 是基于 polaris-go SkillAPI 的 Client 实现。
type sdkClient struct {
	api   api.SkillAPI
	token string
	addr  string

	mu     sync.RWMutex
	closed bool
}

var _ Client = (*sdkClient)(nil)

// Ping 用 GetSkillListResult(limit=1) 校验连通性与 token。
func (c *sdkClient) Ping(namespace string) error {
	if err := ValidateSegment("namespace", namespace); err != nil {
		return err
	}
	return c.with(func(a api.SkillAPI) error {
		_, err := a.GetSkillListResult(&api.GetSkillListRequest{GetSkillListRequest: model.GetSkillListRequest{
			Namespace: namespace, Limit: 1,
		}})
		if err != nil {
			return c.mapErr(err, "verify connection to %s", c.addr)
		}
		return nil
	})
}

// Search 搜索 published Skill。
func (c *sdkClient) Search(req SearchRequest) (*SearchResult, error) {
	if err := ValidateSegment("namespace", req.Namespace); err != nil {
		return nil, err
	}
	var out *SearchResult
	err := c.with(func(a api.SkillAPI) error {
		res, err := a.GetSkillListResult(&api.GetSkillListRequest{GetSkillListRequest: model.GetSkillListRequest{
			Namespace: req.Namespace,
			Keyword:   req.Keyword,
			Tag:       req.Tag,
			OrderBy:   req.OrderBy,
			OrderType: req.OrderType,
			Offset:    req.Offset,
			Limit:     req.Limit,
		}})
		if err != nil {
			return c.mapErr(err, "search skills in namespace %s", req.Namespace)
		}
		out = &SearchResult{Items: []SkillSummary{}}
		if res == nil {
			return nil
		}
		out.Total = res.Total
		for _, r := range res.Resources {
			if r == nil || r.VersionInfo == nil || r.VersionInfo.ActiveVersion == "" {
				continue
			}
			out.Items = append(out.Items, SkillSummary{
				Namespace:     r.Namespace,
				Name:          r.Name,
				Description:   r.Description,
				Tags:          r.Tags,
				ActiveVersion: r.VersionInfo.ActiveVersion,
				LatestVersion: r.VersionInfo.LatestVersion,
				Owner:         r.Owner,
				Scope:         r.Scope,
				DownloadCount: r.DownloadCount,
				ModifyTime:    r.ModifyTime,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Resolve 解析版本：version 为空表示 activeVersion。
func (c *sdkClient) Resolve(namespace, name, version string) (*SkillVersion, error) {
	if err := validateRef(namespace, name, version, false); err != nil {
		return nil, err
	}
	var out *SkillVersion
	err := c.with(func(a api.SkillAPI) error {
		res, err := a.GetSkill(&api.GetSkillRequest{GetSkillRequest: model.GetSkillRequest{
			Namespace: namespace, Name: name, Version: version,
		}})
		if err != nil {
			return c.mapErr(err, "resolve skill %s", refString(namespace, name, version))
		}
		if res == nil || res.Version == "" {
			return errs.New(errs.CodeServer, "registry returned no version for skill %s", refString(namespace, name, version))
		}
		out = &SkillVersion{
			Namespace:   namespace,
			Name:        name,
			Version:     res.Version,
			Description: res.Description,
		}
		if res.VersionInfo != nil {
			out.ActiveVersion = res.VersionInfo.ActiveVersion
		}
		if d := res.VersionDetail; d != nil {
			if out.Description == "" {
				out.Description = d.Description
			}
			if d.Storage != nil {
				out.ContentDigest = d.Storage.ContentDigest
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Fetch 通过 SkillAPI.Install 下载、校验并解压具体版本到 cacheDir。
func (c *sdkClient) Fetch(namespace, name, version, cacheDir string) (*Package, error) {
	if err := validateRef(namespace, name, version, true); err != nil {
		return nil, err
	}
	if cacheDir == "" {
		return nil, errs.New(errs.CodeInvalidArgument, "cache dir must not be empty")
	}
	var out *Package
	err := c.with(func(a api.SkillAPI) error {
		in, err := a.Install(&api.SkillInstallRequest{SkillInstallRequest: model.SkillInstallRequest{
			Namespace: namespace, Name: name, Version: version, CacheDir: cacheDir,
		}})
		if err != nil {
			return c.mapErr(err, "fetch skill %s", refString(namespace, name, version))
		}
		if in == nil {
			return errs.New(errs.CodeServer, "SDK returned no install result for skill %s", refString(namespace, name, version))
		}
		root, err := packageRoot(in.Dir, in.EntryFile)
		if err != nil {
			return err
		}
		out = &Package{
			Namespace: namespace,
			Name:      name,
			Version:   in.Version,
			RootDir:   root,
			Digest:    in.Digest,
			CacheHit:  in.CacheHit,
		}
		if out.Version == "" {
			out.Version = version
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Close 释放 SDK 资源；可重复调用。
func (c *sdkClient) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	c.api.Destroy()
}

func (c *sdkClient) with(fn func(a api.SkillAPI) error) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.closed {
		return errs.New(errs.CodeInternal, "registry client is closed")
	}
	return fn(c.api)
}

// packageRoot 计算包含 SKILL.md 的根目录，并校验其位于 SDK 安装目录内。
func packageRoot(dir, entryFile string) (string, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return "", errs.New(errs.CodePackageInvalid, "SDK returned invalid install dir %q", dir)
	}
	if entryFile == "" || path.IsAbs(entryFile) || strings.Contains(entryFile, `\`) ||
		path.Base(entryFile) != model.SkillFileName {
		return "", errs.New(errs.CodePackageInvalid, "SDK returned invalid entry file %q", entryFile)
	}
	clean := path.Clean(entryFile)
	if clean != entryFile || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errs.New(errs.CodePackageInvalid, "SDK returned unsafe entry file %q", entryFile)
	}
	base := filepath.Clean(dir)
	root := filepath.Join(base, filepath.FromSlash(path.Dir(clean)))
	rel, err := filepath.Rel(base, root)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errs.New(errs.CodePackageInvalid, "skill root %s escapes install dir %s", root, base)
	}
	st, err := os.Stat(filepath.Join(root, model.SkillFileName))
	if err != nil || !st.Mode().IsRegular() {
		return "", errs.New(errs.CodePackageInvalid, "skill package has no %s at %s", model.SkillFileName, root)
	}
	return root, nil
}

// mapErr 把 SDK 错误映射为 *errs.Error；消息中的 token 会被抹掉。
func (c *sdkClient) mapErr(err error, format string, args ...interface{}) error {
	var ce *errs.Error
	if errors.As(err, &ce) {
		return ce
	}
	op := fmt.Sprintf(format, args...)
	var se model.SDKError
	if !errors.As(err, &se) {
		return errs.New(errs.CodeServer, "%s: %s", op, scrub(err.Error(), c.token))
	}
	code := se.ErrorCode()
	detail := scrub(se.Error(), c.token)
	if sc := se.ServerCode(); sc != 0 {
		detail = fmt.Sprintf("%s (server code %d", detail, sc)
		if info := scrub(se.ServerInfo(), c.token); info != "" {
			detail += ": " + info
		}
		detail += ")"
	}
	e := &errs.Error{Code: classify(code, se.ServerCode()), Message: op + ": " + detail, SDKCode: strconv.Itoa(int(code))}
	switch e.Code {
	case errs.CodeAuthFailed:
		e.Hint = "the token is invalid or lacks permission; run 'polaris-cli login' with a valid Polaris token"
	case errs.CodeNetwork:
		e.Hint = "check that the skill address " + c.addr + " is reachable"
	}
	return e
}

func classify(code model.ErrCode, serverCode uint32) errs.Code {
	switch code {
	case model.ErrCodeUnauthorized:
		return errs.CodeAuthFailed
	case model.ErrCodeSkillNotFound:
		return errs.CodeNotFound
	case model.ErrCodeAPIInvalidArgument:
		return errs.CodeInvalidArgument
	case model.ErrCodeSkillPackageInvalid:
		return errs.CodePackageInvalid
	case model.ErrCodeNetworkError, model.ErrCodeConnectError, model.ErrorCodeRpcError,
		model.ErrorCodeRpcTimeout, model.ErrCodeAPITimeoutError:
		return errs.CodeNetwork
	case model.ErrCodeDiskError:
		return errs.CodeDisk
	}
	if authServerCodes[serverCode] {
		return errs.CodeAuthFailed
	}
	if serverCode == uint32(apimodel.Code_NotFoundResource) {
		return errs.CodeNotFound
	}
	return errs.CodeServer
}

func validateRef(namespace, name, version string, requireVersion bool) error {
	if err := ValidateSegment("namespace", namespace); err != nil {
		return err
	}
	if err := ValidateSegment("name", name); err != nil {
		return err
	}
	if version == "" && !requireVersion {
		return nil
	}
	return ValidateSegment("version", version)
}

func refString(namespace, name, version string) string {
	if version == "" {
		return namespace + "/" + name
	}
	return namespace + "/" + name + "@" + version
}

func scrub(s, token string) string {
	if token == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "****")
}
