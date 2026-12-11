// Package config 管理 CLI 配置文件、目录约定与优先级解析。
//
// 契约（由 lead 定义，实现方不得修改导出签名；需要变更请联系 lead）：
//
//	配置目录 Home：POLARIS_CLI_HOME > ~/.polaris-cli
//	配置文件：<Home>/config.yaml，权限 0600，原子写（临时文件 + rename）
//	SDK 缓存：<Home>/cache       （SkillAPI.Install 的 CacheDir）
//	SDK 持久化：<Home>/sdk/{skill,backup,config}
//	SDK 日志：<Home>/logs
//
//	优先级（高 → 低）：命令行参数 > 环境变量 > 配置文件 > 默认值
//	  server 地址：--skill-addr/--discover-addr > POLARIS_CLI_SKILL_ADDR/POLARIS_CLI_DISCOVER_ADDR > 文件
//	  token：POLARIS_CLI_TOKEN > 文件（命令行不提供 --token，避免进 shell 历史）
//	  namespace：--namespace > POLARIS_CLI_NAMESPACE > 文件 > "default"
//	  skillsDir：--dir > POLARIS_CLI_SKILLS_DIR > 文件 skillsDir > ~/.skills
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/polarismesh/polaris-cli/internal/errs"
)

const (
	EnvHome         = "POLARIS_CLI_HOME"
	EnvToken        = "POLARIS_CLI_TOKEN"
	EnvNamespace    = "POLARIS_CLI_NAMESPACE"
	EnvSkillsDir    = "POLARIS_CLI_SKILLS_DIR"
	EnvSkillAddr    = "POLARIS_CLI_SKILL_ADDR"
	EnvDiscoverAddr = "POLARIS_CLI_DISCOVER_ADDR"

	DefaultNamespace    = "default"
	DefaultSkillPort    = 8094
	DefaultDiscoverPort = 8091
	FileVersion         = 1
)

// File 是 <Home>/config.yaml 的结构。
type File struct {
	Version         int    `yaml:"version"`
	SkillAddress    string `yaml:"skillAddress"`    // host:port，Skill gRPC（默认 8094）
	DiscoverAddress string `yaml:"discoverAddress"` // host:port，北极星 discover gRPC（默认 8091），SDK 初始化必填
	Token           string `yaml:"token"`           // 北极星 Token，明文存储，文件权限 0600
	Namespace       string `yaml:"namespace"`
	SkillsDir       string `yaml:"skillsDir,omitempty"`
	// 以下可选，零值表示使用 SDK 默认值（connect 1s / message 5s / download 30s）
	ConnectTimeout  Duration `yaml:"connectTimeout,omitempty"`
	MessageTimeout  Duration `yaml:"messageTimeout,omitempty"`
	DownloadTimeout Duration `yaml:"downloadTimeout,omitempty"`
}

// Duration 支持 YAML 中写 "5s" 这样的字符串。
type Duration time.Duration

// Overrides 是命令行参数提供的覆盖值，空串表示未指定。
type Overrides struct {
	SkillAddress    string
	DiscoverAddress string
	Namespace       string
	SkillsDir       string
}

// Resolved 是合并优先级之后、命令真正使用的配置。
type Resolved struct {
	Home            string // 配置目录绝对路径
	ConfigPath      string // <Home>/config.yaml
	SkillAddress    string
	DiscoverAddress string
	Token           string
	Namespace       string
	SkillsDir       string // 绝对路径，已展开 ~
	CacheDir        string // <Home>/cache
	SDKDataDir      string // <Home>/sdk
	LogDir          string // <Home>/logs
	ConnectTimeout  time.Duration
	MessageTimeout  time.Duration
	DownloadTimeout time.Duration
	LoggedIn        bool // SkillAddress、DiscoverAddress、Token 均非空
}

// HomeDir 返回配置目录（POLARIS_CLI_HOME 或 ~/.polaris-cli），不创建目录。
func HomeDir() (string, error) {
	if v := strings.TrimSpace(os.Getenv(EnvHome)); v != "" {
		p, err := absPath(v)
		if err != nil {
			return "", errs.Wrap(errs.CodeInvalidArgument, err, "invalid %s %q", EnvHome, v)
		}
		return p, nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", errs.Wrap(errs.CodeInternal, err, "cannot determine user home directory").
			WithHint("set " + EnvHome + " to a writable directory")
	}
	return filepath.Join(h, ".polaris-cli"), nil
}

