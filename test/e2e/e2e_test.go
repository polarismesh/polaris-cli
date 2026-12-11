// Package e2e 用编译出的 polaris-cli 二进制 + 进程内 grpctest 服务端跑全链路测试。
//
// 运行：go test -race ./test/e2e/
package e2e

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/polarismesh/polaris-cli/internal/registry/grpctest"
)

const (
	goodToken = "e2e-good-token-7f3a9c"
	badToken  = "e2e-bad-token-000000"
	ns        = "default"
)

var binPath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "polaris-cli-e2e-bin-")
	if err != nil {
		panic(err)
	}
	binPath = filepath.Join(dir, "polaris-cli")
	if runtime.GOOS == "windows" {
		binPath += ".exe"
	}
	build := exec.Command("go", "build", "-o", binPath, "../../cmd/polaris-cli")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		panic("build polaris-cli: " + err.Error())
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

type env struct {
	t       *testing.T
	home    string
	cwd     string
	skills  string
	outputs []string // 收集所有 stdout/stderr，最后断言不含 token
}

type result struct {
	code   int
	stdout string
	stderr string
	env    struct {
		OK      bool            `json:"ok"`
		Command string          `json:"command"`
		Data    json.RawMessage `json:"data"`
		Error   *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			SDKCode string `json:"sdkCode"`
			Hint    string `json:"hint"`
		} `json:"error"`
	}
}

