package codex

import (
	"slices"
	"strings"
	"testing"
)

func TestBuildArgs(t *testing.T) {
	args, err := buildArgs(RunOpts{
		Prompt:           "do the thing",
		Model:            "gpt-5.5-codex",
		Sandbox:          SandboxReadOnly,
		SkipGitRepoCheck: true,
		Ephemeral:        true,
		ResumeSessionID:  "abc-123",
	}, "/tmp/schema.json")
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"exec", "--json",
		"resume", "abc-123",
		"--model", "gpt-5.5-codex",
		// `codex exec resume` has no --sandbox flag.
		"-c", `sandbox_mode="read-only"`,
		"--skip-git-repo-check",
		"--ephemeral",
		"--output-schema", "/tmp/schema.json",
		"--", "-",
	}
	if !slices.Equal(args, want) {
		t.Errorf("buildArgs =\n  %v\nwant\n  %v", args, want)
	}
}

// A new run's sandbox is the --sandbox flag, which only `codex exec` has.
func TestBuildArgsSandboxWithoutResume(t *testing.T) {
	args, err := buildArgs(RunOpts{Prompt: "hi", Sandbox: SandboxWorkspaceWrite}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"exec", "--json", "--sandbox", "workspace-write", "--", "-"}
	if !slices.Equal(args, want) {
		t.Errorf("buildArgs = %v, want %v", args, want)
	}
}

func TestBuildArgsMinimal(t *testing.T) {
	args, err := buildArgs(RunOpts{Prompt: "hi"}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"exec", "--json", "--", "-"}
	if !slices.Equal(args, want) {
		t.Errorf("buildArgs = %v, want %v", args, want)
	}
}

func TestBuildArgsPromptNotInArgv(t *testing.T) {
	// The prompt travels on stdin (ARG_MAX), never as an argv element — a
	// prompt that looks like a flag or is huge must not appear in args.
	prompt := "--help please " + strings.Repeat("x", 4096)
	args, err := buildArgs(RunOpts{Prompt: prompt}, "")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(args, prompt) {
		t.Error("prompt leaked into argv; it must be fed via stdin")
	}
	// stdin is requested via the `-` positional after the `--` guard.
	if args[len(args)-2] != "--" || args[len(args)-1] != "-" {
		t.Errorf("expected trailing `-- -` stdin sentinel, got: %v", args)
	}
}

func TestBuildArgsRejectsBadInput(t *testing.T) {
	if _, err := buildArgs(RunOpts{Prompt: "x", Model: "bad; rm -rf /"}, ""); err == nil {
		t.Error("accepted a model with shell metacharacters")
	}
	if _, err := buildArgs(RunOpts{Prompt: "x", Sandbox: "yolo"}, ""); err == nil {
		t.Error("accepted an invalid sandbox mode")
	}
}

func TestBuildArgsResumeID(t *testing.T) {
	for _, id := range []string{
		"--last",
		"-x",
		"-",
		"--dangerously-bypass-approvals-and-sandbox",
		"abc\n",
		"abc\x00",
	} {
		args, err := buildArgs(RunOpts{Prompt: "x", ResumeSessionID: id, Sandbox: SandboxReadOnly}, "")
		if err == nil {
			t.Errorf("accepted resume id %q: %q", id, args)
		} else if !strings.Contains(err.Error(), "invalid resume session id") {
			t.Errorf("resume id %q: unexpected error %v", id, err)
		}
	}
	// Codex also resumes by thread name, so names keep working.
	for _, name := range []string{"my-feature", "fix login", "v1.2"} {
		if _, err := buildArgs(RunOpts{Prompt: "x", ResumeSessionID: name}, ""); err != nil {
			t.Errorf("refused thread name %q: %v", name, err)
		}
	}
	const id = "01a28e8b-4f63-71f0-b394-5e7353bd3153"
	args, err := buildArgs(RunOpts{Prompt: "x", ResumeSessionID: id}, "")
	if err != nil {
		t.Fatalf("refused a real thread id: %v", err)
	}
	if args[2] != "resume" || args[3] != id {
		t.Errorf("thread id not after resume: %q", args)
	}
}

func TestParseStructured(t *testing.T) {
	type out struct {
		Answer string `json:"answer"`
		N      int    `json:"n"`
	}
	v, err := ParseStructured[out](`{"answer": "42", "n": 7}`)
	if err != nil {
		t.Fatal(err)
	}
	if v.Answer != "42" || v.N != 7 {
		t.Errorf("decoded = %+v", v)
	}
	if _, err := ParseStructured[out]("not json"); err == nil {
		t.Error("accepted non-JSON final text")
	}
}

