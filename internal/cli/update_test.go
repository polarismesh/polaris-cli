package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polarismesh/polaris-cli/internal/errs"
)

func TestUpdateArgValidation(t *testing.T) {
	e := localNewEnv(t, true)
	cases := [][]string{
		{"update"},
		{"update", "demo", "--all"},
		{"update", "--all", "--version", "1.0.0"},
		{"update", "demo", "tool", "--version", "1.0.0"},
		{"update", "demo", "--version", ""},
		{"update", "a/b"},
		{"update", "demo", "--version", "x@y"},
	}
	for _, args := range cases {
		code, env := e.runJSON(nil, args...)
		e.wantErr(env, errs.CodeInvalidArgument)
		if code != 2 {
			t.Fatalf("%v: code=%d", args, code)
		}
	}
	if e.newRegCnt != 0 {
		t.Fatal("registry must not be created for invalid args")
	}
}

func TestUpdateNotLoggedIn(t *testing.T) {
	e := localNewEnv(t, false)
	code, env := e.runJSON(nil, "update", "--all")
	e.wantErr(env, errs.CodeNotLoggedIn)
	if code != 3 {
		t.Fatalf("code=%d", code)
	}
}

func TestUpdateSingle(t *testing.T) {
	e := localNewEnv(t, true)
	e.seed("default", "demo", "1.0.0")

	// dry-run：不下载、不改动
	var d localUpdateData
	code, _ := e.runJSON(&d, "update", "demo", "--dry-run")
	if code != 0 || len(d.Items) != 1 || d.Items[0] != (localUpdateItem{Name: "demo", Namespace: "default",
		FromVersion: "1.0.0", ToVersion: "1.1.0", Status: "would-update"}) {
		t.Fatalf("dry-run: code=%d %+v", code, d)
	}
	if e.fake.Calls["Fetch"] != 1 || e.read("demo/SKILL.md") != "# demo 1.0.0" { // 1 = seed
		t.Fatal("dry-run must not fetch/install")
	}

	d = localUpdateData{}
	code, _ = e.runJSON(&d, "update", "demo")
	if code != 0 || d.Items[0].Status != "updated" || d.Items[0].ToVersion != "1.1.0" {
		t.Fatalf("update: code=%d %+v", code, d)
	}
	if e.read("demo/SKILL.md") != "# demo 1.1.0" || !e.fake.Closed {
		t.Fatal("not updated / client not closed")
	}

	d = localUpdateData{}
	code, _ = e.runJSON(&d, "update", "demo")
	if code != 0 || d.Items[0].Status != "unchanged" || d.Items[0].FromVersion != "1.1.0" {
		t.Fatalf("unchanged: code=%d %+v", code, d)
	}

	// --version 指定（降级）
	d = localUpdateData{}
	code, _ = e.runJSON(&d, "update", "demo", "--version", "1.0.0")
	if code != 0 || d.Items[0].Status != "updated" || d.Items[0].ToVersion != "1.0.0" {
		t.Fatalf("pin version: code=%d %+v", code, d)
	}
	d = localUpdateData{}
	code, _ = e.runJSON(&d, "update", "demo", "--version", "latest")
	if code != 0 || d.Items[0].ToVersion != "1.1.0" {
		t.Fatalf("latest: code=%d %+v", code, d)
	}
}

