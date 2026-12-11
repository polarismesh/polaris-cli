package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/polarismesh/polaris-cli/internal/config"
	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/installer"
	"github.com/polarismesh/polaris-cli/internal/registry"
	"github.com/polarismesh/polaris-cli/internal/registry/registrytest"
)

const localTestToken = "s3cr3t-token-value"

// localTestEnv 是命令测试的共享环境：临时 Home、临时 skills 目录、内存 Registry。
type localTestEnv struct {
	t         *testing.T
	home      string
	skills    string
	fake      *registrytest.Fake
	newRegCnt int
}

func localNewEnv(t *testing.T, loggedIn bool) *localTestEnv {
	t.Helper()
	for _, k := range []string{config.EnvHome, config.EnvToken, config.EnvNamespace, config.EnvSkillsDir,
		config.EnvSkillAddr, config.EnvDiscoverAddr} {
		t.Setenv(k, "")
	}
	root := t.TempDir()
	env := &localTestEnv{
		t:      t,
		home:   filepath.Join(root, "home"),
		skills: filepath.Join(root, "skills"),
		fake: registrytest.New(
			&registrytest.Skill{Namespace: "default", Name: "demo", ActiveVersion: "1.1.0", Versions: map[string]map[string]string{
				"1.0.0": {"SKILL.md": "# demo 1.0.0", "old.txt": "v1"},
				"1.1.0": {"SKILL.md": "# demo 1.1.0", "new.txt": "v1.1"},
			}},
			&registrytest.Skill{Namespace: "default", Name: "tool", ActiveVersion: "2.0.0", Versions: map[string]map[string]string{
				"1.0.0": {"SKILL.md": "# tool 1"},
				"2.0.0": {"SKILL.md": "# tool 2"},
			}},
			&registrytest.Skill{Namespace: "other", Name: "demo", ActiveVersion: "9.0.0", Versions: map[string]map[string]string{
				"9.0.0": {"SKILL.md": "# other demo"},
			}},
		),
	}
	if err := os.MkdirAll(env.home, 0o700); err != nil {
		t.Fatal(err)
	}
	if loggedIn {
		if err := config.Save(env.home, &config.File{SkillAddress: "127.0.0.1:8094",
			DiscoverAddress: "127.0.0.1:8091", Token: localTestToken, Namespace: "default"}); err != nil {
			t.Fatal(err)
		}
	}
	return env
}

type localRunResult struct {
	code   int
	stdout string
	stderr string
}

// run 执行命令；自动追加 --dir 指向临时 skills 目录。
func (e *localTestEnv) run(stdin string, tty bool, args ...string) localRunResult {
	e.t.Helper()
	var out, errb bytes.Buffer
	app := &App{
		Stdin:      strings.NewReader(stdin),
		Stdout:     &out,
		Stderr:     &errb,
		StdinIsTTY: tty,
		HomeDir:    func() (string, error) { return e.home, nil },
		NewRegistry: func(cfg *config.Resolved, opts registry.Options) (registry.Client, error) {
			e.newRegCnt++
			return e.fake, nil
		},
		Now: func() time.Time { return time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC) },
	}
	args = append(args, "--dir", e.skills)
	code := Execute(app, args)
	r := localRunResult{code: code, stdout: out.String(), stderr: errb.String()}
	if strings.Contains(r.stdout, localTestToken) || strings.Contains(r.stderr, localTestToken) {
		e.t.Fatalf("token leaked in output: %+v", r)
	}
	return r
}

type localEnvelope struct {
	OK      bool            `json:"ok"`
	Command string          `json:"command"`
	Data    json.RawMessage `json:"data"`
	Error   *struct {
		Code    errs.Code `json:"code"`
		Message string    `json:"message"`
		Hint    string    `json:"hint"`
	} `json:"error"`
}

