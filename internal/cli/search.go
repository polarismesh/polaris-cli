package cli

import (
	"github.com/spf13/cobra"

	"github.com/polarismesh/airegistry-cli/internal/errs"
)

// TODO(agent: core-sdk): 按 docs/dev-plan.md 实现 search 命令。
func newSearchCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "search",
		Short: "TODO",
		RunE: func(cmd *cobra.Command, args []string) error {
			return errs.New(errs.CodeInternal, "search not implemented")
		},
	}
}
