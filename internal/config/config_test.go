package config

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/polarismesh/polaris-cli/internal/errs"
)

func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{EnvHome, EnvToken, EnvNamespace, EnvSkillsDir, EnvSkillAddr, EnvDiscoverAddr} {
		t.Setenv(k, "")
	}
}

func TestHomeDir(t *testing.T) {
	clearEnv(t)
	uh, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no user home")
	}
	got, err := HomeDir()
	if err != nil || got != filepath.Join(uh, ".polaris-cli") {
		t.Fatalf("HomeDir() = %q, %v", got, err)
	}
	dir := t.TempDir()
	t.Setenv(EnvHome, dir)
	if got, err = HomeDir(); err != nil || got != dir {
		t.Fatalf("HomeDir() with env = %q, %v", got, err)
	}
	t.Setenv(EnvHome, "~/x")
	if got, _ = HomeDir(); got != filepath.Join(uh, "x") {
		t.Fatalf("HomeDir() tilde = %q", got)
	}
}

func TestLoadMissing(t *testing.T) {
	f, err := Load(filepath.Join(t.TempDir(), "nope"))
	if err != nil || f == nil || *f != (File{}) {
		t.Fatalf("Load missing = %+v, %v", f, err)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	home := filepath.Join(t.TempDir(), "a", "home")
	in := &File{
		SkillAddress: "h:8094", DiscoverAddress: "h:8091", Token: "tok", Namespace: "ns",
		SkillsDir: "/s", ConnectTimeout: Duration(2 * time.Second), DownloadTimeout: Duration(90 * time.Second),
	}
	if err := Save(home, in); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(home, "config.yaml"))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("config perm = %v, %v", st.Mode(), err)
		}
		hs, _ := os.Stat(home)
		if hs.Mode().Perm() != 0o700 {
			t.Fatalf("home perm = %v", hs.Mode())
		}
	}
	entries, _ := os.ReadDir(home)
	if len(entries) != 1 {
		t.Fatalf("leftover temp files: %v", entries)
	}
	raw, _ := os.ReadFile(filepath.Join(home, "config.yaml"))
	if !strings.Contains(string(raw), "connectTimeout: 2s") || !strings.Contains(string(raw), "downloadTimeout: 1m30s") ||
		strings.Contains(string(raw), "messageTimeout") || !strings.Contains(string(raw), "version: 1") {
		t.Fatalf("unexpected yaml:\n%s", raw)
	}
	out, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	in.Version = FileVersion
	if *out != *in {
		t.Fatalf("round trip: got %+v want %+v", out, in)
	}
	// 覆盖写
	in.Token = "tok2"
	if err := Save(home, in); err != nil {
		t.Fatal(err)
	}
	if out, _ = Load(home); out.Token != "tok2" {
		t.Fatalf("overwrite failed: %+v", out)
	}
}

