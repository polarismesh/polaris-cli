// Package config 管理 CLI 配置文件、目录约定与优先级解析。
//
// 契约（由 lead 定义，实现方不得修改导出签名；需要变更请联系 lead）：
//
//	配置目录 Home：AIREGISTRY_HOME > ~/.airegistry
//	配置文件：<Home>/config.yaml，权限 0600，原子写（临时文件 + rename）
//	SDK 缓存：<Home>/cache       （SkillAPI.Install 的 CacheDir）
//	SDK 持久化：<Home>/sdk/{skill,backup,config}
//	SDK 日志：<Home>/logs
//
//	优先级（高 → 低）：命令行参数 > 环境变量 > 配置文件 > 默认值
//	  server 地址：--skill-addr/--discover-addr > AIREGISTRY_SKILL_ADDR/AIREGISTRY_DISCOVER_ADDR > 文件
//	  token：AIREGISTRY_TOKEN > 文件（命令行不提供 --token，避免进 shell 历史）
//	  namespace：--namespace > AIREGISTRY_NAMESPACE > 文件 > "default"
//	  skillsDir：--dir > AIREGISTRY_SKILLS_DIR > 文件 skillsDir > ~/.skills
package config

import "time"

const (
	EnvHome         = "AIREGISTRY_HOME"
	EnvToken        = "AIREGISTRY_TOKEN"
	EnvNamespace    = "AIREGISTRY_NAMESPACE"
	EnvSkillsDir    = "AIREGISTRY_SKILLS_DIR"
	EnvSkillAddr    = "AIREGISTRY_SKILL_ADDR"
	EnvDiscoverAddr = "AIREGISTRY_DISCOVER_ADDR"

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

// HomeDir 返回配置目录（AIREGISTRY_HOME 或 ~/.airegistry），不创建目录。
func HomeDir() (string, error) {
	panic("TODO(agent: core-sdk)")
}

// Load 读取配置文件；文件不存在时返回零值 File 和 nil 错误。
func Load(home string) (*File, error) {
	panic("TODO(agent: core-sdk)")
}

// Save 原子写配置文件（0600），必要时创建 home 目录（0700）。
func Save(home string, f *File) error {
	panic("TODO(agent: core-sdk)")
}

// Resolve 按优先级合并 文件/环境变量/命令行，并填充默认值与派生目录。
// 不做网络访问，不要求已登录（LoggedIn 字段反映登录状态）。
func Resolve(home string, f *File, o Overrides) (*Resolved, error) {
	panic("TODO(agent: core-sdk)")
}