func TestUpdateModifiedAndMissing(t *testing.T) {
	e := localNewEnv(t, true)
	e.seed("default", "demo", "1.0.0")
	if err := os.WriteFile(filepath.Join(e.skills, "demo", "old.txt"), []byte("local edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	var d localUpdateData
	code, _ := e.runJSON(&d, "update", "demo")
	if code != 0 || d.Items[0].Status != "skipped" || d.Items[0].Reason != "locally modified" {
		t.Fatalf("skipped: code=%d %+v", code, d)
	}
	if e.read("demo/old.txt") != "local edit" {
		t.Fatal("modified skill must not be overwritten")
	}
	d = localUpdateData{}
	code, _ = e.runJSON(&d, "update", "demo", "--dry-run")
	if code != 0 || d.Items[0].Status != "skipped" {
		t.Fatalf("dry-run skipped: %+v", d)
	}
	d = localUpdateData{}
	code, _ = e.runJSON(&d, "update", "demo", "--force")
	if code != 0 || d.Items[0].Status != "updated" || e.read("demo/SKILL.md") != "# demo 1.1.0" {
		t.Fatalf("force: code=%d %+v", code, d)
	}

	// 同版本但目录缺失 -> 重新安装
	if err := os.RemoveAll(filepath.Join(e.skills, "demo")); err != nil {
		t.Fatal(err)
	}
	d = localUpdateData{}
	code, _ = e.runJSON(&d, "update", "demo")
	if code != 0 || d.Items[0].Status != "updated" || e.read("demo/SKILL.md") != "# demo 1.1.0" {
		t.Fatalf("missing: code=%d %+v", code, d)
	}
}

func TestUpdateNotInstalled(t *testing.T) {
	e := localNewEnv(t, true)
	code, env := e.runJSON(nil, "update", "demo")
	e.wantErr(env, errs.CodeNotFound)
	if code != 4 {
		t.Fatalf("code=%d", code)
	}
}

func TestUpdateAll(t *testing.T) {
	e := localNewEnv(t, true)

	// 空清单
	var d localUpdateData
	code, _ := e.runJSON(&d, "update", "--all")
	if code != 0 || d.Items == nil || len(d.Items) != 0 {
		t.Fatalf("empty: code=%d %+v", code, d)
	}

	e.seed("default", "demo", "1.0.0")
	e.seed("default", "tool", "2.0.0")
	d = localUpdateData{}
	code, _ = e.runJSON(&d, "update", "--all")
	if code != 0 || len(d.Items) != 2 || d.Items[0].Name != "demo" || d.Items[0].Status != "updated" ||
		d.Items[1].Name != "tool" || d.Items[1].Status != "unchanged" {
		t.Fatalf("all: code=%d %+v", code, d)
	}
}

func TestUpdatePartialFailure(t *testing.T) {
	e := localNewEnv(t, true)
	e.seed("default", "demo", "1.0.0")
	e.seed("default", "tool", "1.0.0")
	e.fake.SetActive("default", "tool", "") // 服务端下线 -> Resolve NOT_FOUND

	var d localUpdateData
	code, env := e.runJSON(&d, "update", "--all")
	e.wantErr(env, errs.CodePartialFailure)
	if code != 1 || len(d.Items) != 2 {
		t.Fatalf("code=%d %+v", code, d)
	}
	if d.Items[0].Status != "updated" || d.Items[1].Status != "failed" || d.Items[1].Error == nil ||
		d.Items[1].Error.Code != errs.CodeNotFound {
		t.Fatalf("items: %+v", d.Items)
	}
	if e.read("demo/SKILL.md") != "# demo 1.1.0" || e.read("tool/SKILL.md") != "# tool 1" {
		t.Fatal("unexpected files")
	}

	// 名称列表中含未安装项
	d = localUpdateData{}
	code, env = e.runJSON(&d, "update", "demo", "nope")
	e.wantErr(env, errs.CodePartialFailure)
	if code != 1 || d.Items[0].Status != "unchanged" || d.Items[1].Error.Code != errs.CodeNotFound {
		t.Fatalf("code=%d %+v", code, d)
	}

	// 单个目标失败 -> 直接返回该错误码
	code, env = e.runJSON(nil, "update", "tool")
	e.wantErr(env, errs.CodeNotFound)
	if code != 4 {
		t.Fatalf("code=%d", code)
	}

	// 人类模式：输出逐项结果
	r := e.run("", false, "update", "--all")
	if r.code != 1 || !strings.Contains(r.stdout, "tool: failed") || !strings.Contains(r.stderr, "PARTIAL_FAILURE") {
		t.Fatalf("%+v", r)
	}
}
