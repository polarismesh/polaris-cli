package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/manifest"
	"github.com/polarismesh/polaris-cli/internal/registry/registrytest"
)

func TestListRequiresInstalledFlag(t *testing.T) {
	e := localNewEnv(t, false)
	code, env := e.runJSON(nil, "list")
	e.wantErr(env, errs.CodeInvalidArgument)
	if code != 2 || !strings.Contains(env.Error.Hint, "search") {
		t.Fatalf("code=%d hint=%q", code, env.Error.Hint)
	}
}

func TestListEmpty(t *testing.T) {
	e := localNewEnv(t, false)
	r := e.run("", false, "list", "--installed", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"items":[]`) {
		t.Fatalf("%+v", r)
	}
	var d localListData
	code, _ := e.runJSON(&d, "list", "--installed")
	if code != 0 || d.SkillsDir != e.skills || len(d.Items) != 0 {
		t.Fatalf("code=%d %+v", code, d)
	}
	if _, err := os.Stat(e.skills); !os.IsNotExist(err) {
		t.Fatal("list must not create skills dir")
	}
	r = e.run("", false, "list", "--installed")
	if r.code != 0 || !strings.Contains(r.stdout, "No skills installed") {
		t.Fatalf("%+v", r)
	}
	if e.newRegCnt != 0 {
		t.Fatal("list must not create registry")
	}
}

func TestListStatuses(t *testing.T) {
	e := localNewEnv(t, false) // 未登录也可用
	e.fake.Put(&registrytest.Skill{Namespace: "other", Name: "gone", ActiveVersion: "1", Versions: map[string]map[string]string{
		"1": {"SKILL.md": "# gone"},
	}})
	e.seed("default", "tool", "2.0.0")
	e.seed("default", "demo", "1.0.0")
	e.seed("other", "gone", "1")
	if err := os.WriteFile(filepath.Join(e.skills, "tool", "extra.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(e.skills, "gone")); err != nil {
		t.Fatal(err)
	}

	var d localListData
	code, _ := e.runJSON(&d, "list", "--installed")
	if code != 0 || len(d.Items) != 3 {
		t.Fatalf("code=%d %+v", code, d)
	}
	want := []struct{ name, ns, ver, status string }{
		{"demo", "default", "1.0.0", "ok"},
		{"gone", "other", "1", "missing"},
		{"tool", "default", "2.0.0", "modified"},
	}
	for i, w := range want {
		it := d.Items[i]
		if it.Name != w.name || it.Namespace != w.ns || it.Version != w.ver || it.Status != w.status ||
			it.Path != filepath.Join(e.skills, w.name) || it.InstalledAt.IsZero() {
			t.Fatalf("item %d = %+v, want %+v", i, it, w)
		}
	}

	r := e.run("", false, "list", "--installed")
	if r.code != 0 || !strings.Contains(r.stdout, "NAME") || !strings.Contains(r.stdout, "modified") ||
		!strings.Contains(r.stdout, "missing") {
		t.Fatalf("%+v", r)
	}
	if e.newRegCnt != 0 {
		t.Fatal("list must not create registry")
	}
}

func TestListTamperedAndCorruptManifest(t *testing.T) {
	e := localNewEnv(t, false)
	e.seed("default", "demo", "1.0.0")
	m, err := manifest.Load(e.skills)
	if err != nil {
		t.Fatal(err)
	}
	m.Skills["demo"].Dir = "../escape"
	if err := manifest.Save(e.skills, m); err != nil {
		t.Fatal(err)
	}
	var d localListData
	r := e.run("", false, "list", "--installed", "--json")
	if r.code != 0 || !strings.Contains(r.stderr, "Warning") {
		t.Fatalf("%+v", r)
	}
	code, _ := e.runJSON(&d, "list", "--installed")
	if code != 0 || len(d.Items) != 1 || d.Items[0].Status != "modified" {
		t.Fatalf("code=%d %+v", code, d)
	}

	if err := os.WriteFile(filepath.Join(e.skills, manifest.FileName), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, env := e.runJSON(nil, "list", "--installed")
	e.wantErr(env, errs.CodeDisk)
	if code != 7 {
		t.Fatalf("code=%d", code)
	}
}
