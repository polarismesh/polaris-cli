package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/polarismesh/polaris-cli/internal/config"
	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/registry"
	"github.com/polarismesh/polaris-cli/internal/registry/registrytest"
)

const coreTestToken = "polaris-TOKEN-abcdef123456-wxyz"

// coreTestEnv 是 login/search 测试的隔离环境：临时 Home、内存 Registry、缓冲区输出。
type coreTestEnv struct {
	t        *testing.T
	app      *App
	home     string
	stdout   *bytes.Buffer
	stderr   *bytes.Buffer
	fake     *registrytest.Fake
	client   registry.Client // NewRegistry 返回的客户端，默认 fake
	regCalls int
	lastCfg  config.Resolved
	newErr   error
}

func coreNewTestEnv(t *testing.T) *coreTestEnv {
	t.Helper()
	for _, k := range []string{config.EnvHome, config.EnvToken, config.EnvNamespace, config.EnvSkillsDir,
		config.EnvSkillAddr, config.EnvDiscoverAddr} {
		t.Setenv(k, "")
	}
	e := &coreTestEnv{t: t, home: filepath.Join(t.TempDir(), "home"), stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{},
		fake: registrytest.New()}
	e.client = e.fake
	e.app = &App{
		Stdin:  strings.NewReader(""),
		Stdout: e.stdout,
		Stderr: e.stderr,
		ReadPassword: func() (string, error) {
			t.Fatal("ReadPassword must not be called")
			return "", nil
		},
		HomeDir: func() (string, error) { return e.home, nil },
		NewRegistry: func(cfg *config.Resolved, opts registry.Options) (registry.Client, error) {
			e.regCalls++
			e.lastCfg = *cfg
			if e.newErr != nil {
				return nil, e.newErr
			}
			return e.client, nil
		},
		Now: time.Now,
	}
	return e
}

func (e *coreTestEnv) run(args ...string) int {
	e.t.Helper()
	e.stdout.Reset()
	e.stderr.Reset()
	e.app.Globals = GlobalFlags{}
	return Execute(e.app, args)
}

type coreEnvelope struct {
	OK      bool            `json:"ok"`
	Command string          `json:"command"`
	Data    json.RawMessage `json:"data"`
	Error   *struct {
		Code    errs.Code `json:"code"`
		Message string    `json:"message"`
		SDKCode string    `json:"sdkCode"`
		Hint    string    `json:"hint"`
	} `json:"error"`
}

// envelope 解析 stdout 中唯一的 JSON 对象。
func (e *coreTestEnv) envelope() coreEnvelope {
	e.t.Helper()
	var env coreEnvelope
	dec := json.NewDecoder(bytes.NewReader(e.stdout.Bytes()))
	if err := dec.Decode(&env); err != nil {
		e.t.Fatalf("stdout is not JSON: %v\n%s", err, e.stdout.String())
	}
	if dec.More() {
		e.t.Fatalf("stdout has more than one JSON value:\n%s", e.stdout.String())
	}
	return env
}

func (e *coreTestEnv) assertNoToken(tokens ...string) {
	e.t.Helper()
	for _, tok := range append(tokens, coreTestToken) {
		if strings.Contains(e.stdout.String(), tok) || strings.Contains(e.stderr.String(), tok) {
			e.t.Fatalf("token leaked in output:\nstdout=%s\nstderr=%s", e.stdout.String(), e.stderr.String())
		}
	}
}

func (e *coreTestEnv) configExists() bool {
	_, err := os.Stat(filepath.Join(e.home, "config.yaml"))
	return err == nil
}

func (e *coreTestEnv) loadConfig() *config.File {
	e.t.Helper()
	f, err := config.Load(e.home)
	if err != nil {
		e.t.Fatal(err)
	}
	return f
}