// Load 读取配置文件；文件不存在时返回零值 File 和 nil 错误。
func Load(home string) (*File, error) {
	p := configPath(home)
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return &File{}, nil
		}
		return nil, errs.Wrap(errs.CodeDisk, err, "read config %s", p)
	}
	warnIfTooOpen(p)
	f := &File{}
	if len(strings.TrimSpace(string(data))) == 0 {
		return f, nil
	}
	if err := yaml.Unmarshal(data, f); err != nil {
		return nil, errs.Wrap(errs.CodeInvalidArgument, err, "parse config %s", p).
			WithHint("fix the file or re-run 'polaris-cli login'")
	}
	if f.Version > FileVersion {
		return nil, errs.New(errs.CodeInvalidArgument,
			"config %s has unsupported version %d (this CLI supports %d)", p, f.Version, FileVersion).
			WithHint("upgrade polaris-cli CLI")
	}
	return f, nil
}

// Save 原子写配置文件（0600），必要时创建 home 目录（0700）。
func Save(home string, f *File) error {
	if f == nil {
		return errs.New(errs.CodeInternal, "config must not be nil")
	}
	if _, err := os.Stat(home); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(home, 0o700); err != nil {
			return errs.Wrap(errs.CodeDisk, err, "create config dir %s", home)
		}
		_ = os.Chmod(home, 0o700) // MkdirAll 受 umask 影响
	} else if err != nil {
		return errs.Wrap(errs.CodeDisk, err, "stat config dir %s", home)
	}
	out := *f
	if out.Version == 0 {
		out.Version = FileVersion
	}
	data, err := yaml.Marshal(&out)
	if err != nil {
		return errs.Wrap(errs.CodeInternal, err, "encode config")
	}
	p := configPath(home)
	if err := atomicWrite(p, data); err != nil {
		return errs.Wrap(errs.CodeDisk, err, "write config %s", p)
	}
	return nil
}

// Resolve 按优先级合并 文件/环境变量/命令行，并填充默认值与派生目录。
// 不做网络访问，不要求已登录（LoggedIn 字段反映登录状态）。
func Resolve(home string, f *File, o Overrides) (*Resolved, error) {
	if f == nil {
		f = &File{}
	}
	h, err := absPath(home)
	if err != nil {
		return nil, errs.Wrap(errs.CodeInvalidArgument, err, "invalid config dir %q", home)
	}
	r := &Resolved{
		Home:            h,
		ConfigPath:      configPath(h),
		SkillAddress:    first(o.SkillAddress, os.Getenv(EnvSkillAddr), f.SkillAddress),
		DiscoverAddress: first(o.DiscoverAddress, os.Getenv(EnvDiscoverAddr), f.DiscoverAddress),
		Token:           first(os.Getenv(EnvToken), f.Token),
		Namespace:       first(o.Namespace, os.Getenv(EnvNamespace), f.Namespace, DefaultNamespace),
		CacheDir:        filepath.Join(h, "cache"),
		SDKDataDir:      filepath.Join(h, "sdk"),
		LogDir:          filepath.Join(h, "logs"),
		ConnectTimeout:  time.Duration(f.ConnectTimeout),
		MessageTimeout:  time.Duration(f.MessageTimeout),
		DownloadTimeout: time.Duration(f.DownloadTimeout),
	}
	skillsDir := first(o.SkillsDir, os.Getenv(EnvSkillsDir), f.SkillsDir)
	if skillsDir == "" {
		uh, err := os.UserHomeDir()
		if err != nil {
			return nil, errs.Wrap(errs.CodeInternal, err, "cannot determine user home directory").
				WithHint("use --dir or set " + EnvSkillsDir)
		}
		skillsDir = filepath.Join(uh, ".skills")
	}
	if r.SkillsDir, err = absPath(skillsDir); err != nil {
		return nil, errs.Wrap(errs.CodeInvalidArgument, err, "invalid skills dir %q", skillsDir)
	}
	r.LoggedIn = r.SkillAddress != "" && r.DiscoverAddress != "" && r.Token != ""
	return r, nil
}

// UnmarshalYAML 解析 "5s"、"1m30s" 这样的时长字符串；空串表示 0。
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: duration must be a string like \"5s\"", value.Line)
	}
	s := strings.TrimSpace(value.Value)
	if s == "" {
		*d = 0
		return nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("line %d: invalid duration %q (use a string like \"5s\")", value.Line, value.Value)
	}
	if v < 0 {
		return fmt.Errorf("line %d: duration %q must not be negative", value.Line, value.Value)
	}
	*d = Duration(v)
	return nil
}

// MarshalYAML 输出 "5s" 形式的字符串。
func (d Duration) MarshalYAML() (interface{}, error) {
	return time.Duration(d).String(), nil
}

func configPath(home string) string { return filepath.Join(home, "config.yaml") }

func first(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// absPath 展开开头的 ~ 并转为绝对路径。
func absPath(p string) (string, error) {
	if p == "" {
		return "", errors.New("empty path")
	}
	if p == "~" || strings.HasPrefix(p, "~/") || (runtime.GOOS == "windows" && strings.HasPrefix(p, `~\`)) {
		uh, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(uh, p[1:])
	}
	return filepath.Abs(p)
}
