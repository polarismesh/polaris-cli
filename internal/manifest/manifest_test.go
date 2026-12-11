package manifest

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/polarismesh/polaris-cli/internal/errs"
)

func TestLoadMissingReturnsEmpty(t *testing.T) {
	dir := t.TempDir()
	m, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if m.SchemaVersion != SchemaVersion || m.Skills == nil || len(m.Skills) != 0 {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	// 目录本身不存在也视为空清单
	m, err = Load(filepath.Join(dir, "nope"))
	if err != nil || len(m.Skills) != 0 {
		t.Fatalf("Load non-existent dir: %+v %v", m, err)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	m := &Manifest{Skills: map[string]*Entry{
		"demo": {Namespace: "default", Name: "demo", Version: "1.0.0", Dir: "demo",
			PackageDigest: "pd", TreeDigest: "td", SkillAddress: "127.0.0.1:8094", InstalledAt: at, CLIVersion: "dev"},
	}}
	if err := Save(dir, m); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.SchemaVersion != SchemaVersion {
		t.Fatalf("schema = %d", got.SchemaVersion)
	}
	e := got.Skills["demo"]
	if e == nil || *e != *m.Skills["demo"] {
		t.Fatalf("round trip mismatch: %+v", e)
	}
	st, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o644 {
		t.Fatalf("perm = %v", st.Mode().Perm())
	}
	assertNoTemp(t, dir)

	// 覆盖写
	delete(m.Skills, "demo")
	if err := Save(dir, m); err != nil {
		t.Fatal(err)
	}
	got, err = Load(dir)
	if err != nil || len(got.Skills) != 0 {
		t.Fatalf("after overwrite: %+v %v", got, err)
	}
	assertNoTemp(t, dir)
}

func TestSaveNilSkillsWritesObject(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, &Manifest{}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"skills": {}`) || !strings.Contains(string(b), `"schemaVersion": 1`) {
		t.Fatalf("unexpected content: %s", b)
	}
}

func TestSaveCreatesDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	if err := Save(dir, &Manifest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); err != nil {
		t.Fatal(err)
	}
}

func TestSaveFailureLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	// 清单路径被一个非空目录占据 -> rename 失败
	if err := os.MkdirAll(filepath.Join(dir, FileName, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := Save(dir, &Manifest{})
	if errs.CodeOf(err) != errs.CodeDisk {
		t.Fatalf("want DISK_ERROR, got %v", err)
	}
	assertNoTemp(t, dir)
}

func TestLoadCorruptBacksUp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixed := time.Unix(1700000000, 0)
	old := now
	now = func() time.Time { return fixed }
	defer func() { now = old }()

	_, err := Load(dir)
	if errs.CodeOf(err) != errs.CodeDisk {
		t.Fatalf("want DISK_ERROR, got %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("corrupt manifest should be moved away, stat err=%v", err)
	}
	backup := path + ".corrupt-1700000000"
	b, err := os.ReadFile(backup)
	if err != nil || string(b) != "{not json" {
		t.Fatalf("backup content: %q %v", b, err)
	}

	// 再次损坏同一秒：不覆盖已有备份
	if err := os.WriteFile(path, []byte("[["), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); errs.CodeOf(err) != errs.CodeDisk {
		t.Fatalf("want DISK_ERROR, got %v", err)
	}
	if b, _ := os.ReadFile(backup); string(b) != "{not json" {
		t.Fatalf("first backup overwritten: %q", b)
	}
	if b, err := os.ReadFile(backup + "-1"); err != nil || string(b) != "[[" {
		t.Fatalf("second backup: %q %v", b, err)
	}

	// 不自动重建：之后 Load 视为空清单（文件已不存在），但不会写回
	m, err := Load(dir)
	if err != nil || len(m.Skills) != 0 {
		t.Fatalf("after backup: %+v %v", m, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("Load must not recreate manifest")
	}
}

func TestLoadNewerSchemaRejected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte(`{"schemaVersion":99,"skills":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); errs.CodeOf(err) != errs.CodeDisk {
		t.Fatalf("want DISK_ERROR, got %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("newer manifest must not be moved: %v", err)
	}
}

func TestLoadNormalizes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(`{"skills":{"a":null}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m.SchemaVersion != SchemaVersion || len(m.Skills) != 0 {
		t.Fatalf("not normalized: %+v", m)
	}
}

func assertNoTemp(t *testing.T, dir string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("temp file left: %s", e.Name())
		}
	}
}