func TestLoginTokenStdinJSON(t *testing.T) {
	e := coreNewTestEnv(t)
	e.app.Stdin = strings.NewReader("  " + coreTestToken + "\n")
	code := e.run("login", "--server", "polaris.example.com", "--token-stdin", "--json", "--namespace", "team")
	if code != 0 {
		t.Fatalf("exit = %d\nstdout=%s\nstderr=%s", code, e.stdout, e.stderr)
	}
	env := e.envelope()
	if !env.OK || env.Command != "login" || env.Error != nil {
		t.Fatalf("envelope = %+v", env)
	}
	var data map[string]interface{}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatal(err)
	}
	want := map[string]interface{}{
		"skillAddress":    "polaris.example.com:8094",
		"discoverAddress": "polaris.example.com:8091",
		"namespace":       "team",
		"configPath":      filepath.Join(e.home, "config.yaml"),
		"verified":        true,
	}
	if len(data) != len(want) {
		t.Fatalf("data keys = %v", data)
	}
	for k, v := range want {
		if data[k] != v {
			t.Fatalf("data[%s] = %v, want %v", k, data[k], v)
		}
	}
	e.assertNoToken()

	// Ping 用的是新配置
	if e.regCalls != 1 || e.fake.Calls["Ping"] != 1 || !e.fake.Closed {
		t.Fatalf("regCalls=%d calls=%v closed=%v", e.regCalls, e.fake.Calls, e.fake.Closed)
	}
	if e.lastCfg.Token != coreTestToken || e.lastCfg.SkillAddress != "polaris.example.com:8094" ||
		e.lastCfg.DiscoverAddress != "polaris.example.com:8091" || e.lastCfg.Namespace != "team" || !e.lastCfg.LoggedIn {
		t.Fatalf("verify cfg = %+v", e.lastCfg)
	}

	f := e.loadConfig()
	if f.Token != coreTestToken || f.SkillAddress != "polaris.example.com:8094" || f.DiscoverAddress != "polaris.example.com:8091" ||
		f.Namespace != "team" || f.Version != config.FileVersion {
		t.Fatalf("saved = %+v", f)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(filepath.Join(e.home, "config.yaml"))
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("config perm = %v", st.Mode())
		}
	}
}

func TestLoginHumanOutputMasksToken(t *testing.T) {
	e := coreNewTestEnv(t)
	e.app.Stdin = strings.NewReader(coreTestToken)
	if code := e.run("login", "--server", "10.0.0.1:9000", "--token-stdin"); code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, e.stderr)
	}
	out := e.stdout.String()
	if !strings.Contains(out, "****wxyz") || !strings.Contains(out, "10.0.0.1:9000") || !strings.Contains(out, "10.0.0.1:8091") ||
		!strings.Contains(out, "namespace:        default") {
		t.Fatalf("stdout = %s", out)
	}
	e.assertNoToken()
}

func TestLoginAddressResolution(t *testing.T) {
	cases := []struct {
		name          string
		args          []string
		skill, disc   string
		wantExit      int
		preSkill, pre string
	}{
		{name: "host", args: []string{"--server", "h"}, skill: "h:8094", disc: "h:8091"},
		{name: "host:port", args: []string{"--server", "h:1234"}, skill: "h:1234", disc: "h:8091"},
		{name: "ipv6", args: []string{"--server", "[::1]"}, skill: "[::1]:8094", disc: "[::1]:8091"},
		{name: "ipv6 port", args: []string{"--server", "[::1]:7000"}, skill: "[::1]:7000", disc: "[::1]:8091"},
		{name: "overrides", args: []string{"--server", "h", "--skill-addr", "s:1", "--discover-addr", "d:2"}, skill: "s:1", disc: "d:2"},
		{name: "only addrs", args: []string{"--skill-addr", "s:1", "--discover-addr", "d:2"}, skill: "s:1", disc: "d:2"},
		{name: "reuse config", args: nil, preSkill: "old:8094", pre: "old:8091", skill: "old:8094", disc: "old:8091"},
		{name: "partial override", args: []string{"--discover-addr", "d:2"}, preSkill: "old:8094", pre: "old:8091", skill: "old:8094", disc: "d:2"},
		{name: "missing", args: nil, wantExit: 2},
		{name: "skill only", args: []string{"--skill-addr", "s:1"}, wantExit: 2},
		{name: "bad scheme", args: []string{"--server", "http://h"}, wantExit: 2},
		{name: "bad port", args: []string{"--server", "h:99999"}, wantExit: 2},
		{name: "bad skill addr", args: []string{"--skill-addr", "nopport", "--discover-addr", "d:2"}, wantExit: 2},
		{name: "bare ipv6", args: []string{"--server", "::1"}, wantExit: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := coreNewTestEnv(t)
			if tc.preSkill != "" {
				if err := config.Save(e.home, &config.File{SkillAddress: tc.preSkill, DiscoverAddress: tc.pre, Token: "old", Namespace: "ns1"}); err != nil {
					t.Fatal(err)
				}
			}
			e.app.Stdin = strings.NewReader(coreTestToken)
			args := append([]string{"login", "--token-stdin", "--json"}, tc.args...)
			code := e.run(args...)
			if code != tc.wantExit {
				t.Fatalf("exit = %d, want %d\n%s", code, tc.wantExit, e.stdout)
			}
			env := e.envelope()
			if tc.wantExit != 0 {
				if env.OK || env.Error == nil || env.Error.Code != errs.CodeInvalidArgument {
					t.Fatalf("envelope = %s", e.stdout)
				}
				if e.regCalls != 0 {
					t.Fatal("registry must not be created on invalid args")
				}
				if tc.preSkill == "" && e.configExists() {
					t.Fatal("config must not be written")
				}
				return
			}
			f := e.loadConfig()
			if f.SkillAddress != tc.skill || f.DiscoverAddress != tc.disc || f.Token != coreTestToken {
				t.Fatalf("saved = %+v", f)
			}
			if tc.preSkill != "" && f.Namespace != "ns1" {
				t.Fatalf("namespace not preserved: %+v", f)
			}
		})
	}
}

