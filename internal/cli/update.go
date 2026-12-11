package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/installer"
	"github.com/polarismesh/polaris-cli/internal/manifest"
	"github.com/polarismesh/polaris-cli/internal/registry"
)

// update 单项状态。
const (
	localUpdUpdated     = "updated"
	localUpdUnchanged   = "unchanged"
	localUpdSkipped     = "skipped"
	localUpdWouldUpdate = "would-update"
	localUpdFailed      = "failed"
)

// localUpdateItem 是 update 的单项结果。
type localUpdateItem struct {
	Name        string          `json:"name"`
	Namespace   string          `json:"namespace"`
	FromVersion string          `json:"fromVersion"`
	ToVersion   string          `json:"toVersion"`
	Status      string          `json:"status"` // updated | unchanged | skipped | would-update | failed
	Reason      string          `json:"reason,omitempty"`
	Error       *localItemError `json:"error,omitempty"`
}

// localUpdateData 是 update 的 --json data。
type localUpdateData struct {
	Items []localUpdateItem `json:"items"`
}

type localUpdateOpts struct {
	all    bool
	ver    string
	verSet bool
	dir    string
	force  bool
	dryRun bool
}

func newUpdateCmd(app *App) *cobra.Command {
	var o localUpdateOpts
	cmd := &cobra.Command{
		Use:   "update <name>... | --all",
		Short: "Update installed skills to the latest (or a given) version",
		Long: "Update skills recorded in the local manifest. Locally modified skills are skipped unless --force.\n" +
			"--version is only allowed with a single name (default: latest).",
		Example: "  polaris-cli update --all\n  polaris-cli update demo --version 1.2.0\n  polaris-cli update --all --dry-run --json",
		RunE: func(cmd *cobra.Command, args []string) error {
			o.verSet = cmd.Flags().Changed("version")
			return localRunUpdate(app, args, o)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&o.all, "all", false, "update all installed skills")
	f.StringVar(&o.ver, "version", "", "target version or 'latest' (default latest; single name only)")
	f.StringVar(&o.dir, "dir", "", localDirFlagUsage)
	f.BoolVar(&o.force, "force", false, "update even if the skill was modified locally")
	f.BoolVar(&o.dryRun, "dry-run", false, "only resolve versions and report what would change")
	return cmd
}

func localRunUpdate(app *App, args []string, o localUpdateOpts) error {
	names := localDedupe(args)
	switch {
	case len(names) == 0 && !o.all:
		return errs.New(errs.CodeInvalidArgument, "specify skill names or --all").
			WithHint("e.g. 'polaris-cli update demo' or 'polaris-cli update --all'")
	case len(names) > 0 && o.all:
		return errs.New(errs.CodeInvalidArgument, "skill names and --all are mutually exclusive")
	case o.verSet && (o.all || len(names) != 1):
		return errs.New(errs.CodeInvalidArgument, "--version can only be used with a single skill name")
	case o.verSet && o.ver == "":
		return errs.New(errs.CodeInvalidArgument, "--version must not be empty").
			WithHint("use a concrete version or 'latest'")
	}
	for _, n := range names {
		if err := registry.ValidateSegment("name", n); err != nil {
			return err
		}
	}
	want := "" // "" = activeVersion
	if o.verSet && o.ver != "latest" {
		if err := registry.ValidateSegment("version", o.ver); err != nil {
			return err
		}
		want = o.ver
	}

	cfg, err := localLoadConfig(app, o.dir)
	if err != nil {
		return err
	}
	if err := localRequireLogin(cfg); err != nil {
		return err
	}
	inst := localInstaller(app, cfg)
	entries, err := inst.List()
	if err != nil {
		return err
	}
	byName := make(map[string]*manifest.Entry, len(entries))
	for _, e := range entries {
		byName[e.Name] = e
	}
	if o.all {
		for _, e := range entries {
			names = append(names, e.Name)
		}
	}

	data := &localUpdateData{Items: make([]localUpdateItem, 0, len(names))}
	var lastErr error
	failed := 0
	if len(names) > 0 {
		client, err := app.Registry(cfg)
		if err != nil {
			return err
		}
		defer client.Close()
		for _, n := range names {
			item, err := localUpdateOne(client, inst, cfg.CacheDir, byName[n], n, want, o)
			if err != nil {
				lastErr = err
				failed++
				item.Status = localUpdFailed
				item.Error = localNewItemError(err)
			}
			data.Items = append(data.Items, item)
		}
	}

	human := func(w io.Writer) {
		if len(data.Items) == 0 {
			fmt.Fprintln(w, "No skills installed.")
			return
		}
		for _, it := range data.Items {
			switch it.Status {
			case localUpdUpdated:
				fmt.Fprintf(w, "%s: updated %s -> %s\n", it.Name, it.FromVersion, it.ToVersion)
			case localUpdWouldUpdate:
				fmt.Fprintf(w, "%s: would update %s -> %s\n", it.Name, it.FromVersion, it.ToVersion)
			case localUpdUnchanged:
				fmt.Fprintf(w, "%s: unchanged (%s)\n", it.Name, it.FromVersion)
			case localUpdSkipped:
				fmt.Fprintf(w, "%s: skipped (%s; use --force to overwrite)\n", it.Name, it.Reason)
			case localUpdFailed:
				fmt.Fprintf(w, "%s: failed [%s] %s\n", it.Name, it.Error.Code, it.Error.Message)
			}
		}
	}
	if failed == 0 {
		return app.Printer().Success("update", data, human)
	}
	if len(names) == 1 {
		return lastErr
	}
	if !app.Globals.JSON {
		human(app.Stdout)
	}
	return &PartialError{
		Err:  errs.New(errs.CodePartialFailure, "%d of %d skills failed to update", failed, len(names)),
		Data: data,
	}
}

// localUpdateOne 处理单个目标；返回 error 时调用方把该项标记为 failed。
func localUpdateOne(client registry.Client, inst *installer.Installer, cacheDir string,
	e *manifest.Entry, name, want string, o localUpdateOpts) (localUpdateItem, error) {
	item := localUpdateItem{Name: name}
	if e == nil {
		return item, errs.New(errs.CodeNotFound, "skill %s is not installed in %s", name, inst.SkillsDir).
			WithHint("run 'polaris-cli list --installed' or install it with 'polaris-cli install'")
	}
	item.Namespace = e.Namespace
	item.FromVersion = e.Version
	sv, err := client.Resolve(e.Namespace, name, want)
	if err != nil {
		return item, err
	}
	item.ToVersion = sv.Version
	st, err := inst.Check(e)
	if err != nil {
		return item, err
	}
	switch {
	case sv.Version == e.Version && st == installer.StatusOK:
		item.Status = localUpdUnchanged
		return item, nil
	case st == installer.StatusModified && !o.force:
		item.Status = localUpdSkipped
		item.Reason = "locally modified"
		return item, nil
	case o.dryRun:
		item.Status = localUpdWouldUpdate
		return item, nil
	}
	pkg, err := client.Fetch(e.Namespace, name, sv.Version, cacheDir)
	if err != nil {
		return item, err
	}
	if _, err := inst.Install(pkg, installer.InstallOptions{Force: o.force}); err != nil {
		return item, err
	}
	item.Status = localUpdUpdated
	return item, nil
}