func newEnv(t *testing.T) *env {
	root := t.TempDir()
	e := &env{t: t, home: filepath.Join(root, "home"), cwd: filepath.Join(root, "cwd"), skills: filepath.Join(root, "skills")}
	if err := os.MkdirAll(e.cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	return e
}

// run 执行 polaris-cli；stdin 可为空。总是带 --json 并解析信封。
func (e *env) run(stdin string, args ...string) *result {
	e.t.Helper()
	cmd := exec.Command(binPath, append([]string{"--json"}, args...)...)
	cmd.Dir = e.cwd
	cmd.Env = []string{"POLARIS_CLI_HOME=" + e.home, "HOME=" + e.home, "PATH=" + os.Getenv("PATH")}
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	r := &result{stdout: out.String(), stderr: errb.String()}
	if ee, ok := err.(*exec.ExitError); ok {
		r.code = ee.ExitCode()
	} else if err != nil {
		e.t.Fatalf("run %v: %v", args, err)
	}
	e.outputs = append(e.outputs, r.stdout, r.stderr)
	if strings.Count(strings.TrimSpace(r.stdout), "\n") != 0 {
		e.t.Fatalf("%v: stdout must be a single JSON line, got:\n%s", args, r.stdout)
	}
	if err := json.Unmarshal(out.Bytes(), &r.env); err != nil {
		e.t.Fatalf("%v: stdout is not JSON: %q (stderr=%s)", args, r.stdout, r.stderr)
	}
	return r
}

func (e *env) mustOK(stdin string, args ...string) *result {
	e.t.Helper()
	r := e.run(stdin, args...)
	if r.code != 0 || !r.env.OK {
		e.t.Fatalf("%v: exit=%d stdout=%s stderr=%s", args, r.code, r.stdout, r.stderr)
	}
	return r
}

func (e *env) mustFail(wantExit int, wantCode string, stdin string, args ...string) *result {
	e.t.Helper()
	r := e.run(stdin, args...)
	if r.code != wantExit || r.env.OK || r.env.Error == nil || r.env.Error.Code != wantCode {
		e.t.Fatalf("%v: want exit=%d code=%s, got exit=%d stdout=%s stderr=%s", args, wantExit, wantCode, r.code, r.stdout, r.stderr)
	}
	return r
}

func decode(t *testing.T, raw json.RawMessage, v interface{}) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("decode data %s: %v", raw, err)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func startServer(t *testing.T) *grpctest.Server {
	srv := grpctest.Start(t)
	srv.SetToken(goodToken)
	srv.PutSkill(grpctest.Skill{
		Namespace: ns, Name: "weather", Description: "query weather forecast", Tags: []string{"tools"},
		ActiveVersion: "1.0.0",
		Versions: []grpctest.Version{{
			Version: "1.0.0", TopDir: "weather",
			Files: map[string]string{"SKILL.md": "# weather v1", "scripts/run.sh": "echo v1"},
			Modes: map[string]fs.FileMode{"scripts/run.sh": 0o755},
		}},
	})
	srv.PutSkill(grpctest.Skill{
		Namespace: ns, Name: "currency", Description: "convert currency", ActiveVersion: "2.0.0",
		Versions: []grpctest.Version{{Version: "2.0.0", Files: map[string]string{"SKILL.md": "# currency"}}},
	})
	return srv
}

func TestFullLifecycle(t *testing.T) {
	srv := startServer(t)
	e := newEnv(t)
	cfgPath := filepath.Join(e.home, "config.yaml")
	loginArgs := []string{"login", "--skill-addr", srv.Addr(), "--discover-addr", "127.0.0.1:1", "--token-stdin"}

	// 1. 未登录时 search 报 NOT_LOGGED_IN
	e.mustFail(3, "NOT_LOGGED_IN", "", "search")

	// 2. 错误 token：AUTH_FAILED，且不写配置
	r := e.mustFail(3, "AUTH_FAILED", badToken+"\n", loginArgs...)
	if r.env.Error.SDKCode != "2007" {
		t.Fatalf("sdkCode = %q, want 2007", r.env.Error.SDKCode)
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("config must not be written after failed login, stat err=%v", err)
	}

	// 3. 正确 token
	r = e.mustOK(goodToken+"\n", loginArgs...)
	var login struct {
		SkillAddress string `json:"skillAddress"`
		Namespace    string `json:"namespace"`
		Verified     bool   `json:"verified"`
	}
	decode(t, r.env.Data, &login)
	if !login.Verified || login.SkillAddress != srv.Addr() || login.Namespace != ns {
		t.Fatalf("unexpected login data: %s", r.env.Data)
	}
	if info, err := os.Stat(cfgPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("config perm: %v %v", info, err)
	}

	// 4. search
	r = e.mustOK("", "search", "weather")
	var sr struct {
		Total uint32 `json:"total"`
		Items []struct {
			Name          string `json:"name"`
			ActiveVersion string `json:"activeVersion"`
		} `json:"items"`
	}
	decode(t, r.env.Data, &sr)
	if sr.Total != 1 || len(sr.Items) != 1 || sr.Items[0].Name != "weather" || sr.Items[0].ActiveVersion != "1.0.0" {
		t.Fatalf("unexpected search: %s", r.env.Data)
	}
	r = e.mustOK("", "search", "--limit", "1")
	decode(t, r.env.Data, &sr)
	if sr.Total != 2 || len(sr.Items) != 1 {
		t.Fatalf("pagination: %s", r.env.Data)
	}

	// 5. install 缺 --version、不存在的 skill
	e.mustFail(2, "INVALID_ARGUMENT", "", "install", "weather", "--dir", e.skills)
	e.mustFail(4, "NOT_FOUND", "", "install", "nope", "--version", "latest", "--dir", e.skills)
	e.mustFail(4, "NOT_FOUND", "", "install", "weather", "--version", "9.9.9", "--dir", e.skills)

	// 6. install latest
	r = e.mustOK("", "install", "weather", "--version", "latest", "--dir", e.skills)
	var inst struct {
		Version          string `json:"version"`
		RequestedVersion string `json:"requestedVersion"`
		Status           string `json:"status"`
		Path             string `json:"path"`
	}
	decode(t, r.env.Data, &inst)
	if inst.Version != "1.0.0" || inst.RequestedVersion != "latest" || inst.Status != "installed" {
		t.Fatalf("unexpected install: %s", r.env.Data)
	}
	skillDir := filepath.Join(e.skills, "weather")
	if got := readFile(t, filepath.Join(skillDir, "SKILL.md")); got != "# weather v1" {
		t.Fatalf("SKILL.md = %q", got)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(filepath.Join(skillDir, "scripts", "run.sh")); err != nil || info.Mode().Perm()&0o111 == 0 {
			t.Fatalf("run.sh should be executable: %v %v", info, err)
		}
	}
	if _, err := os.Stat(filepath.Join(skillDir, ".polaris-skill.json")); !os.IsNotExist(err) {
		t.Fatalf("SDK private manifest leaked into skills dir")
	}

	// 7. 重复 install 同版本 → unchanged，不再下载
	downloads := srv.Calls(grpctest.MethodDownloadSkill)
	r = e.mustOK("", "install", "weather", "--version", "1.0.0", "--dir", e.skills)
	decode(t, r.env.Data, &inst)
	if inst.Status != "unchanged" || srv.Calls(grpctest.MethodDownloadSkill) != downloads {
		t.Fatalf("expected unchanged without download: %s", r.env.Data)
	}

	// 8. 非本 CLI 管理的同名目录 → CONFLICT
	if err := os.MkdirAll(filepath.Join(e.skills, "currency"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.mustFail(7, "CONFLICT", "", "install", "currency", "--version", "latest", "--dir", e.skills)
	_ = os.RemoveAll(filepath.Join(e.skills, "currency"))

	// 9. list --installed（离线：先停掉服务端也应成功）
	type listData struct {
		Items []struct {
			Name    string `json:"name"`
			Version string `json:"version"`
			Status  string `json:"status"`
		} `json:"items"`
	}
	r = e.mustOK("", "list", "--installed", "--dir", e.skills)
	var ld listData
	decode(t, r.env.Data, &ld)
	if len(ld.Items) != 1 || ld.Items[0].Version != "1.0.0" || ld.Items[0].Status != "ok" {
		t.Fatalf("unexpected list: %s", r.env.Data)
	}

	// 10. 服务端发布 1.1.0 → update --dry-run → update
	if err := srv.AddVersion(ns, "weather", grpctest.Version{
		Version: "1.1.0", TopDir: "weather", Files: map[string]string{"SKILL.md": "# weather v1.1"},
	}, true); err != nil {
		t.Fatal(err)
	}
	type updData struct {
		Items []struct {
			Name        string `json:"name"`
			FromVersion string `json:"fromVersion"`
			ToVersion   string `json:"toVersion"`
			Status      string `json:"status"`
		} `json:"items"`
	}
	r = e.mustOK("", "update", "weather", "--dry-run", "--dir", e.skills)
	var ud updData
	decode(t, r.env.Data, &ud)
	if len(ud.Items) != 1 || ud.Items[0].Status != "would-update" || ud.Items[0].ToVersion != "1.1.0" {
		t.Fatalf("unexpected dry-run: %s", r.env.Data)
	}
	if got := readFile(t, filepath.Join(skillDir, "SKILL.md")); got != "# weather v1" {
		t.Fatalf("dry-run must not change files, SKILL.md = %q", got)
	}
	r = e.mustOK("", "update", "--all", "--dir", e.skills)
	decode(t, r.env.Data, &ud)
	if len(ud.Items) != 1 || ud.Items[0].Status != "updated" || ud.Items[0].FromVersion != "1.0.0" || ud.Items[0].ToVersion != "1.1.0" {
		t.Fatalf("unexpected update: %s", r.env.Data)
	}
	if got := readFile(t, filepath.Join(skillDir, "SKILL.md")); got != "# weather v1.1" {
		t.Fatalf("after update SKILL.md = %q", got)
	}
	if _, err := os.Stat(filepath.Join(skillDir, "scripts")); !os.IsNotExist(err) {
		t.Fatalf("files removed in new version must disappear after update")
	}

	// 11. 本地修改 → list 显示 modified；服务端再发版后 update 跳过
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("hacked"), 0o644); err != nil {
		t.Fatal(err)
	}
	r = e.mustOK("", "list", "--installed", "--dir", e.skills)
	decode(t, r.env.Data, &ld)
	if ld.Items[0].Status != "modified" {
		t.Fatalf("expected modified: %s", r.env.Data)
	}
	if err := srv.AddVersion(ns, "weather", grpctest.Version{
		Version: "1.2.0", TopDir: "weather", Files: map[string]string{"SKILL.md": "# weather v1.2"},
	}, true); err != nil {
		t.Fatal(err)
	}
	r = e.mustOK("", "update", "weather", "--dir", e.skills)
	decode(t, r.env.Data, &ud)
	if ud.Items[0].Status != "skipped" {
		t.Fatalf("expected skipped for locally modified: %s", r.env.Data)
	}
	r = e.mustOK("", "update", "weather", "--force", "--dir", e.skills)
	decode(t, r.env.Data, &ud)
	if ud.Items[0].Status != "updated" || readFile(t, filepath.Join(skillDir, "SKILL.md")) != "# weather v1.2" {
		t.Fatalf("expected forced update: %s", r.env.Data)
	}

	// 12. 指定旧版本回退
	r = e.mustOK("", "update", "weather", "--version", "1.0.0", "--dir", e.skills)
	decode(t, r.env.Data, &ud)
	if ud.Items[0].ToVersion != "1.0.0" || readFile(t, filepath.Join(skillDir, "SKILL.md")) != "# weather v1" {
		t.Fatalf("expected rollback to 1.0.0: %s", r.env.Data)
	}

	// 13. uninstall：非交互缺 --yes 报错；--yes 成功；再卸载 NOT_FOUND
	e.mustFail(2, "INVALID_ARGUMENT", "", "uninstall", "weather", "--dir", e.skills)
	e.mustOK("", "uninstall", "weather", "--yes", "--dir", e.skills)
	if _, err := os.Stat(skillDir); !os.IsNotExist(err) {
		t.Fatalf("skill dir should be removed")
	}
	r = e.mustOK("", "list", "--installed", "--dir", e.skills)
	decode(t, r.env.Data, &ld)
	if len(ld.Items) != 0 {
		t.Fatalf("list should be empty: %s", r.env.Data)
	}
	e.mustFail(4, "NOT_FOUND", "", "uninstall", "weather", "--yes", "--dir", e.skills)

	// 14. 服务端不可达 → NETWORK_ERROR；list 仍可离线工作
	e.mustOK("", "install", "currency", "--version", "2.0.0", "--dir", e.skills)
	srv.Close()
	e.mustFail(5, "NETWORK_ERROR", "", "search")
	r = e.mustOK("", "list", "--installed", "--dir", e.skills)
	decode(t, r.env.Data, &ld)
	if len(ld.Items) != 1 || ld.Items[0].Name != "currency" {
		t.Fatalf("offline list: %s", r.env.Data)
	}

	// 15. 副作用检查
	assertNoSideEffects(t, e)
}

func TestTokenRevokedAfterLogin(t *testing.T) {
	srv := startServer(t)
	e := newEnv(t)
	e.mustOK(goodToken, "login", "--skill-addr", srv.Addr(), "--discover-addr", "127.0.0.1:1", "--token-stdin")
	srv.SetToken("rotated-token")
	e.mustFail(3, "AUTH_FAILED", "", "install", "weather", "--version", "latest", "--dir", e.skills)
	srv.SetAuthFailureCode(401004) // TokenNotExisted，以响应体 code 返回
	e.mustFail(3, "AUTH_FAILED", "", "search")
	if _, err := os.Stat(filepath.Join(e.skills, "weather")); !os.IsNotExist(err) {
		t.Fatalf("nothing should be installed")
	}
	assertNoSideEffects(t, e)
}

func assertNoSideEffects(t *testing.T, e *env) {
	t.Helper()
	// cwd 无任何文件（SDK 不得写 ./polaris）
	entries, err := os.ReadDir(e.cwd)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		var names []string
		for _, en := range entries {
			names = append(names, en.Name())
		}
		t.Fatalf("cwd must stay empty, found %v", names)
	}
	// 输出不含 token
	for _, o := range e.outputs {
		if strings.Contains(o, goodToken) || strings.Contains(o, badToken) {
			t.Fatalf("token leaked in output: %s", o)
		}
	}
	// 除 config.yaml 外，home 下任何文件不含 token；SDK 未启动 admin http server
	_ = filepath.WalkDir(e.home, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Base(p) == "config.yaml" {
			return nil
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		if bytes.Contains(b, []byte(goodToken)) || bytes.Contains(b, []byte(badToken)) {
			t.Errorf("token leaked in %s", p)
		}
		if bytes.Contains(b, []byte("starting http server")) {
			t.Errorf("SDK admin http server started (see %s)", p)
		}
		return nil
	})
	// skills 目录无残留临时目录
	if entries, err := os.ReadDir(e.skills); err == nil {
		for _, en := range entries {
			n := en.Name()
			if strings.HasPrefix(n, ".polaris-cli-staging-") || strings.HasPrefix(n, ".polaris-cli-backup-") || strings.HasPrefix(n, ".polaris-cli-trash-") {
				t.Errorf("leftover temp entry %s", n)
			}
		}
	}
}