// MCP servers are -c overrides after the global flags: approval_policy once,
// then each server's keys by name, values as TOML, approval last.
func TestBuildArgsMCP(t *testing.T) {
	args, err := buildArgs(RunOpts{
		Prompt:           "hi",
		Ephemeral:        true,
		IgnoreUserConfig: true,
		MCPServers: map[string]MCPServer{
			"web": {
				URL:               "https://example.com/mcp",
				Headers:           map[string]string{"X-Team": "a", "Accept": "b"},
				EnvHTTPHeaders:    map[string]string{"X-Key": "WEB_KEY"},
				BearerTokenEnvVar: "WEB_TOKEN",
			},
			"browser": {
				Command:           "/abs/browser-mcp",
				Args:              []string{"--headless", `C:\dir`},
				Env:               map[string]string{"CFG": `{"a":"b\n"}`},
				EnvVars:           []string{"GH_TOKEN"},
				EnabledTools:      []string{"observe", "act"},
				StartupTimeoutSec: 120,
				ToolTimeoutSec:    900,
			},
		},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"exec", "--json",
		"--ephemeral",
		"--ignore-user-config",
		"-c", `approval_policy="never"`,
		"-c", `mcp_servers.browser.command="/abs/browser-mcp"`,
		"-c", `mcp_servers.browser.args=["--headless", "C:\\dir"]`,
		"-c", `mcp_servers.browser.env={"CFG" = "{\"a\":\"b\\n\"}"}`,
		"-c", `mcp_servers.browser.env_vars=["GH_TOKEN"]`,
		"-c", `mcp_servers.browser.enabled_tools=["observe", "act"]`,
		"-c", `mcp_servers.browser.startup_timeout_sec=120`,
		"-c", `mcp_servers.browser.tool_timeout_sec=900`,
		"-c", `mcp_servers.browser.default_tools_approval_mode="approve"`,
		"-c", `mcp_servers.web.url="https://example.com/mcp"`,
		"-c", `mcp_servers.web.http_headers={"Accept" = "b", "X-Team" = "a"}`,
		"-c", `mcp_servers.web.env_http_headers={"X-Key" = "WEB_KEY"}`,
		"-c", `mcp_servers.web.bearer_token_env_var="WEB_TOKEN"`,
		"-c", `mcp_servers.web.default_tools_approval_mode="approve"`,
		"--", "-",
	}
	if !slices.Equal(args, want) {
		t.Errorf("buildArgs =\n  %q\nwant\n  %q", args, want)
	}
}

// An empty EnabledTools is no tool at all, unlike nil; a resume takes the
// same overrides.
func TestBuildArgsMCPEmptyToolsResume(t *testing.T) {
	args, err := buildArgs(RunOpts{
		Prompt:          "hi",
		ResumeSessionID: "abc",
		MCPServers:      map[string]MCPServer{"s": {Command: "srv", EnabledTools: []string{}}},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"exec", "--json", "resume", "abc",
		"-c", `approval_policy="never"`,
		"-c", `mcp_servers.s.command="srv"`,
		"-c", `mcp_servers.s.enabled_tools=[]`,
		"-c", `mcp_servers.s.default_tools_approval_mode="approve"`,
		"--", "-",
	}
	if !slices.Equal(args, want) {
		t.Errorf("buildArgs =\n  %q\nwant\n  %q", args, want)
	}
}

func TestTOMLString(t *testing.T) {
	for in, want := range map[string]string{
		``:             `""`,
		`plain`:        `"plain"`,
		`say "hi"`:     `"say \"hi\""`,
		`a\b`:          `"a\\b"`,
		"t\tn\nr\r":    `"t\tn\nr\r"`,
		"\x00\x1f\x7f": `"\u0000\u001F\u007F"`,
		"é😀":           `"é😀"`,
	} {
		if got := tomlString(in); got != want {
			t.Errorf("tomlString(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestBuildArgsMCPRejects(t *testing.T) {
	for name, servers := range map[string]map[string]MCPServer{
		"name starting with -":    {"-x": {Command: "srv"}},
		"name with .":             {"a.b": {Command: "srv"}},
		"name with =":             {"a=b": {Command: "srv"}},
		"empty name":              {"": {Command: "srv"}},
		"neither command nor url": {"s": {}},
		"both command and url":    {"s": {Command: "srv", URL: "https://x"}},
		"args with a url":         {"s": {URL: "https://x", Args: []string{"a"}}},
		"env with a url":          {"s": {URL: "https://x", Env: map[string]string{"A": "b"}}},
		"env_vars with a url":     {"s": {URL: "https://x", EnvVars: []string{"A"}}},
		"headers with a command":  {"s": {Command: "srv", Headers: map[string]string{"A": "b"}}},
		"bearer with a command":   {"s": {Command: "srv", BearerTokenEnvVar: "T"}},
		"negative startup":        {"s": {Command: "srv", StartupTimeoutSec: -1}},
		"negative tool timeout":   {"s": {Command: "srv", ToolTimeoutSec: -1}},
		"invalid UTF-8":           {"s": {Command: "srv", Env: map[string]string{"A": "\xff"}}},
	} {
		if _, err := buildArgs(RunOpts{Prompt: "x", MCPServers: servers}, ""); err == nil {
			t.Errorf("%s: accepted %+v", name, servers)
		}
	}
}
