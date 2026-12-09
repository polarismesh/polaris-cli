package registry

import "github.com/polarismesh/airegistry-cli/internal/config"

// Options 是创建 SDK Client 的附加选项。
type Options struct {
	// Verbose 为 true 时 SDK 日志级别为 debug（日志仍写 cfg.LogDir，不写 stdout）。
	Verbose bool
}

// New 基于 polaris-go v1.8.0 SkillAPI 创建 Client。
// 要求 cfg.LoggedIn 为 true，否则返回 NOT_LOGGED_IN。
func New(cfg *config.Resolved, opts Options) (Client, error) {
	panic("TODO(agent: core-sdk)")
}
