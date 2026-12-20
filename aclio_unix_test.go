//go:build unix

package aclio

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenticcliorchestra/aclio-go/codex"
)

// A Codex run passes Request.Env's keys on to its stdio MCP servers as
// env_vars, by name only: the values stay off the command line.
func TestRunMCPServers(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsFile + "'\ncat >/dev/null\n" +
		`echo '{"type":"thread.started","thread_id":"t1"}'` + "\n" +
		`echo '{"type":"item.completed","item":{"type":"agent_message","text":"ok"}}'` + "\n" +
		`echo '{"type":"turn.completed","usage":{"input_tokens":1,"cached_input_tokens":0,"output_tokens":1}}'` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	res, err := Run(Request{
		Provider:  Codex,
		Dir:       t.TempDir(),
		Prompt:    "hi",
		Env:       []string{"API_TOKEN=s3cret", "OTHER=v4lue"},
		LogWriter: &strings.Builder{},
		MCPServers: map[string]MCPServer{
			"gh":   {Command: "gh-mcp", Env: map[string]string{"MODE": "ro"}},
			"docs": {Type: "http", URL: "https://docs.example.com/mcp"},
		},
		CodexOpts: &codex.RunOpts{Ephemeral: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "ok" {
		t.Errorf("Text = %q", res.Text)
	}
	data, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if !strings.Contains(got, `mcp_servers.gh.env_vars=["API_TOKEN", "OTHER"]`+"\n") {
		t.Errorf("args = %q, want gh's env_vars", got)
	}
	if strings.Contains(got, "mcp_servers.docs.env_vars") {
		t.Errorf("args = %q: an HTTP server got env_vars", got)
	}
	if strings.Contains(got, "s3cret") || strings.Contains(got, "v4lue") {
		t.Errorf("args leak a Request.Env value: %q", got)
	}
}

// CodexOpts.Config reaches the CLI as -c overrides beside
// --ignore-user-config, for a run and for a session's first and resumed
// turns.
func TestCodexConfig(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> '" + argsFile + "'\necho END >> '" + argsFile + "'\ncat >/dev/null\n" +
		`echo '{"type":"thread.started","thread_id":"t1"}'` + "\n" +
		`echo '{"type":"item.completed","item":{"type":"agent_message","text":"ok"}}'` + "\n" +
		`echo '{"type":"turn.completed","usage":{"input_tokens":1,"cached_input_tokens":0,"output_tokens":1}}'` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	req := Request{
		Provider:  Codex,
		Dir:       t.TempDir(),
		LogWriter: &strings.Builder{},
		CodexOpts: &codex.RunOpts{
			Ephemeral:        true,
			IgnoreUserConfig: true,
			Config: map[string]string{
				"model_providers.orchestrator.env_key": `"ORCHESTRATOR_OPENAI_API_KEY"`,
				"model_provider":                       `"orchestrator"`,
			},
		},
	}
	run := req
	run.Prompt = "hi"
	if _, err := Run(run); err != nil {
		t.Fatal(err)
	}
	s, err := StartSession(req)
	if err != nil {
		t.Fatal(err)
	}
	defer CloseSession(s)
	for range 2 {
		if _, err := Send(s, "hi"); err != nil {
			t.Fatal(err)
		}
	}

	data, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSuffix(string(data), "END\n"), "END\n")
	if len(calls) != 3 {
		t.Fatalf("calls = %q", calls)
	}
	const overrides = "--ignore-user-config\n-c\nmodel_provider=\"orchestrator\"\n-c\nmodel_providers.orchestrator.env_key=\"ORCHESTRATOR_OPENAI_API_KEY\"\n"
	for i, call := range calls {
		if !strings.Contains(call, overrides) {
			t.Errorf("call %d args = %q, want %q", i, call, overrides)
		}
	}
	if !strings.HasPrefix(calls[2], "exec\n--json\nresume\nt1\n") {
		t.Errorf("second turn args = %q, want a resume of t1", calls[2])
	}
}

// failingCodex puts a fake codex first on PATH that starts thread t-fail,
// reports a refused request and exits 1, and returns a CODEX_HOME holding the
// thread's session file.
func failingCodex(t *testing.T) string {
	t.Helper()
	const thread = "019b3a5e-7c1d-7f20-9a4b-3c2d1e0f9a8b"
	dir := t.TempDir()
	script := "#!/bin/sh\ncat >/dev/null\n" +
		`echo '{"type":"thread.started","thread_id":"` + thread + `"}'` + "\n" +
		`echo '{"type":"turn.started"}'` + "\n" +
		`echo '{"type":"error","message":"{\"type\":\"error\",\"error\":{\"message\":\"Invalid schema.\",\"code\":\"invalid_json_schema\"},\"status\":400}"}'` + "\n" +
		`echo '{"type":"turn.failed","error":{"message":"{\"type\":\"error\",\"error\":{\"message\":\"Invalid schema.\",\"code\":\"invalid_json_schema\"},\"status\":400}"}}'` + "\n" +
		"exit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	home := t.TempDir()
	data, err := os.ReadFile(filepath.Join("codex", "testdata", "resumed.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	day := filepath.Join(home, "sessions", "2026", "12", "19")
	if err := os.MkdirAll(day, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(day, "rollout-2026-12-19T10-00-00-"+thread+".jsonl"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return home
}

// A failed Codex run returns its Result (thread, usage, cost of what ran)
// beside an error carrying Codex's reason and wrapping the exit error.
func TestRunStructuredCodexFailure(t *testing.T) {
	home := failingCodex(t)
	_, res, err := RunStructured[struct {
		Word string `json:"word"`
	}](Request{
		Provider:  Codex,
		Dir:       t.TempDir(),
		Prompt:    "hi",
		Env:       []string{"CODEX_HOME=" + home},
		LogWriter: &strings.Builder{},
	})
	if err == nil || err.Error() != "codex: exit status 1: invalid_json_schema (400): Invalid schema." {
		t.Fatalf("err = %v", err)
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Errorf("errors.As(%v, *exec.ExitError) = false", err)
	}
	if res.Provider != Codex || res.SessionID != "019b3a5e-7c1d-7f20-9a4b-3c2d1e0f9a8b" ||
		res.InputTokens != 20 || res.CachedTokens != 13963 || res.OutputTokens != 5 || res.CostUSD <= 0 {
		t.Errorf("res = %+v", res)
	}
}

// A failed Codex session turn returns its Result too, and the session takes
// up its thread.
func TestSendCodexFailure(t *testing.T) {
	home := failingCodex(t)
	s, err := StartSession(Request{Provider: Codex, Dir: t.TempDir(), Env: []string{"CODEX_HOME=" + home}, LogWriter: &strings.Builder{}})
	if err != nil {
		t.Fatal(err)
	}
	defer CloseSession(s)
	res, err := Send(s, "hi")
	if err == nil || !strings.Contains(err.Error(), "Invalid schema.") {
		t.Fatalf("err = %v", err)
	}
	if res.SessionID != "019b3a5e-7c1d-7f20-9a4b-3c2d1e0f9a8b" || res.CostUSD <= 0 {
		t.Errorf("res = %+v", res)
	}
	if id := SessionID(s); id != res.SessionID {
		t.Errorf("SessionID = %q", id)
	}
}

// A flag-like Codex ResumeID (here --last) is an error before the CLI
// starts, for a run and for a session's turn alike.
func TestCodexBadResumeID(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	script := "#!/bin/sh\ntouch '" + marker + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	req := Request{Provider: Codex, Dir: t.TempDir(), ResumeID: "--last", LogWriter: &strings.Builder{}}
	run := req
	run.Prompt = "hi"
	if _, err := Run(run); err == nil || !strings.Contains(err.Error(), `invalid resume session id: "--last"`) {
		t.Errorf("Run err = %v", err)
	}
	s, err := StartSession(req)
	if err != nil {
		t.Fatal(err)
	}
	defer CloseSession(s)
	if _, err := Send(s, "hi"); err == nil || !strings.Contains(err.Error(), `invalid resume session id: "--last"`) {
		t.Errorf("Send err = %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("codex was started")
	}
}
