package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polarismesh/polaris-cli/internal/errs"
)

func TestUninstallRequiresYesWhenNonInteractive(t *testing.T) {
	e := localNewEnv(t, false)
	e.seed("default", "demo", "1.0.0")
	code, env := e.runJSON(nil, "uninstall", "demo")
	e.wantErr(env, errs.CodeInvalidArgument)
	if code != 2 || !strings.Contains(env.Error.Hint, "--yes") {
		t.Fatalf("code=%d %+v", code, env.Error)
	}
	// TTY 但 --json 也不可交互
	r := e.run("y\n", true, "uninstall", "demo", "--json")
	if r.code != 2 {
		t.Fatalf("%+v", r)
	}
	// 非 TTY 人类模式
	r = e.run("y\n", false, "uninstall", "demo")
	if r.code != 2 {
		t.Fatalf("%+v", r)
	}
	if e.read("demo/SKILL.md") == "" {
		t.Fatal("must stay installed")
	}
	code, env = e.runJSON(nil, "uninstall")
	e.wantErr(env, errs.CodeInvalidArgument)
	code, env = e.runJSON(nil, "uninstall", "../x", "--yes")
	e.wantErr(env, errs.CodeInvalidArgument)
}

func TestUninstallYes(t *testing.T) {
	e := localNewEnv(t, false) // 不需要登录
	e.seed("default", "demo", "1.0.0")
	e.seed("default", "tool", "2.0.0")
	var d localUninstallData
	code, _ := e.runJSON(&d, "uninstall", "demo", "tool", "demo", "--yes")
	if code != 0 || len(d.Items) != 2 || d.Failed != nil ||
		d.Items[0] != (localUninstallItem{Name: "demo", Version: "1.0.0", Path: filepath.Join(e.skills, "demo")}) ||
		d.Items[1].Name != "tool" {
		t.Fatalf("code=%d %+v", code, d)
	}
	for _, n := range []string{"demo", "tool"} {
		if _, err := os.Stat(filepath.Join(e.skills, n)); !os.IsNotExist(err) {
			t.Fatalf("%s not removed", n)
		}
	}
	if e.newRegCnt != 0 {
		t.Fatal("uninstall must not create registry")
	}
	code, env := e.runJSON(nil, "uninstall", "demo", "--yes")
	e.wantErr(env, errs.CodeNotFound)
	if code != 4 {
		t.Fatalf("code=%d", code)
	}
}

func TestUninstallUnmanagedNotRemoved(t *testing.T) {
	e := localNewEnv(t, false)
	own := filepath.Join(e.skills, "mine")
	if err := os.MkdirAll(own, 0o755); err != nil {
		t.Fatal(err)
	}
	code, env := e.runJSON(nil, "uninstall", "mine", "--yes")
	e.wantErr(env, errs.CodeNotFound)
	if code != 4 {
		t.Fatalf("code=%d", code)
	}
	if _, err := os.Stat(own); err != nil {
		t.Fatal("unmanaged dir removed")
	}
}

func TestUninstallPartial(t *testing.T) {
	e := localNewEnv(t, false)
	e.seed("default", "demo", "1.0.0")
	var d localUninstallData
	code, env := e.runJSON(&d, "uninstall", "demo", "nope", "--yes")
	e.wantErr(env, errs.CodePartialFailure)
	if code != 1 || len(d.Items) != 1 || d.Items[0].Name != "demo" || len(d.Failed) != 1 ||
		d.Failed[0].Name != "nope" || d.Failed[0].Error.Code != errs.CodeNotFound {
		t.Fatalf("code=%d %+v", code, d)
	}
}

func TestUninstallInteractive(t *testing.T) {
	e := localNewEnv(t, false)
	e.seed("default", "demo", "1.0.0")

	r := e.run("n\n", true, "uninstall", "demo")
	if r.code != 0 || !strings.Contains(r.stderr, "[y/N]") || !strings.Contains(r.stderr, "Aborted") {
		t.Fatalf("%+v", r)
	}
	if e.read("demo/SKILL.md") == "" {
		t.Fatal("must stay installed after abort")
	}
	r = e.run("", true, "uninstall", "demo") // EOF = 默认 N
	if r.code != 0 || !strings.Contains(r.stderr, "Aborted") {
		t.Fatalf("%+v", r)
	}

	r = e.run("y\n", true, "uninstall", "demo")
	if r.code != 0 || !strings.Contains(r.stdout, "Uninstalled demo@1.0.0") {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(filepath.Join(e.skills, "demo")); !os.IsNotExist(err) {
		t.Fatal("not removed")
	}
	// 未安装：不提示，直接 NOT_FOUND
	r = e.run("", true, "uninstall", "demo")
	if r.code != 4 || strings.Contains(r.stderr, "[y/N]") {
		t.Fatalf("%+v", r)
	}
}
