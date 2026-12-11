package installer

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofrs/flock"

	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/manifest"
	"github.com/polarismesh/polaris-cli/internal/registry"
	"github.com/polarismesh/polaris-cli/internal/registry/registrytest"
)

type env struct {
	t     *testing.T
	fake  *registrytest.Fake
	cache string
	inst  *Installer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	fake := registrytest.New(
		&registrytest.Skill{Namespace: "default", Name: "demo", ActiveVersion: "1.1.0", Versions: map[string]map[string]string{
			"1.0.0": {"SKILL.md": "# demo v1", "old.txt": "only in v1", "scripts/run.sh": "echo v1"},
			"1.1.0": {"SKILL.md": "# demo v1.1", "scripts/run.sh": "echo v1.1", "docs/a/b.md": "deep"},
		}},
		&registrytest.Skill{Namespace: "other", Name: "demo", ActiveVersion: "9.0.0", Versions: map[string]map[string]string{
			"9.0.0": {"SKILL.md": "# other demo"},
		}},
		&registrytest.Skill{Namespace: "default", Name: "noskill", ActiveVersion: "1.0.0", Versions: map[string]map[string]string{
			"1.0.0": {"README.md": "no entry file"},
		}},
	)
	fixed := time.Date(2026, 12, 10, 1, 2, 3, 0, time.UTC)
	return &env{
		t:     t,
		fake:  fake,
		cache: filepath.Join(root, "cache"),
		inst: &Installer{SkillsDir: filepath.Join(root, "skills"), SkillAddress: "127.0.0.1:8094",
			CLIVersion: "test", Now: func() time.Time { return fixed }},
	}
}

func (e *env) fetch(ns, name, ver string) *registry.Package {
	e.t.Helper()
	pkg, err := e.fake.Fetch(ns, name, ver, e.cache)
	if err != nil {
		e.t.Fatalf("fetch: %v", err)
	}
	return pkg
}

func (e *env) install(ns, name, ver string, force bool) (*InstallResult, error) {
	e.t.Helper()
	return e.inst.Install(e.fetch(ns, name, ver), InstallOptions{Force: force})
}

func (e *env) mustInstall(ns, name, ver string) *InstallResult {
	e.t.Helper()
	res, err := e.install(ns, name, ver, false)
	if err != nil {
		e.t.Fatalf("install %s/%s@%s: %v", ns, name, ver, err)
	}
	return res
}

func (e *env) manifest() *manifest.Manifest {
	e.t.Helper()
	m, err := manifest.Load(e.inst.SkillsDir)
	if err != nil {
		e.t.Fatalf("load manifest: %v", err)
	}
	return m
}