func TestLoginAddressFromEnv(t *testing.T) {
	e := coreNewTestEnv(t)
	t.Setenv(config.EnvSkillAddr, "env:1")
	t.Setenv(config.EnvDiscoverAddr, "env:2")
	e.app.Stdin = strings.NewReader(coreTestToken)
	if code := e.run("login", "--token-stdin", "--json"); code != 0 {
		t.Fatalf("exit = %d %s", code, e.stdout)
	}
	if f := e.loadConfig(); f.SkillAddress != "env:1" || f.DiscoverAddress != "env:2" {
		t.Fatalf("saved = %+v", f)
	}
}

func TestLoginNonInteractiveWithoutToken(t *testing.T) {
	for _, tc := range []struct {
		name string
		tty  bool
		args []string
	}{
		{"no tty", false, []string{"login", "--server", "h"}},
		{"json disables prompt", true, []string{"login", "--server", "h", "--json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := coreNewTestEnv(t)
			e.app.StdinIsTTY = tc.tty
			code := e.run(append(tc.args, "--json")...)
			if code != 2 {
				t.Fatalf("exit = %d", code)
			}
			env := e.envelope()
			if env.Error == nil || env.Error.Code != errs.CodeInvalidArgument || !strings.Contains(env.Error.Hint, "--token-stdin") {
				t.Fatalf("envelope = %s", e.stdout)
			}
			if e.regCalls != 0 || e.configExists() {
				t.Fatal("must not verify or save")
			}
		})
	}
}

func TestLoginTokenSources(t *testing.T) {
	t.Run("env", func(t *testing.T) {
		e := coreNewTestEnv(t)
		t.Setenv(config.EnvToken, coreTestToken)
		if code := e.run("login", "--server", "h", "--json"); code != 0 {
			t.Fatalf("exit = %d %s", code, e.stdout)
		}
		if e.loadConfig().Token != coreTestToken {
			t.Fatal("env token not saved")
		}
		e.assertNoToken()
	})
	t.Run("stdin wins over env", func(t *testing.T) {
		e := coreNewTestEnv(t)
		t.Setenv(config.EnvToken, "env-token-should-lose-0000")
		e.app.Stdin = strings.NewReader(coreTestToken)
		if code := e.run("login", "--server", "h", "--token-stdin", "--json"); code != 0 {
			t.Fatalf("exit = %d %s", code, e.stdout)
		}
		if e.loadConfig().Token != coreTestToken || e.lastCfg.Token != coreTestToken {
			t.Fatal("stdin token must win")
		}
	})
	t.Run("interactive", func(t *testing.T) {
		e := coreNewTestEnv(t)
		e.app.StdinIsTTY = true
		prompted := 0
		e.app.ReadPassword = func() (string, error) { prompted++; return coreTestToken + "\n", nil }
		if code := e.run("login", "--server", "h"); code != 0 {
			t.Fatalf("exit = %d %s", code, e.stderr)
		}
		if prompted != 1 || e.loadConfig().Token != coreTestToken {
			t.Fatalf("prompted=%d", prompted)
		}
		if !strings.Contains(e.stderr.String(), "token") {
			t.Fatalf("prompt missing on stderr: %q", e.stderr.String())
		}
		e.assertNoToken()
	})
	t.Run("interactive read error", func(t *testing.T) {
		e := coreNewTestEnv(t)
		e.app.StdinIsTTY = true
		e.app.ReadPassword = func() (string, error) { return "", errors.New("eof") }
		if code := e.run("login", "--server", "h"); code != 2 || e.configExists() {
			t.Fatalf("exit = %d", code)
		}
	})
	for name, in := range map[string]string{"empty stdin": "  \n", "token with space": "a b", "control char": "abc\x01def"} {
		t.Run(name, func(t *testing.T) {
			e := coreNewTestEnv(t)
			e.app.Stdin = strings.NewReader(in)
			if code := e.run("login", "--server", "h", "--token-stdin", "--json"); code != 2 {
				t.Fatalf("exit = %d %s", code, e.stdout)
			}
			if e.regCalls != 0 || e.configExists() {
				t.Fatal("must not verify or save")
			}
		})
	}
}

