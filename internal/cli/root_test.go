package cli

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestExecuteJSONAfterBadFlag(t *testing.T) {
	var out, errb bytes.Buffer
	app := &App{Stdout: &out, Stderr: &errb, HomeDir: func() (string, error) { return t.TempDir(), nil }}
	code := Execute(app, []string{"search", "--limit", "abc", "--json"})
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%s", code, errb.String())
	}
	var env struct {
		OK    bool `json:"ok"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not a JSON envelope: %q (%v)", out.String(), err)
	}
	if env.OK || env.Error.Code != "INVALID_ARGUMENT" {
		t.Fatalf("unexpected envelope: %s", out.String())
	}
}

func TestExecuteUnknownCommandJSON(t *testing.T) {
	var out, errb bytes.Buffer
	app := &App{Stdout: &out, Stderr: &errb, HomeDir: func() (string, error) { return t.TempDir(), nil }}
	code := Execute(app, []string{"--json", "nope"})
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; out=%s err=%s", code, out.String(), errb.String())
	}
	if !json.Valid(out.Bytes()) {
		t.Fatalf("stdout is not JSON: %q", out.String())
	}
}
