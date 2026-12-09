package cli

import (
	"github.com/spf13/cobra"

	"github.com/polarismesh/airegistry-cli/internal/errs"
)

// TODO(agent: local-install): 按 docs/dev-plan.md 实现 uninstall 命令。
func newUninstallCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "TODO",
		RunE: func(cmd *cobra.Command, args []string) error {
			return errs.New(errs.CodeInternal, "uninstall not implemented")
		},
	}
}
