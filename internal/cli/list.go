package cli

import (
	"github.com/spf13/cobra"

	"github.com/polarismesh/airegistry-cli/internal/errs"
)

// TODO(agent: local-install): 按 docs/dev-plan.md 实现 list 命令。
func newListCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "TODO",
		RunE: func(cmd *cobra.Command, args []string) error {
			return errs.New(errs.CodeInternal, "list not implemented")
		},
	}
}
