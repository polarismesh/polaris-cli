package cli

import (
	"strings"
	"unicode/utf8"

	"github.com/polarismesh/polaris-cli/internal/config"
	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/registry"
)

// 本文件是 core-sdk（login/search）使用的包内辅助函数，统一使用 core 前缀避免与其它命令文件冲突。

// coreRequireLogin 在未登录时返回 NOT_LOGGED_IN。
func coreRequireLogin(cfg *config.Resolved) error {
	if cfg.LoggedIn {
		return nil
	}
	return errs.New(errs.CodeNotLoggedIn, "not logged in").
		WithHint("run 'polaris-cli login --server <host>' (or set " + config.EnvToken + " and the server address)")
}

// coreOpenRegistry 创建 Registry 客户端；--verbose 时在 stderr 提示 SDK 日志目录。
func coreOpenRegistry(app *App, cfg *config.Resolved) (registry.Client, error) {
	if app.Globals.Verbose {
		app.Printer().Infof("SDK logs: %s", cfg.LogDir)
	}
	return app.Registry(cfg)
}

// coreMaskToken 返回脱敏后的 token：长度足够时仅保留后 4 位。
func coreMaskToken(token string) string {
	if utf8.RuneCountInString(token) < 12 {
		return "****"
	}
	r := []rune(token)
	return "****" + string(r[len(r)-4:])
}

// coreTruncate 把文本压成单行并按字符数截断（超出部分以 "..." 结尾）。
func coreTruncate(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 3 {
		return string(r[:max])
	}
	return string(r[:max-3]) + "..."
}
