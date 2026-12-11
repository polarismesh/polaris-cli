package cli

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/registry"
)

// localUninstallItem 是被卸载的一条记录。
type localUninstallItem struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Path    string `json:"path"`
}

// localUninstallFailure 是批量卸载中失败的一项。
type localUninstallFailure struct {
	Name  string          `json:"name"`
	Error *localItemError `json:"error"`
}

// localUninstallData 是 uninstall 的 --json data。Failed 仅在多个目标部分失败时出现。
type localUninstallData struct {
	Items  []localUninstallItem    `json:"items"`
	Failed []localUninstallFailure `json:"failed,omitempty"`
}

func newUninstallCmd(app *App) *cobra.Command {
	var (
		dir string
		yes bool
	)
	cmd := &cobra.Command{
		Use:   "uninstall <name>...",
		Short: "Remove installed skills from the local skills directory",
		Long: "Remove skills recorded in the local manifest. Only directories installed by polaris-cli are removed.\n" +
			"Asks for confirmation in interactive mode; non-interactive use (pipes, --json) requires --yes.",
		Example: "  polaris-cli uninstall demo\n  polaris-cli uninstall demo other --yes --json",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return localRunUninstall(app, args, dir, yes)
		},
	}
	f := cmd.Flags()
	f.StringVar(&dir, "dir", "", localDirFlagUsage)
	f.BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	return cmd
}

func localRunUninstall(app *App, args []string, dir string, yes bool) error {
	names := localDedupe(args)
	for _, n := range names {
		if err := registry.ValidateSegment("name", n); err != nil {
			return err
		}
	}
	if !yes && !app.Interactive() {
		return errs.New(errs.CodeInvalidArgument, "confirmation required").
			WithHint("pass --yes to uninstall in non-interactive mode")
	}
	cfg, err := localLoadConfig(app, dir)
	if err != nil {
		return err
	}
	inst := localInstaller(app, cfg)
	p := app.Printer()

	if !yes {
		entries, err := inst.List()
		if err != nil {
			return err
		}
		known := map[string]bool{}
		for _, e := range entries {
			known[e.Name] = true
		}
		var targets []string
		for _, n := range names {
			if known[n] {
				targets = append(targets, n)
			}
		}
		if len(targets) > 0 {
			fmt.Fprintf(app.Stderr, "Uninstall %s from %s? [y/N] ", strings.Join(targets, ", "), cfg.SkillsDir)
			line, _ := bufio.NewReader(app.Stdin).ReadString('\n')
			switch strings.ToLower(strings.TrimSpace(line)) {
			case "y", "yes":
			default:
				p.Infof("Aborted.")
				return nil
			}
		}
	}

	data := &localUninstallData{Items: []localUninstallItem{}}
	var lastErr error
	for _, n := range names {
		e, err := inst.Uninstall(n)
		if err != nil {
			lastErr = err
			data.Failed = append(data.Failed, localUninstallFailure{Name: n, Error: localNewItemError(err)})
			continue
		}
		data.Items = append(data.Items, localUninstallItem{Name: e.Name, Version: e.Version,
			Path: localEntryPath(cfg.SkillsDir, e.Dir)})
	}
	human := func(w io.Writer) {
		for _, it := range data.Items {
			fmt.Fprintf(w, "Uninstalled %s@%s (%s)\n", it.Name, it.Version, it.Path)
		}
	}
	if lastErr == nil {
		return p.Success("uninstall", data, human)
	}
	if len(names) == 1 {
		return lastErr
	}
	if !app.Globals.JSON {
		human(app.Stdout)
		for _, f := range data.Failed {
			fmt.Fprintf(app.Stderr, "Failed %s: [%s] %s\n", f.Name, f.Error.Code, f.Error.Message)
		}
	}
	return &PartialError{
		Err:  errs.New(errs.CodePartialFailure, "%d of %d skills failed to uninstall", len(data.Failed), len(names)),
		Data: data,
	}
}
