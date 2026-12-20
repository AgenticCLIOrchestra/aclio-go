package codex

import (
	"slices"
	"strings"
	"testing"
)

var testConfig = map[string]string{
	"model_providers.orchestrator.base_url":            `"http://openai-proxy/v1"`,
	"model_provider":                                   `"orchestrator"`,
	"model_providers.orchestrator.request_max_retries": "0",
	"sandbox_workspace_write.network_access":           "true",
}

var testConfigArgs = []string{
	"-c", `model_provider="orchestrator"`,
	"-c", `model_providers.orchestrator.base_url="http://openai-proxy/v1"`,
	"-c", `model_providers.orchestrator.request_max_retries=0`,
	"-c", `sandbox_workspace_write.network_access=true`,
}

// Config is sorted -c overrides after --ignore-user-config, which doesn't
// drop them, and before the MCP overrides and --output-schema.
func TestBuildArgsConfig(t *testing.T) {
	args, err := buildArgs(RunOpts{
		Prompt:           "hi",
		IgnoreUserConfig: true,
		Config:           testConfig,
		MCPServers:       map[string]MCPServer{"s": {Command: "srv"}},
	}, "/tmp/schema.json")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"exec", "--json", "--ignore-user-config"}
	want = append(want, testConfigArgs...)
	want = append(want,
		"-c", `approval_policy="never"`,
		"-c", `mcp_servers.s.command="srv"`,
		"-c", `mcp_servers.s.default_tools_approval_mode="approve"`,
		"--output-schema", "/tmp/schema.json",
		"--", "-",
	)
	if !slices.Equal(args, want) {
		t.Errorf("buildArgs =\n  %q\nwant\n  %q", args, want)
	}
}

// A resume takes the same overrides, after the sandbox's.
func TestBuildArgsConfigResume(t *testing.T) {
	args, err := buildArgs(RunOpts{
		Prompt:          "hi",
		ResumeSessionID: "abc",
		Sandbox:         SandboxWorkspaceWrite,
		Config:          testConfig,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"exec", "--json", "resume", "abc", "-c", `sandbox_mode="workspace-write"`}
	want = append(want, testConfigArgs...)
	want = append(want, "--", "-")
	if !slices.Equal(args, want) {
		t.Errorf("buildArgs =\n  %q\nwant\n  %q", args, want)
	}
}

func TestBuildArgsNoConfig(t *testing.T) {
	for _, config := range []map[string]string{nil, {}} {
		args, err := buildArgs(RunOpts{Prompt: "hi", IgnoreUserConfig: true, Config: config}, "")
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(args, "-c") {
			t.Errorf("buildArgs = %q, want no -c", args)
		}
	}
}

// A bad key, a bad value or a key RunOpts sets is an error, naming the key
// but never the value.
func TestBuildArgsConfigRejects(t *testing.T) {
	const secret = "s3cret"
	for name, config := range map[string]map[string]string{
		"key with a space":      {"a b": "1"},
		"key starting with -":   {"-x": "1"},
		"key with =":            {"a=b": "1"},
		"empty key":             {"": "1"},
		"key with empty part":   {"a..b": "1"},
		"key ending with .":     {"a.": "1"},
		"empty value":           {"a": ""},
		"whitespace value":      {"a": "  "},
		"value with newline":    {"a": `"` + secret + "\nb\""},
		"value with CR":         {"a": `"` + secret + "\r\""},
		"value with NUL":        {"a": `"` + secret + "\x00\""},
		"invalid UTF-8 value":   {"a": `"` + secret + "\xff\""},
		"sandbox_mode":          {"sandbox_mode": `"` + secret + `"`},
		"approval_policy":       {"approval_policy": `"` + secret + `"`},
		"mcp_servers.x.command": {"mcp_servers.x.command": `"` + secret + `"`},
		"mcp_servers":           {"mcp_servers": `"` + secret + `"`},
		"model":                 {"model": `"` + secret + `"`},
	} {
		_, err := buildArgs(RunOpts{Prompt: "x", Config: config}, "")
		if err == nil {
			t.Errorf("%s: accepted %q", name, config)
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: error leaks the value: %v", name, err)
		}
	}
}

// Reserved keys are whole segments: model_provider and model_providers.*
// aren't model.
func TestBuildArgsConfigNotReserved(t *testing.T) {
	for _, key := range []string{"model_provider", "model_providers.x.name", "model_reasoning_effort", "sandbox_workspace_write.network_access"} {
		if _, err := buildArgs(RunOpts{Prompt: "x", Config: map[string]string{key: `"v"`}}, ""); err != nil {
			t.Errorf("%s: %v", key, err)
		}
	}
}
