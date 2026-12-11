package cli

import (
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/installer"
)

// localListItem 是 list --installed 的单条记录。
type localListItem struct {
	Namespace   string    `json:"namespace"`
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	Path        string    `json:"path"`
	InstalledAt time.Time `json:"installedAt"`
	Status      string    `json:"status"` // ok | modified | missing
}

// localListData 是 list --installed 的 --json data。
type localListData struct {
	SkillsDir string          `json:"skillsDir"`
	Items     []localListItem `json:"items"`
}

func newListCmd(app *App) *cobra.Command {
	var (
		installed bool
		dir       string
	)
	cmd := &cobra.Command{
		Use:     "list --installed",
		Short:   "List skills installed in the local skills directory",
		Long:    "List skills recorded in the local manifest and check their integrity (ok/modified/missing).\nDoes not require login or network access.",
		Example: "  polaris-cli list --installed\n  polaris-cli list --installed --dir ./skills --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !installed {
				return errs.New(errs.CodeInvalidArgument, "--installed is required").
					WithHint("only 'polaris-cli list --installed' is supported; use 'polaris-cli search' to browse the registry")
			}
			return localRunList(app, dir)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&installed, "installed", false, "list locally installed skills (required)")
	f.StringVar(&dir, "dir", "", localDirFlagUsage)
	return cmd
}

func localRunList(app *App, dir string) error {
	cfg, err := localLoadConfig(app, dir)
	if err != nil {
		return err
	}
	inst := localInstaller(app, cfg)
	entries, err := inst.List()
	if err != nil {
		return err
	}
	p := app.Printer()
	data := &localListData{SkillsDir: cfg.SkillsDir, Items: make([]localListItem, 0, len(entries))}
	for _, e := range entries {
		st, err := inst.Check(e)
		if err != nil {
			p.Infof("Warning: cannot verify %s: %v", e.Name, err)
			st = installer.StatusModified
		}
		data.Items = append(data.Items, localListItem{
			Namespace: e.Namespace, Name: e.Name, Version: e.Version,
			Path: localEntryPath(cfg.SkillsDir, e.Dir), InstalledAt: e.InstalledAt, Status: string(st),
		})
	}
	return p.Success("list", data, func(w io.Writer) {
		if len(data.Items) == 0 {
			fmt.Fprintf(w, "No skills installed in %s.\n", data.SkillsDir)
			return
		}
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tVERSION\tNAMESPACE\tSTATUS\tINSTALLED")
		for _, it := range data.Items {
			at := ""
			if !it.InstalledAt.IsZero() {
				at = it.InstalledAt.Local().Format("2006-01-02 15:04")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", it.Name, it.Version, it.Namespace, it.Status, at)
		}
		_ = tw.Flush()
		fmt.Fprintf(w, "Skills dir: %s\n", data.SkillsDir)
	})
}
