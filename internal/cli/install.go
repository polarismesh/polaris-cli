package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/installer"
	"github.com/polarismesh/polaris-cli/internal/registry"
)

// localInstallData 是 install 的 --json data。
type localInstallData struct {
	Namespace        string `json:"namespace"`
	Name             string `json:"name"`
	Version          string `json:"version"`
	RequestedVersion string `json:"requestedVersion"`
	PreviousVersion  string `json:"previousVersion"`
	Path             string `json:"path"`
	Status           string `json:"status"` // installed | updated | unchanged
	PackageDigest    string `json:"packageDigest"`
}

func newInstallCmd(app *App) *cobra.Command {
	var (
		ver   string
		dir   string
		force bool
	)
	cmd := &cobra.Command{
		Use:   "install <name> --version <v|latest>",
		Short: "Install a skill into the local skills directory",
		Long: "Download a published skill version from the Polaris Skill service and install it to <skillsDir>/<name>.\n" +
			"--version is required; use 'latest' for the currently active version.",
		Example: "  polaris-cli install demo --version latest\n  polaris-cli install demo --version 1.2.0 --dir ./skills",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return localRunInstall(app, args[0], ver, cmd.Flags().Changed("version"), dir, force)
		},
	}
	f := cmd.Flags()
	f.StringVar(&ver, "version", "", "version to install: a concrete version or 'latest' (required)")
	f.StringVar(&dir, "dir", "", localDirFlagUsage)
	f.BoolVar(&force, "force", false, "reinstall even if unchanged; overwrite unmanaged dirs or a skill from another namespace")
	return cmd
}

func localRunInstall(app *App, name, ver string, verSet bool, dir string, force bool) error {
	if err := registry.ValidateSegment("name", name); err != nil {
		return err
	}
	if !verSet || ver == "" {
		return errs.New(errs.CodeInvalidArgument, "--version is required").
			WithHint("pass a concrete version, or '--version latest' for the active version")
	}
	if ver != "latest" {
		if err := registry.ValidateSegment("version", ver); err != nil {
			return err
		}
	}
	cfg, err := localLoadConfig(app, dir)
	if err != nil {
		return err
	}
	if err := localRequireLogin(cfg); err != nil {
		return err
	}
	ns := cfg.Namespace
	if err := registry.ValidateSegment("namespace", ns); err != nil {
		return err
	}
	client, err := app.Registry(cfg)
	if err != nil {
		return err
	}
	defer client.Close()

	want := ver
	if ver == "latest" {
		want = ""
	}
	sv, err := client.Resolve(ns, name, want)
	if err != nil {
		return err
	}
	inst := localInstaller(app, cfg)

	if !force {
		entries, err := inst.List()
		if err != nil {
			return err
		}
		for _, e := range entries {
			if e.Name != name || e.Namespace != ns || e.Version != sv.Version {
				continue
			}
			st, err := inst.Check(e)
			if err != nil {
				return err
			}
			if st != installer.StatusOK {
				break
			}
			path := localEntryPath(cfg.SkillsDir, e.Dir)
			data := &localInstallData{Namespace: ns, Name: name, Version: e.Version, RequestedVersion: ver,
				PreviousVersion: e.Version, Path: path, Status: "unchanged", PackageDigest: e.PackageDigest}
			return app.Printer().Success("install", data, func(w io.Writer) {
				fmt.Fprintf(w, "%s/%s@%s is already installed at %s (unchanged)\n", ns, name, e.Version, path)
			})
		}
	}

	pkg, err := client.Fetch(ns, name, sv.Version, cfg.CacheDir)
	if err != nil {
		return err
	}
	res, err := inst.Install(pkg, installer.InstallOptions{Force: force})
	if err != nil {
		return err
	}
	status := "installed"
	if res.PreviousVersion != "" {
		status = "updated"
	}
	data := &localInstallData{Namespace: ns, Name: name, Version: res.Entry.Version, RequestedVersion: ver,
		PreviousVersion: res.PreviousVersion, Path: res.Path, Status: status, PackageDigest: res.Entry.PackageDigest}
	return app.Printer().Success("install", data, func(w io.Writer) {
		if status == "updated" {
			fmt.Fprintf(w, "Updated %s/%s %s -> %s at %s\n", ns, name, res.PreviousVersion, res.Entry.Version, res.Path)
			return
		}
		fmt.Fprintf(w, "Installed %s/%s@%s to %s\n", ns, name, res.Entry.Version, res.Path)
	})
}
