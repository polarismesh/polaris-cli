package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/polarismesh/polaris-cli/internal/config"
	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/registry"
	"github.com/polarismesh/polaris-cli/internal/registry/registrytest"
)

// coreRecordingClient 记录最近一次 SearchRequest。
type coreRecordingClient struct {
	*registrytest.Fake
	last registry.SearchRequest
}

func (c *coreRecordingClient) Search(req registry.SearchRequest) (*registry.SearchResult, error) {
	c.last = req
	return c.Fake.Search(req)
}

func coreSearchEnv(t *testing.T) (*coreTestEnv, *coreRecordingClient) {
	t.Helper()
	e := coreNewTestEnv(t)
	for _, name := range []string{"alpha", "bravo", "charlie"} {
		e.fake.Put(&registrytest.Skill{Namespace: "default", Name: name, Description: "skill " + name,
			Tags: []string{"tag-" + name}, ActiveVersion: "1.0.0",
			Versions: map[string]map[string]string{"1.0.0": {"SKILL.md": "# " + name}}})
	}
	e.fake.Put(&registrytest.Skill{Namespace: "other", Name: "delta", ActiveVersion: "1.0.0",
		Versions: map[string]map[string]string{"1.0.0": {"SKILL.md": "#"}}})
	rc := &coreRecordingClient{Fake: e.fake}
	e.client = rc
	if err := config.Save(e.home, &config.File{SkillAddress: "h:8094", DiscoverAddress: "h:8091", Token: coreTestToken}); err != nil {
		t.Fatal(err)
	}
	return e, rc
}

func TestSearchNotLoggedIn(t *testing.T) {
	e := coreNewTestEnv(t)
	if code := e.run("search", "x", "--json"); code != 3 {
		t.Fatalf("exit = %d", code)
	}
	env := e.envelope()
	if env.OK || env.Command != "search" || env.Error == nil || env.Error.Code != errs.CodeNotLoggedIn ||
		!strings.Contains(env.Error.Hint, "polaris-cli login") {
		t.Fatalf("envelope = %s", e.stdout)
	}
	if e.regCalls != 0 {
		t.Fatal("registry must not be created")
	}
}

func TestSearchJSON(t *testing.T) {
	e, rc := coreSearchEnv(t)
	if code := e.run("search", "--json"); code != 0 {
		t.Fatalf("exit = %d %s %s", code, e.stdout, e.stderr)
	}
	env := e.envelope()
	if !env.OK || env.Command != "search" {
		t.Fatalf("envelope = %s", e.stdout)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(env.Data, &raw); err != nil || len(raw) != 2 || raw["total"] == nil || raw["items"] == nil {
		t.Fatalf("data = %s (%v)", env.Data, err)
	}
	var res registry.SearchResult
	if err := json.Unmarshal(env.Data, &res); err != nil {
		t.Fatal(err)
	}
	if res.Total != 3 || len(res.Items) != 3 || res.Items[0].Name != "alpha" || res.Items[0].ActiveVersion != "1.0.0" {
		t.Fatalf("result = %+v", res)
	}
	var items []map[string]interface{}
	_ = json.Unmarshal(raw["items"], &items)
	for _, k := range []string{"namespace", "name", "description", "activeVersion", "downloadCount"} {
		if _, ok := items[0][k]; !ok {
			t.Fatalf("item missing %q: %v", k, items[0])
		}
	}
	if rc.last.Namespace != "default" || rc.last.Limit != 20 || rc.last.Offset != 0 || rc.last.OrderBy != "" || rc.last.OrderType != "" {
		t.Fatalf("request = %+v", rc.last)
	}
	if !e.fake.Closed || e.lastCfg.Token != coreTestToken {
		t.Fatal("client not closed or wrong cfg")
	}
	e.assertNoToken()
}

func TestSearchRequestMapping(t *testing.T) {
	e, rc := coreSearchEnv(t)
	code := e.run("search", "char", "--tag", "tag-charlie", "--limit", "1", "--offset", "0", "--sort", "downloads", "--order", "asc", "--json")
	if code != 0 {
		t.Fatalf("exit = %d %s", code, e.stdout)
	}
	want := registry.SearchRequest{Namespace: "default", Keyword: "char", Tag: "tag-charlie", OrderBy: "download_count", OrderType: "asc", Limit: 1}
	if rc.last != want {
		t.Fatalf("request = %+v want %+v", rc.last, want)
	}
	if code := e.run("search", "--sort", "updated", "--namespace", "other", "--offset", "5", "--json"); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if rc.last.OrderBy != "mtime" || rc.last.Namespace != "other" || rc.last.Offset != 5 {
		t.Fatalf("request = %+v", rc.last)
	}
	var res registry.SearchResult
	_ = json.Unmarshal(e.envelope().Data, &res)
	if res.Items == nil || len(res.Items) != 0 || res.Total != 1 {
		t.Fatalf("empty page must have items=[]: %s", e.stdout)
	}
	if !strings.Contains(e.stdout.String(), `"items":[]`) {
		t.Fatalf("items must serialize as []: %s", e.stdout)
	}
}

func TestSearchInvalidArgs(t *testing.T) {
	e, _ := coreSearchEnv(t)
	for _, args := range [][]string{
		{"--limit", "0"}, {"--limit", "101"}, {"--offset", "-1"}, {"--sort", "name"}, {"--order", "up"},
		{"a", "b"}, {"--limit", "abc"}, {"--namespace", "a:b"},
	} {
		// --json 放在前面：pflag 遇到解析错误即停止，后面的 --json 不会生效
		code := e.run(append([]string{"search", "--json"}, args...)...)
		if code != 2 {
			t.Fatalf("%v: exit = %d", args, code)
		}
		if env := e.envelope(); env.Error == nil || env.Error.Code != errs.CodeInvalidArgument {
			t.Fatalf("%v: envelope = %s", args, e.stdout)
		}
	}
	if e.regCalls != 0 {
		t.Fatalf("registry created %d times for invalid args", e.regCalls)
	}
}

func TestSearchErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		exit int
	}{
		{errs.New(errs.CodeNetwork, "down"), 5},
		{errs.New(errs.CodeAuthFailed, "denied"), 3},
		{&errs.Error{Code: errs.CodeServer, Message: "boom", SDKCode: "1016"}, 1},
	} {
		e, _ := coreSearchEnv(t)
		e.fake.ErrSearch = tc.err
		if code := e.run("search", "--json"); code != tc.exit {
			t.Fatalf("exit = %d want %d", code, tc.exit)
		}
		env := e.envelope()
		if env.OK || env.Error == nil || env.Error.Code != errs.CodeOf(tc.err) {
			t.Fatalf("envelope = %s", e.stdout)
		}
		if tc.exit == 1 && env.Error.SDKCode != "1016" {
			t.Fatalf("sdkCode = %q", env.Error.SDKCode)
		}
		if !e.fake.Closed {
			t.Fatal("client not closed")
		}
		e.assertNoToken()
	}
}