func (e *env) read(rel string) string {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.inst.SkillsDir, filepath.FromSlash(rel)))
	if err != nil {
		e.t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

func (e *env) status(name string) Status {
	e.t.Helper()
	ent := e.manifest().Skills[name]
	if ent == nil {
		e.t.Fatalf("no manifest entry for %s", name)
	}
	st, err := e.inst.Check(ent)
	if err != nil {
		e.t.Fatalf("check: %v", err)
	}
	return st
}

// assertNoResidue 断言 skillsDir 下没有 staging/backup/trash/清单临时文件。
func (e *env) assertNoResidue() {
	e.t.Helper()
	ents, err := os.ReadDir(e.inst.SkillsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		e.t.Fatal(err)
	}
	for _, d := range ents {
		n := d.Name()
		if strings.HasPrefix(n, stagingPrefix) || strings.HasPrefix(n, backupPrefix) ||
			strings.HasPrefix(n, trashPrefix) || strings.Contains(n, ".tmp-") ||
			strings.Contains(n, "staging") || strings.Contains(n, "backup") || strings.Contains(n, "trash") {
			e.t.Fatalf("residue left in skills dir: %s", n)
		}
	}
}

func wantCode(t *testing.T, err error, code errs.Code) {
	t.Helper()
	if errs.CodeOf(err) != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

func TestInstallFresh(t *testing.T) {
	e := newEnv(t)
	pkg := e.fetch("default", "demo", "1.0.0")
	// SDK 私有文件、可执行位
	if err := os.WriteFile(filepath.Join(pkg.RootDir, sdkPrivateFile), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(pkg.RootDir, "scripts", "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pkg.RootDir, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	res, err := e.inst.Install(pkg, InstallOptions{})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	wantPath := filepath.Join(e.inst.SkillsDir, "demo")
	if res.Path != wantPath || res.PreviousVersion != "" {
		t.Fatalf("result: %+v", res)
	}
	if got := e.read("demo/SKILL.md"); got != "# demo v1" {
		t.Fatalf("SKILL.md = %q", got)
	}
	if _, err := os.Stat(filepath.Join(wantPath, sdkPrivateFile)); !os.IsNotExist(err) {
		t.Fatalf("%s must be excluded", sdkPrivateFile)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(filepath.Join(wantPath, "scripts", "run.sh"))
		if fi.Mode().Perm() != 0o755 {
			t.Fatalf("exec perm = %v", fi.Mode().Perm())
		}
		fi, _ = os.Stat(filepath.Join(wantPath, "old.txt"))
		if fi.Mode().Perm() != 0o644 {
			t.Fatalf("file perm = %v", fi.Mode().Perm())
		}
		for _, d := range []string{"", "scripts", "empty"} {
			fi, err := os.Stat(filepath.Join(wantPath, d))
			if err != nil || fi.Mode().Perm() != 0o755 {
				t.Fatalf("dir %q perm = %v err=%v", d, fi.Mode().Perm(), err)
			}
		}
	}
	m := e.manifest()
	ent := m.Skills["demo"]
	if ent == nil {
		t.Fatal("no manifest entry")
	}
	td, _ := TreeDigest(wantPath)
	want := manifest.Entry{Namespace: "default", Name: "demo", Version: "1.0.0", Dir: "demo",
		PackageDigest: pkg.Digest, TreeDigest: td, SkillAddress: "127.0.0.1:8094",
		InstalledAt: time.Date(2026, 12, 10, 1, 2, 3, 0, time.UTC), CLIVersion: "test"}
	if *ent != want || *res.Entry != want {
		t.Fatalf("entry = %+v, want %+v", ent, want)
	}
	if e.status("demo") != StatusOK {
		t.Fatal("status not ok")
	}
	if _, err := os.Stat(filepath.Join(e.inst.SkillsDir, lockFileName)); err != nil {
		t.Fatalf("lock file: %v", err)
	}
	e.assertNoResidue()
}

func TestInstallUpgradeReplacesTree(t *testing.T) {
	e := newEnv(t)
	e.mustInstall("default", "demo", "1.0.0")
	res := e.mustInstall("default", "demo", "1.1.0")
	if res.PreviousVersion != "1.0.0" || res.Entry.Version != "1.1.0" {
		t.Fatalf("result: %+v", res)
	}
	if got := e.read("demo/SKILL.md"); got != "# demo v1.1" {
		t.Fatalf("SKILL.md = %q", got)
	}
	if got := e.read("demo/docs/a/b.md"); got != "deep" {
		t.Fatalf("b.md = %q", got)
	}
	if _, err := os.Stat(filepath.Join(e.inst.SkillsDir, "demo", "old.txt")); !os.IsNotExist(err) {
		t.Fatal("file from old version must be gone")
	}
	if v := e.manifest().Skills["demo"].Version; v != "1.1.0" {
		t.Fatalf("manifest version = %s", v)
	}
	if e.status("demo") != StatusOK {
		t.Fatal("status not ok")
	}
	e.assertNoResidue()
}

func TestInstallSameVersionAgain(t *testing.T) {
	e := newEnv(t)
	first := e.mustInstall("default", "demo", "1.0.0")
	second := e.mustInstall("default", "demo", "1.0.0")
	if second.PreviousVersion != "1.0.0" || second.Entry.TreeDigest != first.Entry.TreeDigest {
		t.Fatalf("reinstall result: %+v", second)
	}
	if e.status("demo") != StatusOK {
		t.Fatal("status not ok")
	}
	e.assertNoResidue()
}

func TestInstallConflictUnmanagedDir(t *testing.T) {
	e := newEnv(t)
	own := filepath.Join(e.inst.SkillsDir, "demo")
	if err := os.MkdirAll(own, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(own, "mine.txt"), []byte("user data"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := e.install("default", "demo", "1.0.0", false)
	wantCode(t, err, errs.CodeConflict)
	if e.read("demo/mine.txt") != "user data" {
		t.Fatal("unmanaged dir modified")
	}
	if len(e.manifest().Skills) != 0 {
		t.Fatal("manifest must stay empty")
	}
	e.assertNoResidue()

	// Force 覆盖
	if _, err := e.install("default", "demo", "1.0.0", true); err != nil {
		t.Fatalf("force install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(own, "mine.txt")); !os.IsNotExist(err) {
		t.Fatal("force install should replace dir")
	}
	if e.status("demo") != StatusOK {
		t.Fatal("status not ok")
	}
	e.assertNoResidue()
}

func TestInstallConflictUnmanagedFile(t *testing.T) {
	e := newEnv(t)
	if err := os.MkdirAll(e.inst.SkillsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.inst.SkillsDir, "demo"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := e.install("default", "demo", "1.0.0", false)
	wantCode(t, err, errs.CodeConflict)
	if _, err := e.install("default", "demo", "1.0.0", true); err != nil {
		t.Fatalf("force: %v", err)
	}
	e.assertNoResidue()
}

func TestInstallConflictNamespace(t *testing.T) {
	e := newEnv(t)
	e.mustInstall("default", "demo", "1.0.0")
	_, err := e.install("other", "demo", "9.0.0", false)
	wantCode(t, err, errs.CodeConflict)
	if e.read("demo/SKILL.md") != "# demo v1" || e.manifest().Skills["demo"].Namespace != "default" {
		t.Fatal("existing install changed")
	}
	e.assertNoResidue()

	res, err := e.install("other", "demo", "9.0.0", true)
	if err != nil {
		t.Fatalf("force: %v", err)
	}
	if res.PreviousVersion != "1.0.0" || e.manifest().Skills["demo"].Namespace != "other" {
		t.Fatalf("force result %+v", res)
	}
	e.assertNoResidue()
}

func TestInstallManagedButMissingDir(t *testing.T) {
	e := newEnv(t)
	e.mustInstall("default", "demo", "1.0.0")
	if err := os.RemoveAll(filepath.Join(e.inst.SkillsDir, "demo")); err != nil {
		t.Fatal(err)
	}
	if e.status("demo") != StatusMissing {
		t.Fatal("want missing")
	}
	e.mustInstall("default", "demo", "1.1.0")
	if e.status("demo") != StatusOK {
		t.Fatal("want ok")
	}
	e.assertNoResidue()
}

func TestInstallPackageInvalid(t *testing.T) {
	e := newEnv(t)
	_, err := e.install("default", "noskill", "1.0.0", false)
	wantCode(t, err, errs.CodePackageInvalid)
	e.assertNoResidue()
	if _, err := os.Stat(filepath.Join(e.inst.SkillsDir, "noskill")); !os.IsNotExist(err) {
		t.Fatal("target must not exist")
	}

	if runtime.GOOS == "windows" {
		return
	}
	// 符号链接 -> PACKAGE_INVALID，旧版本保持可用
	e.mustInstall("default", "demo", "1.0.0")
	pkg := e.fetch("default", "demo", "1.1.0")
	if err := os.Symlink("/etc/passwd", filepath.Join(pkg.RootDir, "docs", "link")); err != nil {
		t.Fatal(err)
	}
	_, err = e.inst.Install(pkg, InstallOptions{Force: true})
	wantCode(t, err, errs.CodePackageInvalid)
	if e.read("demo/SKILL.md") != "# demo v1" || e.status("demo") != StatusOK {
		t.Fatal("old version must stay intact")
	}
	e.assertNoResidue()

	// 包根目录本身不存在
	_, err = e.inst.Install(&registry.Package{Namespace: "default", Name: "ghost", Version: "1", RootDir: filepath.Join(e.cache, "nope")}, InstallOptions{})
	wantCode(t, err, errs.CodePackageInvalid)
	e.assertNoResidue()
}

func TestInstallRejectsBadName(t *testing.T) {
	e := newEnv(t)
	pkg := e.fetch("default", "demo", "1.0.0")
	for _, n := range []string{"", ".", "..", "../evil", "a/b", `a\b`, "a:b", "a@b", " a", ".polaris-cli-x", "a\x01"} {
		p := *pkg
		p.Name = n
		_, err := e.inst.Install(&p, InstallOptions{Force: true})
		wantCode(t, err, errs.CodeInvalidArgument)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(e.inst.SkillsDir), "evil")); !os.IsNotExist(err) {
		t.Fatal("path traversal")
	}
}

// failRename 返回一个 renameFunc：当 match(old,new) 为真时返回错误，其余调用真实 os.Rename。
func failRename(t *testing.T, match func(oldp, newp string) bool) {
	t.Helper()
	orig := renameFunc
	renameFunc = func(oldp, newp string) error {
		if match(oldp, newp) {
			return errors.New("injected rename failure")
		}
		return orig(oldp, newp)
	}
	t.Cleanup(func() { renameFunc = orig })
}

func TestInstallRollbackStagingRenameFails(t *testing.T) {
	e := newEnv(t)
	e.mustInstall("default", "demo", "1.0.0")
	before := e.manifest().Skills["demo"]
	failRename(t, func(oldp, _ string) bool { return strings.Contains(filepath.Base(oldp), "staging") })
	_, err := e.install("default", "demo", "1.1.0", false)
	wantCode(t, err, errs.CodeDisk)
	if e.read("demo/SKILL.md") != "# demo v1" || e.read("demo/old.txt") != "only in v1" {
		t.Fatal("old version not restored")
	}
	if got := e.manifest().Skills["demo"]; *got != *before {
		t.Fatalf("manifest changed: %+v", got)
	}
	if e.status("demo") != StatusOK {
		t.Fatal("status not ok after rollback")
	}
	e.assertNoResidue()
}

func TestInstallRollbackBackupRenameFails(t *testing.T) {
	e := newEnv(t)
	e.mustInstall("default", "demo", "1.0.0")
	failRename(t, func(_, newp string) bool { return strings.HasPrefix(filepath.Base(newp), backupPrefix) })
	_, err := e.install("default", "demo", "1.1.0", false)
	wantCode(t, err, errs.CodeDisk)
	if e.read("demo/SKILL.md") != "# demo v1" || e.status("demo") != StatusOK {
		t.Fatal("old version damaged")
	}
	e.assertNoResidue()
}

func TestInstallFreshRenameFails(t *testing.T) {
	e := newEnv(t)
	failRename(t, func(string, string) bool { return true })
	_, err := e.install("default", "demo", "1.0.0", false)
	wantCode(t, err, errs.CodeDisk)
	if _, err := os.Stat(filepath.Join(e.inst.SkillsDir, "demo")); !os.IsNotExist(err) {
		t.Fatal("target must not exist")
	}
	if len(e.manifest().Skills) != 0 {
		t.Fatal("manifest must be empty")
	}
	e.assertNoResidue()
}

func failSave(t *testing.T) {
	t.Helper()
	orig := saveManifest
	saveManifest = func(string, *manifest.Manifest) error {
		return errs.New(errs.CodeDisk, "injected save failure")
	}
	t.Cleanup(func() { saveManifest = orig })
}

func TestInstallRollbackSaveFails(t *testing.T) {
	e := newEnv(t)
	e.mustInstall("default", "demo", "1.0.0")
	before := e.manifest().Skills["demo"]
	failSave(t)
	_, err := e.install("default", "demo", "1.1.0", false)
	wantCode(t, err, errs.CodeDisk)
	if e.read("demo/SKILL.md") != "# demo v1" || e.read("demo/old.txt") != "only in v1" {
		t.Fatal("old version not restored")
	}
	if _, err := os.Stat(filepath.Join(e.inst.SkillsDir, "demo", "docs")); !os.IsNotExist(err) {
		t.Fatal("new version files leaked")
	}
	if got := e.manifest().Skills["demo"]; *got != *before {
		t.Fatalf("manifest changed: %+v", got)
	}
	if e.status("demo") != StatusOK {
		t.Fatal("status not ok after rollback")
	}
	e.assertNoResidue()
}

func TestInstallFreshSaveFails(t *testing.T) {
	e := newEnv(t)
	failSave(t)
	_, err := e.install("default", "demo", "1.0.0", false)
	wantCode(t, err, errs.CodeDisk)
	if _, err := os.Stat(filepath.Join(e.inst.SkillsDir, "demo")); !os.IsNotExist(err) {
		t.Fatal("target must be removed on rollback")
	}
	e.assertNoResidue()
}

func TestInstallLocked(t *testing.T) {
	e := newEnv(t)
	if err := os.MkdirAll(e.inst.SkillsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fl := flock.New(filepath.Join(e.inst.SkillsDir, lockFileName))
	if ok, err := fl.TryLock(); !ok || err != nil {
		t.Fatalf("lock: %v %v", ok, err)
	}
	orig := LockTimeout
	LockTimeout = 300 * time.Millisecond
	defer func() { LockTimeout = orig }()

	pkg := e.fetch("default", "demo", "1.0.0")
	start := time.Now()
	_, err := e.inst.Install(pkg, InstallOptions{})
	wantCode(t, err, errs.CodeLocked)
	if time.Since(start) < 250*time.Millisecond {
		t.Fatal("should wait for LockTimeout before LOCKED")
	}
	_, err = e.inst.Uninstall("demo")
	wantCode(t, err, errs.CodeLocked)

	// 等待中释放 -> 成功
	LockTimeout = 5 * time.Second
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = fl.Unlock()
	}()
	if _, err := e.inst.Install(pkg, InstallOptions{}); err != nil {
		t.Fatalf("install after unlock: %v", err)
	}
	e.assertNoResidue()
}

func TestInstallConcurrentSerialized(t *testing.T) {
	e := newEnv(t)
	p1 := e.fetch("default", "demo", "1.0.0")
	p2 := e.fetch("default", "demo", "1.1.0")

	// 记录 rename 期间是否有重叠的临界区
	var mu sync.Mutex
	inside := 0
	overlap := false
	orig := renameFunc
	renameFunc = func(a, b string) error {
		mu.Lock()
		inside++
		if inside > 1 {
			overlap = true
		}
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		err := orig(a, b)
		mu.Lock()
		inside--
		mu.Unlock()
		return err
	}
	defer func() { renameFunc = orig }()

	var wg sync.WaitGroup
	errc := make(chan error, 2)
	for _, p := range []*registry.Package{p1, p2} {
		wg.Add(1)
		go func(p *registry.Package) {
			defer wg.Done()
			_, err := (&Installer{SkillsDir: e.inst.SkillsDir}).Install(p, InstallOptions{})
			errc <- err
		}(p)
	}
	wg.Wait()
	close(errc)
	for err := range errc {
		if err != nil {
			t.Fatalf("concurrent install: %v", err)
		}
	}
	if overlap {
		t.Fatal("installs were not serialized")
	}
	v := e.manifest().Skills["demo"].Version
	want := map[string]string{"1.0.0": "# demo v1", "1.1.0": "# demo v1.1"}[v]
	if want == "" || e.read("demo/SKILL.md") != want {
		t.Fatalf("inconsistent final state: manifest %s, content %q", v, e.read("demo/SKILL.md"))
	}
	if e.status("demo") != StatusOK {
		t.Fatal("status not ok")
	}
	e.assertNoResidue()
}

func TestUninstall(t *testing.T) {
	e := newEnv(t)
	e.mustInstall("default", "demo", "1.0.0")
	ent, err := e.inst.Uninstall("demo")
	if err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if ent.Name != "demo" || ent.Version != "1.0.0" {
		t.Fatalf("entry: %+v", ent)
	}
	if _, err := os.Stat(filepath.Join(e.inst.SkillsDir, "demo")); !os.IsNotExist(err) {
		t.Fatal("dir not removed")
	}
	if len(e.manifest().Skills) != 0 {
		t.Fatal("entry not removed")
	}
	e.assertNoResidue()

	_, err = e.inst.Uninstall("demo")
	wantCode(t, err, errs.CodeNotFound)
	_, err = e.inst.Uninstall("../x")
	wantCode(t, err, errs.CodeInvalidArgument)
}

func TestUninstallNotFoundCases(t *testing.T) {
	e := newEnv(t)
	// skillsDir 不存在：NOT_FOUND 且不创建目录
	_, err := e.inst.Uninstall("demo")
	wantCode(t, err, errs.CodeNotFound)
	if _, err := os.Stat(e.inst.SkillsDir); !os.IsNotExist(err) {
		t.Fatal("uninstall must not create skills dir")
	}
	// 未管理目录不删
	own := filepath.Join(e.inst.SkillsDir, "mine")
	if err := os.MkdirAll(own, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = e.inst.Uninstall("mine")
	wantCode(t, err, errs.CodeNotFound)
	if _, err := os.Stat(own); err != nil {
		t.Fatal("unmanaged dir removed")
	}
}

func TestUninstallMissingDir(t *testing.T) {
	e := newEnv(t)
	e.mustInstall("default", "demo", "1.0.0")
	if err := os.RemoveAll(filepath.Join(e.inst.SkillsDir, "demo")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.inst.Uninstall("demo"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if len(e.manifest().Skills) != 0 {
		t.Fatal("entry not removed")
	}
	e.assertNoResidue()
}

func TestUninstallRollbackSaveFails(t *testing.T) {
	e := newEnv(t)
	e.mustInstall("default", "demo", "1.0.0")
	failSave(t)
	_, err := e.inst.Uninstall("demo")
	wantCode(t, err, errs.CodeDisk)
	if e.read("demo/SKILL.md") != "# demo v1" || e.status("demo") != StatusOK {
		t.Fatal("dir not restored")
	}
	e.assertNoResidue()
}

func TestUninstallRenameFails(t *testing.T) {
	e := newEnv(t)
	e.mustInstall("default", "demo", "1.0.0")
	failRename(t, func(string, string) bool { return true })
	_, err := e.inst.Uninstall("demo")
	wantCode(t, err, errs.CodeDisk)
	if e.status("demo") != StatusOK {
		t.Fatal("must stay installed")
	}
	e.assertNoResidue()
}

func TestTamperedManifestDir(t *testing.T) {
	e := newEnv(t)
	e.mustInstall("default", "demo", "1.0.0")
	outside := filepath.Join(filepath.Dir(e.inst.SkillsDir), "victim")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	m := e.manifest()
	for _, bad := range []string{"../victim", "a/b", "..", "", ".polaris-cli-staging-x"} {
		m.Skills["demo"].Dir = bad
		if err := manifest.Save(e.inst.SkillsDir, m); err != nil {
			t.Fatal(err)
		}
		if _, err := e.inst.Check(e.manifest().Skills["demo"]); errs.CodeOf(err) != errs.CodeDisk {
			t.Fatalf("Check(dir=%q) want DISK_ERROR, got %v", bad, err)
		}
		_, err := e.inst.Uninstall("demo")
		wantCode(t, err, errs.CodeDisk)
		if _, err := os.Stat(outside); err != nil {
			t.Fatal("outside dir removed")
		}
	}
}

func TestCheckStates(t *testing.T) {
	e := newEnv(t)
	e.mustInstall("default", "demo", "1.0.0")
	dir := filepath.Join(e.inst.SkillsDir, "demo")
	if e.status("demo") != StatusOK {
		t.Fatal("want ok")
	}
	// .polaris-cli-* 条目不影响
	if err := os.WriteFile(filepath.Join(dir, ".polaris-cli-note"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if e.status("demo") != StatusOK {
		t.Fatal(".polaris-cli-* entries must be ignored")
	}
	_ = os.Remove(filepath.Join(dir, ".polaris-cli-note"))

	mutations := []struct {
		name   string
		do     func()
		undo   func()
		unixly bool
	}{
		{"edit", func() { _ = os.WriteFile(filepath.Join(dir, "old.txt"), []byte("changed"), 0o644) },
			func() { _ = os.WriteFile(filepath.Join(dir, "old.txt"), []byte("only in v1"), 0o644) }, false},
		{"add", func() { _ = os.WriteFile(filepath.Join(dir, "new.txt"), nil, 0o644) },
			func() { _ = os.Remove(filepath.Join(dir, "new.txt")) }, false},
		{"delete", func() { _ = os.Rename(filepath.Join(dir, "old.txt"), filepath.Join(e.cache, "old.txt")) },
			func() { _ = os.Rename(filepath.Join(e.cache, "old.txt"), filepath.Join(dir, "old.txt")) }, false},
		{"chmod", func() { _ = os.Chmod(filepath.Join(dir, "old.txt"), 0o755) },
			func() { _ = os.Chmod(filepath.Join(dir, "old.txt"), 0o644) }, true},
		{"symlink", func() { _ = os.Symlink("SKILL.md", filepath.Join(dir, "ln")) },
			func() { _ = os.Remove(filepath.Join(dir, "ln")) }, true},
	}
	for _, mu := range mutations {
		if mu.unixly && runtime.GOOS == "windows" {
			continue
		}
		mu.do()
		if st := e.status("demo"); st != StatusModified {
			t.Fatalf("%s: want modified, got %s", mu.name, st)
		}
		mu.undo()
		if st := e.status("demo"); st != StatusOK {
			t.Fatalf("%s undo: want ok, got %s", mu.name, st)
		}
	}
	// 目录被替换为文件
	if err := os.Rename(dir, dir+".bak"); err != nil {
		t.Fatal(err)
	}
	if e.status("demo") != StatusMissing {
		t.Fatal("want missing")
	}
	if err := os.WriteFile(dir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if e.status("demo") != StatusModified {
		t.Fatal("file in place of dir: want modified")
	}
}

func TestList(t *testing.T) {
	e := newEnv(t)
	got, err := e.inst.List()
	if err != nil || len(got) != 0 {
		t.Fatalf("empty list: %v %v", got, err)
	}
	if _, err := os.Stat(e.inst.SkillsDir); !os.IsNotExist(err) {
		t.Fatal("List must not create skills dir")
	}
	e.fake.Put(&registrytest.Skill{Namespace: "default", Name: "alpha", ActiveVersion: "1", Versions: map[string]map[string]string{"1": {"SKILL.md": "a"}}})
	e.mustInstall("default", "demo", "1.0.0")
	e.mustInstall("default", "alpha", "1")
	got, err = e.inst.List()
	if err != nil || len(got) != 2 || got[0].Name != "alpha" || got[1].Name != "demo" {
		t.Fatalf("list: %+v %v", got, err)
	}
}

func writeTree(t *testing.T, dir string, files map[string]string, order []string, mtime time.Time) {
	t.Helper()
	for _, rel := range order {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(files[rel]), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTreeDigestStable(t *testing.T) {
	files := map[string]string{"SKILL.md": "x", "a/b.txt": "b", "a/c/d.txt": "d", "z.txt": ""}
	d1, d2 := t.TempDir(), t.TempDir()
	writeTree(t, d1, files, []string{"SKILL.md", "a/b.txt", "a/c/d.txt", "z.txt"}, time.Unix(1000, 0))
	writeTree(t, d2, files, []string{"z.txt", "a/c/d.txt", "a/b.txt", "SKILL.md"}, time.Unix(2000000, 0))
	h1, err := TreeDigest(d1)
	if err != nil {
		t.Fatal(err)
	}
	h2, err := TreeDigest(d2)
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 || len(h1) != 64 {
		t.Fatalf("digest not stable: %s vs %s", h1, h2)
	}
	// 空目录与 .polaris-cli-* 不影响
	_ = os.MkdirAll(filepath.Join(d2, "emptydir"), 0o755)
	_ = os.MkdirAll(filepath.Join(d2, ".polaris-cli-staging-x"), 0o755)
	_ = os.WriteFile(filepath.Join(d2, ".polaris-cli-staging-x", "f"), []byte("f"), 0o644)
	_ = os.WriteFile(filepath.Join(d2, "a", ".polaris-cli-tmp"), []byte("f"), 0o644)
	if h, _ := TreeDigest(d2); h != h1 {
		t.Fatal("ignored entries changed digest")
	}
	// 内容变化
	_ = os.WriteFile(filepath.Join(d2, "z.txt"), []byte("z"), 0o644)
	if h, _ := TreeDigest(d2); h == h1 {
		t.Fatal("content change not detected")
	}
	_ = os.WriteFile(filepath.Join(d2, "z.txt"), nil, 0o644)
	// 路径变化（内容相同）
	_ = os.Rename(filepath.Join(d2, "a", "b.txt"), filepath.Join(d2, "a", "B.txt"))
	if h, _ := TreeDigest(d2); h == h1 {
		t.Fatal("rename not detected")
	}
	_ = os.Rename(filepath.Join(d2, "a", "B.txt"), filepath.Join(d2, "a", "b.txt"))
	if h, _ := TreeDigest(d2); h != h1 {
		t.Fatal("restore mismatch")
	}
	if runtime.GOOS != "windows" {
		// 可执行位相关；其它权限位无关
		_ = os.Chmod(filepath.Join(d2, "z.txt"), 0o600)
		if h, _ := TreeDigest(d2); h != h1 {
			t.Fatal("non-exec perm bits must not matter")
		}
		_ = os.Chmod(filepath.Join(d2, "z.txt"), 0o744)
		if h, _ := TreeDigest(d2); h == h1 {
			t.Fatal("exec bit not detected")
		}
		_ = os.Chmod(filepath.Join(d2, "z.txt"), 0o644)
		// 符号链接 -> 错误
		_ = os.Symlink("z.txt", filepath.Join(d2, "ln"))
		if _, err := TreeDigest(d2); !errors.Is(err, errUnsupportedEntry) {
			t.Fatalf("symlink: want errUnsupportedEntry, got %v", err)
		}
	}
	if _, err := TreeDigest(filepath.Join(d1, "nope")); err == nil {
		t.Fatal("missing dir should error")
	}
}

func TestCleanupStaleOnNextOperation(t *testing.T) {
	e := newEnv(t)
	e.mustInstall("default", "demo", "1.0.0")
	for _, n := range []string{stagingPrefix + "old", trashPrefix + "old"} {
		if err := os.MkdirAll(filepath.Join(e.inst.SkillsDir, n, "x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.mustInstall("default", "demo", "1.1.0")
	e.assertNoResidue()
}
