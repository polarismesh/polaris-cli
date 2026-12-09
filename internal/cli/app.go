package cli

import (
	"io"
	"os"
	"time"

	"golang.org/x/term"

	"github.com/polarismesh/airegistry-cli/internal/config"
	"github.com/polarismesh/airegistry-cli/internal/output"
	"github.com/polarismesh/airegistry-cli/internal/registry"
)

// GlobalFlags 是所有命令共享的参数。
type GlobalFlags struct {
	JSON      bool
	Verbose   bool
	Namespace string
}

// App 持有命令运行所需的依赖，测试时可整体替换。
type App struct {
	Globals GlobalFlags

	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// StdinIsTTY/StdoutIsTTY 用于判断是否允许交互。
	StdinIsTTY  bool
	StdoutIsTTY bool
	// ReadPassword 隐藏回显读取一行（仅在 StdinIsTTY 时调用）。
	ReadPassword func() (string, error)

	// HomeDir 返回配置目录；默认 config.HomeDir。
	HomeDir func() (string, error)
	// NewRegistry 创建 Registry 客户端；默认 registry.New。测试注入 registrytest.Fake。
	NewRegistry func(cfg *config.Resolved, opts registry.Options) (registry.Client, error)
	Now         func() time.Time
}

// DefaultApp 返回连接真实终端与 SDK 的 App。
func DefaultApp() *App {
	return &App{
		Stdin:       os.Stdin,
		Stdout:      os.Stdout,
		Stderr:      os.Stderr,
		StdinIsTTY:  term.IsTerminal(int(os.Stdin.Fd())),
		StdoutIsTTY: term.IsTerminal(int(os.Stdout.Fd())),
		ReadPassword: func() (string, error) {
			b, err := term.ReadPassword(int(os.Stdin.Fd()))
			return string(b), err
		},
		HomeDir:     config.HomeDir,
		NewRegistry: registry.New,
		Now:         time.Now,
	}
}

// Printer 返回当前输出器。
func (a *App) Printer() *output.Printer {
	return &output.Printer{JSON: a.Globals.JSON, Out: a.Stdout, Err: a.Stderr}
}

// Interactive 表示是否允许交互式提示：stdin 为 TTY 且未使用 --json。
func (a *App) Interactive() bool {
	return a.StdinIsTTY && !a.Globals.JSON
}

// LoadConfig 读取配置文件并按优先级解析。dir 为 --dir 参数（无则传空串）。
// 地址类覆盖仅 login 使用，其余命令传空 Overrides 字段即可。
func (a *App) LoadConfig(o config.Overrides) (*config.Resolved, error) {
	home, err := a.HomeDir()
	if err != nil {
		return nil, err
	}
	f, err := config.Load(home)
	if err != nil {
		return nil, err
	}
	if o.Namespace == "" {
		o.Namespace = a.Globals.Namespace
	}
	return config.Resolve(home, f, o)
}

// Registry 创建 Registry 客户端（要求已登录）。
func (a *App) Registry(cfg *config.Resolved) (registry.Client, error) {
	return a.NewRegistry(cfg, registry.Options{Verbose: a.Globals.Verbose})
}
