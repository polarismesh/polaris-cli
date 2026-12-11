// Package cli 定义命令行入口。
//
// 文件归属：root.go/app.go 由 lead 维护；
// login.go/search.go 归 core-sdk；install.go/update.go/list.go/uninstall.go 归 local-install。
//
// 命令实现约定：
//   - RunE 返回 *errs.Error（或 nil），不要自己 os.Exit，不要自己打印错误；
//   - 成功结果通过 app.Printer().Success(cmdName, data, humanFn) 输出，data 即 --json 的 data；
//   - 批量操作部分失败：返回 &PartialError{Err, Data}，由 Execute 统一输出 data + error；
//   - 需要 Registry 时调用 app.Registry(cfg)，用完 defer client.Close()；
//   - 需要交互（确认、输入 token）前先判断 app.Interactive()；非交互时不得阻塞等待输入。
package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/version"
)

// PartialError 表示批量操作部分失败，Data 会随错误一起输出。
type PartialError struct {
	Err  *errs.Error
	Data interface{}
}

func (p *PartialError) Error() string { return p.Err.Error() }

// Execute 执行命令并返回进程退出码。
func Execute(app *App, args []string) int {
	root := NewRootCmd(app)
	root.SetArgs(args)
	cmd, err := root.ExecuteC()
	if err == nil {
		return 0
	}
	// flag 解析失败时 pflag 会停止解析，位于错误参数之后的 --json 不会生效；这里补扫一次，
	// 保证 --json 调用方在任何错误下都拿到 JSON 信封。
	if !app.Globals.JSON && hasJSONFlag(args) {
		app.Globals.JSON = true
	}
	name := "polaris-cli"
	if cmd != nil {
		name = commandName(cmd)
	}
	p := app.Printer()
	var pe *PartialError
	if errors.As(err, &pe) {
		p.Failure(name, pe.Err, pe.Data)
		return pe.Err.Code.ExitCode()
	}
	e := errs.From(err)
	if e.Code == errs.CodeInternal && isUsageError(err) {
		e = errs.Wrap(errs.CodeInvalidArgument, nil, "%s", err.Error()).WithHint("run 'polaris-cli " + name + " --help'")
	}
	p.Failure(name, e, nil)
	return e.Code.ExitCode()
}

// NewRootCmd 构建命令树。
func NewRootCmd(app *App) *cobra.Command {
	root := &cobra.Command{
		Use:           "polaris-cli",
		Short:         "Polaris CLI: search, install and manage Agent Skills from Polaris",
		Version:       fmt.Sprintf("%s (commit %s, built %s)", version.Version, version.Commit, version.Date),
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			cmd.SetOut(app.Stdout)
			cmd.SetErr(app.Stderr)
		},
	}
	root.SetOut(app.Stdout)
	root.SetErr(app.Stderr)
	root.CompletionOptions.DisableDefaultCmd = true
	pf := root.PersistentFlags()
	pf.BoolVar(&app.Globals.JSON, "json", false, "output a single JSON object to stdout")
	pf.BoolVar(&app.Globals.Verbose, "verbose", false, "enable SDK debug logs (written to log dir) and print the log path")
	pf.StringVar(&app.Globals.Namespace, "namespace", "", "Polaris namespace (default from config or \"default\")")

	root.AddCommand(
		newLoginCmd(app),
		newSearchCmd(app),
		newInstallCmd(app),
		newListCmd(app),
		newUpdateCmd(app),
		newUninstallCmd(app),
	)
	root.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		return errs.New(errs.CodeInvalidArgument, "%s", err.Error()).WithHint("run 'polaris-cli " + commandName(c) + " --help'")
	})
	return root
}

func commandName(cmd *cobra.Command) string {
	if cmd.HasParent() {
		return cmd.Name()
	}
	return "polaris-cli"
}

// hasJSONFlag 判断参数中是否出现 --json（"--" 之后的参数不计）。
func hasJSONFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--json" || a == "--json=true" {
			return true
		}
	}
	return false
}

func isUsageError(err error) bool {
	msg := err.Error()
	for _, prefix := range []string{"unknown command", "accepts ", "requires at least", "requires at most", "unknown flag", "unknown shorthand"} {
		if len(msg) >= len(prefix) && msg[:len(prefix)] == prefix {
			return true
		}
	}
	return false
}