// runJSON 以 --json 执行并解析唯一的 JSON 对象；data 解码到 v（可为 nil）。
func (e *localTestEnv) runJSON(v interface{}, args ...string) (int, *localEnvelope) {
	e.t.Helper()
	r := e.run("", false, append(args, "--json")...)
	var env localEnvelope
	dec := json.NewDecoder(strings.NewReader(r.stdout))
	if err := dec.Decode(&env); err != nil {
		e.t.Fatalf("stdout is not JSON: %v\n%s\nstderr: %s", err, r.stdout, r.stderr)
	}
	if dec.More() {
		e.t.Fatalf("stdout has more than one JSON object: %s", r.stdout)
	}
	if v != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, v); err != nil {
			e.t.Fatalf("decode data: %v\n%s", err, env.Data)
		}
	}
	return r.code, &env
}

func (e *localTestEnv) wantErr(env *localEnvelope, code errs.Code) {
	e.t.Helper()
	if env.OK || env.Error == nil || env.Error.Code != code {
		e.t.Fatalf("want error %s, got %+v", code, env)
	}
}

// seed 不经过命令直接安装（不需要登录）。
func (e *localTestEnv) seed(ns, name, ver string) {
	e.t.Helper()
	pkg, err := e.fake.Fetch(ns, name, ver, filepath.Join(e.home, "cache"))
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := (&installer.Installer{SkillsDir: e.skills}).Install(pkg, installer.InstallOptions{}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *localTestEnv) read(rel string) string {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.skills, filepath.FromSlash(rel)))
	if err != nil {
		e.t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

func TestInstallNotLoggedIn(t *testing.T) {
	e := localNewEnv(t, false)
	code, env := e.runJSON(nil, "install", "demo", "--version", "latest")
	e.wantErr(env, errs.CodeNotLoggedIn)
	if code != 3 || !strings.Contains(env.Error.Hint, "polaris-cli login") {
		t.Fatalf("code=%d hint=%q", code, env.Error.Hint)
	}
	if e.newRegCnt != 0 {
		t.Fatal("registry must not be created when not logged in")
	}
}

func TestInstallArgValidation(t *testing.T) {
	e := localNewEnv(t, true)
	cases := [][]string{
		{"install", "demo"},                          // 缺 --version
		{"install", "demo", "--version", ""},         // 空 version
		{"install", "a/b", "--version", "latest"},    // 非法 name
		{"install", "..", "--version", "latest"},     // 非法 name
		{"install", "demo", "--version", "1.0:0"},    // 非法 version
		{"install", "--version", "latest"},           // 缺 name
		{"install", "a", "b", "--version", "latest"}, // 多余参数
	}
	for _, args := range cases {
		code, env := e.runJSON(nil, args...)
		e.wantErr(env, errs.CodeInvalidArgument)
		if code != 2 {
			t.Fatalf("%v: code=%d", args, code)
		}
	}
	_, env := e.runJSON(nil, "install", "demo")
	if !strings.Contains(env.Error.Hint, "latest") {
		t.Fatalf("hint should mention latest: %q", env.Error.Hint)
	}
	if e.newRegCnt != 0 {
		t.Fatal("registry must not be created for invalid args")
	}
}

func TestInstallFlow(t *testing.T) {
	e := localNewEnv(t, true)
	var d localInstallData

	code, env := e.runJSON(&d, "install", "demo", "--version", "latest")
	if code != 0 || !env.OK || env.Command != "install" {
		t.Fatalf("install latest: code=%d env=%+v", code, env)
	}
	want := localInstallData{Namespace: "default", Name: "demo", Version: "1.1.0", RequestedVersion: "latest",
		Path: filepath.Join(e.skills, "demo"), Status: "installed", PackageDigest: d.PackageDigest}
	if d != want || d.PackageDigest == "" {
		t.Fatalf("data = %+v", d)
	}
	if e.read("demo/SKILL.md") != "# demo 1.1.0" || !e.fake.Closed {
		t.Fatal("not installed or client not closed")
	}

	// 同版本再次安装 -> unchanged，不下载
	fetches := e.fake.Calls["Fetch"]
	d = localInstallData{}
	code, _ = e.runJSON(&d, "install", "demo", "--version", "1.1.0")
	if code != 0 || d.Status != "unchanged" || d.PreviousVersion != "1.1.0" || d.Version != "1.1.0" {
		t.Fatalf("unchanged: code=%d %+v", code, d)
	}
	if e.fake.Calls["Fetch"] != fetches {
		t.Fatal("unchanged must not fetch")
	}

	// --force 同版本 -> 重新下载
	d = localInstallData{}
	code, _ = e.runJSON(&d, "install", "demo", "--version", "latest", "--force")
	if code != 0 || d.Status != "updated" || e.fake.Calls["Fetch"] != fetches+1 {
		t.Fatalf("force: code=%d %+v", code, d)
	}

	// 指定旧版本 -> updated（降级）
	d = localInstallData{}
	code, _ = e.runJSON(&d, "install", "demo", "--version", "1.0.0")
	if code != 0 || d.Status != "updated" || d.Version != "1.0.0" || d.PreviousVersion != "1.1.0" {
		t.Fatalf("downgrade: code=%d %+v", code, d)
	}
	if e.read("demo/SKILL.md") != "# demo 1.0.0" {
		t.Fatal("content not replaced")
	}

	// 本地修改后同版本安装 -> 不是 unchanged，重新安装
	if err := os.WriteFile(filepath.Join(e.skills, "demo", "old.txt"), []byte("hacked"), 0o644); err != nil {
		t.Fatal(err)
	}
	d = localInstallData{}
	code, _ = e.runJSON(&d, "install", "demo", "--version", "1.0.0")
	if code != 0 || d.Status != "updated" || e.read("demo/old.txt") != "v1" {
		t.Fatalf("modified reinstall: code=%d %+v", code, d)
	}
}

func TestInstallErrors(t *testing.T) {
	e := localNewEnv(t, true)
	code, env := e.runJSON(nil, "install", "demo", "--version", "3.0.0")
	e.wantErr(env, errs.CodeNotFound)
	if code != 4 {
		t.Fatalf("code=%d", code)
	}
	code, env = e.runJSON(nil, "install", "nope", "--version", "latest")
	e.wantErr(env, errs.CodeNotFound)

	// 未管理目录冲突
	if err := os.MkdirAll(filepath.Join(e.skills, "tool"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, env = e.runJSON(nil, "install", "tool", "--version", "latest")
	e.wantErr(env, errs.CodeConflict)
	if code != 7 || !strings.Contains(env.Error.Hint, "--force") {
		t.Fatalf("conflict: code=%d %+v", code, env.Error)
	}
	code, _ = e.runJSON(nil, "install", "tool", "--version", "latest", "--force")
	if code != 0 {
		t.Fatalf("force: code=%d", code)
	}

	// 跨 namespace 同名冲突
	code, _ = e.runJSON(nil, "install", "demo", "--version", "latest")
	if code != 0 {
		t.Fatal(code)
	}
	code, env = e.runJSON(nil, "install", "demo", "--version", "latest", "--namespace", "other")
	e.wantErr(env, errs.CodeConflict)

	// Registry 错误透传
	e.fake.ErrResolve = errs.New(errs.CodeNetwork, "connect failed")
	code, env = e.runJSON(nil, "install", "demo", "--version", "latest")
	e.wantErr(env, errs.CodeNetwork)
	if code != 5 {
		t.Fatalf("code=%d", code)
	}
}

func TestInstallHumanOutput(t *testing.T) {
	e := localNewEnv(t, true)
	r := e.run("", false, "install", "demo", "--version", "latest")
	if r.code != 0 || !strings.Contains(r.stdout, "Installed default/demo@1.1.0") {
		t.Fatalf("%+v", r)
	}
	r = e.run("", false, "install", "demo", "--version", "latest")
	if r.code != 0 || !strings.Contains(r.stdout, "unchanged") {
		t.Fatalf("%+v", r)
	}
	r = e.run("", false, "install", "demo")
	if r.code != 2 || !strings.Contains(r.stderr, "INVALID_ARGUMENT") || r.stdout != "" {
		t.Fatalf("%+v", r)
	}
}