func TestLoadErrors(t *testing.T) {
	home := t.TempDir()
	p := filepath.Join(home, "config.yaml")
	cases := map[string]string{
		"bad yaml":     "version: [",
		"bad duration": "connectTimeout: abc\n",
		"int duration": "connectTimeout: [1]\n",
		"negative":     "connectTimeout: -1s\n",
		"new version":  "version: 99\n",
	}
	for name, content := range cases {
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(home)
		if errs.CodeOf(err) != errs.CodeInvalidArgument {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if err := os.WriteFile(p, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if f, err := Load(home); err != nil || *f != (File{}) {
		t.Fatalf("empty file: %+v %v", f, err)
	}
}

func TestLoadWarnsOnOpenPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("posix permissions only")
	}
	home := t.TempDir()
	p := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(p, []byte("token: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	old := warnOutput
	warnOutput = &buf
	defer func() { warnOutput = old }()
	f, err := Load(home)
	if err != nil || f.Token != "x" {
		t.Fatalf("Load = %+v, %v", f, err)
	}
	if !strings.Contains(buf.String(), "0644") || strings.Contains(buf.String(), "token: x") {
		t.Fatalf("warning = %q", buf.String())
	}
	buf.Reset()
	_ = os.Chmod(p, 0o600)
	_, _ = Load(home)
	if buf.Len() != 0 {
		t.Fatalf("unexpected warning: %q", buf.String())
	}
}

func TestResolvePriority(t *testing.T) {
	clearEnv(t)
	home := t.TempDir()
	uh, _ := os.UserHomeDir()
	f := &File{SkillAddress: "file:8094", DiscoverAddress: "file:8091", Token: "ftok", Namespace: "fns",
		SkillsDir: "~/fs", MessageTimeout: Duration(3 * time.Second)}

	r, err := Resolve(home, f, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	want := Resolved{
		Home: home, ConfigPath: filepath.Join(home, "config.yaml"),
		SkillAddress: "file:8094", DiscoverAddress: "file:8091", Token: "ftok", Namespace: "fns",
		SkillsDir: filepath.Join(uh, "fs"), CacheDir: filepath.Join(home, "cache"),
		SDKDataDir: filepath.Join(home, "sdk"), LogDir: filepath.Join(home, "logs"),
		MessageTimeout: 3 * time.Second, LoggedIn: true,
	}
	if *r != want {
		t.Fatalf("file only:\n got %+v\nwant %+v", *r, want)
	}

	t.Setenv(EnvSkillAddr, "env:8094")
	t.Setenv(EnvDiscoverAddr, "env:8091")
	t.Setenv(EnvToken, "etok")
	t.Setenv(EnvNamespace, "ens")
	envSkills := filepath.Join(t.TempDir(), "env-skills")
	t.Setenv(EnvSkillsDir, envSkills)
	r, _ = Resolve(home, f, Overrides{})
	if r.SkillAddress != "env:8094" || r.DiscoverAddress != "env:8091" || r.Token != "etok" ||
		r.Namespace != "ens" || r.SkillsDir != envSkills {
		t.Fatalf("env: %+v", r)
	}

	r, _ = Resolve(home, f, Overrides{SkillAddress: "o:1", DiscoverAddress: "o:2", Namespace: "ons", SkillsDir: "rel"})
	cwd, _ := os.Getwd()
	if r.SkillAddress != "o:1" || r.DiscoverAddress != "o:2" || r.Namespace != "ons" || r.Token != "etok" ||
		r.SkillsDir != filepath.Join(cwd, "rel") {
		t.Fatalf("overrides: %+v", r)
	}
}

func TestResolveDefaults(t *testing.T) {
	clearEnv(t)
	home := t.TempDir()
	r, err := Resolve(home, nil, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	uh, _ := os.UserHomeDir()
	if r.Namespace != DefaultNamespace || r.LoggedIn || r.SkillsDir != filepath.Join(uh, ".skills") {
		t.Fatalf("defaults: %+v", r)
	}
	r, _ = Resolve(home, &File{SkillAddress: "a:1", Token: "t"}, Overrides{})
	if r.LoggedIn {
		t.Fatal("LoggedIn without discover address")
	}
}

func TestDurationYAML(t *testing.T) {
	var v struct {
		D Duration `yaml:"d"`
	}
	if err := yaml.Unmarshal([]byte(`d: "1m5s"`), &v); err != nil || time.Duration(v.D) != 65*time.Second {
		t.Fatalf("unmarshal: %v %v", v.D, err)
	}
	if err := yaml.Unmarshal([]byte(`d: ""`), &v); err != nil || v.D != 0 {
		t.Fatalf("unmarshal empty: %v %v", v.D, err)
	}
	b, err := yaml.Marshal(struct {
		D Duration `yaml:"d"`
	}{Duration(1500 * time.Millisecond)})
	if err != nil || strings.TrimSpace(string(b)) != "d: 1.5s" {
		t.Fatalf("marshal: %q %v", b, err)
	}
}
