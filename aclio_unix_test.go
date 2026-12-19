//go:build unix

package aclio

import (
	"os"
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
