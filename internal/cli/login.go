package cli

import (
	"github.com/spf13/cobra"

	"github.com/polarismesh/airegistry-cli/internal/errs"
)

// TODO(agent: core-sdk): 按 docs/dev-plan.md 实现 login 命令。
func newLoginCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "login",
		Short: "TODO",
		RunE: func(cmd *cobra.Command, args []string) error {
			return errs.New(errs.CodeInternal, "login not implemented")
		},
	}
}