func TestLoginVerifyFailureDoesNotSave(t *testing.T) {
	for _, tc := range []struct {
		err  error
		exit int
	}{
		{errs.New(errs.CodeAuthFailed, "token rejected"), 3},
		{errs.New(errs.CodeNetwork, "unreachable"), 5},
	} {
		e := coreNewTestEnv(t)
		e.fake.ErrPing = tc.err
		e.app.Stdin = strings.NewReader(coreTestToken)
		code := e.run("login", "--server", "h", "--token-stdin", "--json")
		if code != tc.exit {
			t.Fatalf("exit = %d, want %d", code, tc.exit)
		}
		env := e.envelope()
		if env.OK || env.Error == nil || env.Error.Code != errs.CodeOf(tc.err) {
			t.Fatalf("envelope = %s", e.stdout)
		}
		if e.configExists() {
			t.Fatal("config must not be saved when verification fails")
		}
		if !e.fake.Closed {
			t.Fatal("client must be closed")
		}
		e.assertNoToken()
	}

	// 已有配置时，校验失败不得覆盖旧配置
	e := coreNewTestEnv(t)
	old := &config.File{SkillAddress: "old:1", DiscoverAddress: "old:2", Token: "old-token-1234567890", Namespace: "default"}
	if err := config.Save(e.home, old); err != nil {
		t.Fatal(err)
	}
	e.fake.ErrPing = errs.New(errs.CodeAuthFailed, "bad")
	e.app.Stdin = strings.NewReader(coreTestToken)
	if code := e.run("login", "--server", "new", "--token-stdin"); code != 3 {
		t.Fatalf("exit = %d", code)
	}
	if f := e.loadConfig(); f.Token != old.Token || f.SkillAddress != "old:1" {
		t.Fatalf("old config overwritten: %+v", f)
	}
	if !strings.Contains(e.stderr.String(), "AUTH_FAILED") || e.stdout.Len() != 0 {
		t.Fatalf("human error output: stdout=%q stderr=%q", e.stdout, e.stderr)
	}
	e.assertNoToken()

	// New 失败同样不保存
	e = coreNewTestEnv(t)
	e.newErr = errs.New(errs.CodeInvalidArgument, "bad sdk config")
	e.app.Stdin = strings.NewReader(coreTestToken)
	if code := e.run("login", "--server", "h", "--token-stdin", "--json"); code != 2 || e.configExists() {
		t.Fatalf("exit = %d", code)
	}
}

func TestLoginSkipVerify(t *testing.T) {
	e := coreNewTestEnv(t)
	e.app.Stdin = strings.NewReader(coreTestToken)
	if code := e.run("login", "--server", "h", "--token-stdin", "--skip-verify", "--json"); code != 0 {
		t.Fatalf("exit = %d %s", code, e.stdout)
	}
	var data coreLoginData
	if err := json.Unmarshal(e.envelope().Data, &data); err != nil {
		t.Fatal(err)
	}
	if data.Verified || e.regCalls != 0 {
		t.Fatalf("verified=%v regCalls=%d", data.Verified, e.regCalls)
	}
	if e.loadConfig().Token != coreTestToken {
		t.Fatal("not saved")
	}
}

func TestLoginRejectsBadNamespaceAndArgs(t *testing.T) {
	e := coreNewTestEnv(t)
	e.app.Stdin = strings.NewReader(coreTestToken)
	if code := e.run("login", "--server", "h", "--token-stdin", "--namespace", "a/b", "--json"); code != 2 || e.configExists() {
		t.Fatalf("exit = %d", code)
	}
	if code := e.run("login", "extra-arg", "--server", "h", "--json"); code != 2 {
		t.Fatalf("exit = %d", code)
	}
	if code := e.run("login", "--token", "x", "--json"); code != 2 {
		t.Fatalf("--token must not exist; exit = %d", code)
	}
}

func TestCoreMaskToken(t *testing.T) {
	if got := coreMaskToken("short"); got != "****" {
		t.Fatalf("short: %q", got)
	}
	if got := coreMaskToken(coreTestToken); got != "****wxyz" {
		t.Fatalf("long: %q", got)
	}
}
