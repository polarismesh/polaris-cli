package cli

import (
	"path/filepath"

	"github.com/polarismesh/polaris-cli/internal/config"
	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/installer"
	"github.com/polarismesh/polaris-cli/internal/version"
)

// localDirFlagUsage 是 install/update/list/uninstall 共用的 --dir 说明。
const localDirFlagUsage = "skills directory (default: $POLARIS_CLI_SKILLS_DIR, config skillsDir, or ~/.skills)"

// localItemError 是批量结果中单项的错误信息。
type localItemError struct {
	Code    errs.Code `json:"code"`
	Message string    `json:"message"`
	Hint    string    `json:"hint,omitempty"`
}

func localNewItemError(err error) *localItemError {
	e := errs.From(err)
	if e == nil {
		return nil
	}
	msg := e.Message
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return &localItemError{Code: e.Code, Message: msg, Hint: e.Hint}
}

// localLoadConfig 读取配置（--dir 覆盖 skillsDir）。
func localLoadConfig(app *App, dir string) (*config.Resolved, error) {
	return app.LoadConfig(config.Overrides{SkillsDir: dir})
}

// localRequireLogin 未登录时返回 NOT_LOGGED_IN。
func localRequireLogin(cfg *config.Resolved) error {
	if cfg.LoggedIn {
		return nil
	}
	return errs.New(errs.CodeNotLoggedIn, "not logged in").WithHint("run 'polaris-cli login' first")
}

// localInstaller 构造操作 cfg.SkillsDir 的安装器。
func localInstaller(app *App, cfg *config.Resolved) *installer.Installer {
	return &installer.Installer{
		SkillsDir:    cfg.SkillsDir,
		SkillAddress: cfg.SkillAddress,
		CLIVersion:   version.Version,
		Now:          app.Now,
	}
}

// localEntryPath 返回清单记录目录的展示路径。
func localEntryPath(skillsDir, dir string) string {
	return filepath.Join(skillsDir, dir)
}

// localDedupe 去重并保持顺序。
func localDedupe(names []string) []string {
	seen := make(map[string]bool, len(names))
	out := make([]string, 0, len(names))
	for _, n := range names {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}