func TestSearchHumanOutput(t *testing.T) {
	e, _ := coreSearchEnv(t)
	long := strings.Repeat("x", 100)
	e.fake.Put(&registrytest.Skill{Namespace: "default", Name: "echo", Description: long + "\nsecond line", ActiveVersion: "2.0.0",
		Versions: map[string]map[string]string{"2.0.0": {"SKILL.md": "#"}}})
	if code := e.run("search", "--limit", "2", "--offset", "2"); code != 0 {
		t.Fatalf("exit = %d %s", code, e.stderr)
	}
	out := e.stdout.String()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("lines = %q", lines)
	}
	if f := strings.Fields(lines[0]); strings.Join(f, " ") != "NAME VERSION DOWNLOADS DESCRIPTION" {
		t.Fatalf("header = %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "charlie ") || !strings.Contains(lines[2], "echo") || !strings.Contains(lines[2], "2.0.0") {
		t.Fatalf("rows = %q", lines[1:3])
	}
	if !strings.Contains(lines[2], strings.Repeat("x", 57)+"...") || strings.Contains(lines[2], strings.Repeat("x", 58)) {
		t.Fatalf("description not truncated to 60: %q", lines[2])
	}
	if lines[3] != "Showing 3-4 of 4" {
		t.Fatalf("footer = %q", lines[3])
	}
	e.assertNoToken()

	if code := e.run("search", "nothing-matches"); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if e.stdout.String() != "No skills found.\n" {
		t.Fatalf("empty output = %q", e.stdout.String())
	}
}

func TestSearchVerbosePrintsLogDir(t *testing.T) {
	e, _ := coreSearchEnv(t)
	if code := e.run("search", "--verbose", "--json"); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if !strings.Contains(e.stderr.String(), "logs") {
		t.Fatalf("stderr = %q", e.stderr.String())
	}
	e.envelope() // stdout 仍然只有一个 JSON 对象
}

func TestCoreTruncate(t *testing.T) {
	if got := coreTruncate("a\n b\tc", 60); got != "a b c" {
		t.Fatalf("got %q", got)
	}
	if got := coreTruncate("中文中文中文", 5); got != "中文..." {
		t.Fatalf("got %q", got)
	}
}
