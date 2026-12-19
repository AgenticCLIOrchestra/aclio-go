package claude

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/agenticcliorchestra/aclio-go/internal/cliexec"
)

func TestIsValidModel(t *testing.T) {
	valid := []Model{
		Default, Opus, Sonnet, Haiku, OpusPlan,
		Fable52, Fable51, Fable5,
		Mythos52, Mythos51, Mythos5, MythosPreview,
		Opus55, Opus5, Opus48, Opus47, Opus46, Opus45, Opus41, Opus4, Opus3,
		Sonnet55, Sonnet5, Sonnet46, Sonnet45, Sonnet4, Sonnet37, Sonnet35, Sonnet35June, Sonnet3,
		Haiku55, Haiku45, Haiku35, Haiku3,
		Claude21, Claude20,
		"claude-sonnet-4-6", "claude-opus-4-8[1m]", "claude-2.1",
	}
	for _, m := range valid {
		if !IsValidModel(m) {
			t.Errorf("IsValidModel(%q) = false, want true", m)
		}
	}

	invalid := []Model{
		"", "gpt-4", "claude-", "claude-opus; rm -rf /", "--model", "claude-opus 4",
	}
	for _, m := range invalid {
		if IsValidModel(m) {
			t.Errorf("IsValidModel(%q) = true, want false", m)
		}
	}
}

func TestPinnedModelIDs(t *testing.T) {
	tests := []struct {
		got  Model
		want string
	}{
		{Fable52, "claude-fable-5-2"},
		{Fable51, "claude-fable-5-1"},
		{Fable5, "claude-fable-5"},
		{Mythos52, "claude-mythos-5-2"},
		{Mythos51, "claude-mythos-5-1"},
		{Mythos5, "claude-mythos-5"},
		{MythosPreview, "claude-mythos-preview"},
		{Opus55, "claude-opus-5-5"},
		{Opus5, "claude-opus-5"},
		{Opus48, "claude-opus-4-8"},
		{Opus47, "claude-opus-4-7"},
		{Opus46, "claude-opus-4-6"},
		{Opus45, "claude-opus-4-5-20251101"},
		{Sonnet55, "claude-sonnet-5-5"},
		{Sonnet5, "claude-sonnet-5"},
		{Sonnet46, "claude-sonnet-4-6"},
		{Haiku55, "claude-haiku-5-5"},
		{Haiku45, "claude-haiku-4-5-20251001"},
	}
	for _, tt := range tests {
		if string(tt.got) != tt.want {
			t.Errorf("pinned model = %q, want %q", tt.got, tt.want)
		}
	}
}

// TestRetiredModelIDs pins the IDs the Claude API no longer serves; they stay
// for reference and must keep their values.
func TestRetiredModelIDs(t *testing.T) {
	tests := []struct {
		got  Model
		want string
	}{
		{Opus41, "claude-opus-4-1-20250805"},
		{Opus4, "claude-opus-4-20250514"},
		{Opus3, "claude-3-opus-20240229"},
		{Sonnet45, "claude-sonnet-4-5-20250929"},
		{Sonnet4, "claude-sonnet-4-20250514"},
		{Sonnet37, "claude-3-7-sonnet-20250219"},
		{Sonnet35, "claude-3-5-sonnet-20241022"},
		{Sonnet35June, "claude-3-5-sonnet-20240620"},
		{Sonnet3, "claude-3-sonnet-20240229"},
		{Haiku35, "claude-3-5-haiku-20241022"},
		{Haiku3, "claude-3-haiku-20240307"},
		{Claude21, "claude-2.1"},
		{Claude20, "claude-2.0"},
	}
	for _, tt := range tests {
		if string(tt.got) != tt.want {
			t.Errorf("pinned model = %q, want %q", tt.got, tt.want)
		}
	}
}

func TestIsValidAllowedTool(t *testing.T) {
	valid := []string{
		"Bash", "Read", "WebFetch", "Bash(git status)", "WebFetch(domain:example.com)",
		"mcp__github", "mcp__github__get_issue",
		"mcp__brave-search__search", "mcp__my-server__*", "mcp__github__get_*",
	}
	for _, tool := range valid {
		if !isValidAllowedTool(tool) {
			t.Errorf("isValidAllowedTool(%q) = false, want true", tool)
		}
	}

	invalid := []string{"", "--allowedTools", "Bash git", "1Bash", "-Bash", "*", "mcp__a b__c"}
	for _, tool := range invalid {
		if isValidAllowedTool(tool) {
			t.Errorf("isValidAllowedTool(%q) = true, want false", tool)
		}
	}
}

func TestParseResultAndStructured(t *testing.T) {
	blob := `{
		"type": "result",
		"is_error": false,
		"session_id": "sess-123",
		"total_cost_usd": 0.0123,
		"structured_output": {"answer": "42", "confidence": 0.9},
		"usage": {
			"input_tokens": 10,
			"output_tokens": 20,
			"cache_read_input_tokens": 30,
			"cache_creation_input_tokens": 40,
			"cache_creation": {"ephemeral_1h_input_tokens": 5, "ephemeral_5m_input_tokens": 35}
		}
	}`

	parsed, err := ParseResult(blob)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.SessionID != "sess-123" {
		t.Errorf("SessionID = %q", parsed.SessionID)
	}
	if parsed.Usage.CacheReadInputTokens != 30 {
		t.Errorf("CacheReadInputTokens = %d", parsed.Usage.CacheReadInputTokens)
	}
	if parsed.Usage.CacheCreation.Ephemeral5mInputTokens != 35 {
		t.Errorf("Ephemeral5mInputTokens = %d", parsed.Usage.CacheCreation.Ephemeral5mInputTokens)
	}

	var out struct {
		Answer     string  `json:"answer"`
		Confidence float64 `json:"confidence"`
	}
	if err := Structured(blob, &out); err != nil {
		t.Fatal(err)
	}
	if out.Answer != "42" || out.Confidence != 0.9 {
		t.Errorf("Structured = %+v", out)
	}
}

func TestParseStructured(t *testing.T) {
	blob := `{
		"type": "result",
		"session_id": "sess-456",
		"structured_output": {"answer": "42"}
	}`

	type out struct {
		Answer string `json:"answer"`
	}
	decoded, parsed, err := ParseStructured[out](blob)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Answer != "42" {
		t.Errorf("decoded = %+v", decoded)
	}
	if parsed.SessionID != "sess-456" {
		t.Errorf("SessionID = %q", parsed.SessionID)
	}

	if _, _, err := ParseStructured[out]("not json"); err == nil {
		t.Error("ParseStructured accepted a non-JSON blob")
	}
}

// structured_output is decoded from the CLI's own JSON, not through a map of
// float64s (the real CLI never prints such numbers; this checks the decoder).
func TestStructuredKeepsIntegerPrecision(t *testing.T) {
	blob := `{"type":"result","session_id":"s","structured_output":{"id":9007199254740993,"max":9223372036854775807,"umax":18446744073709551615}}`

	type big struct {
		ID   int64  `json:"id"`
		Max  int64  `json:"max"`
		UMax uint64 `json:"umax"`
	}
	want := big{ID: 9007199254740993, Max: math.MaxInt64, UMax: math.MaxUint64}

	got, parsed, err := ParseStructured[big](blob)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("ParseStructured = %+v, want %+v", got, want)
	}
	if string(parsed.StructuredOutputRaw) != `{"id":9007199254740993,"max":9223372036854775807,"umax":18446744073709551615}` {
		t.Errorf("StructuredOutputRaw = %s", parsed.StructuredOutputRaw)
	}
	if _, ok := parsed.StructuredOutput["id"].(float64); !ok {
		t.Errorf("StructuredOutput[id] = %T, want float64 as before", parsed.StructuredOutput["id"])
	}

	var viaStructured big
	if err := Structured(blob, &viaStructured); err != nil {
		t.Fatal(err)
	}
	if viaStructured != want {
		t.Errorf("Structured = %+v, want %+v", viaStructured, want)
	}
}

// Decoding into json.RawMessage keeps the CLI's bytes: key order, spacing
// and numbers as printed.
func TestStructuredRawKeepsBytes(t *testing.T) {
	blob := `{"type":"result","structured_output":{"z": 1.50, "a": 9007199254740993}}`
	raw, _, err := ParseStructured[json.RawMessage](blob)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"z": 1.50, "a": 9007199254740993}` {
		t.Errorf("raw = %s", raw)
	}
}

// A result without structured_output, absent or null, is an error with the
// CLI's text, never a zero value.
func TestStructuredOutputMissing(t *testing.T) {
	type out struct {
		Severity string `json:"severity"`
	}
	for _, blob := range []string{
		`{"type":"result","subtype":"success","session_id":"s","total_cost_usd":0.01,"result":"I could not comply"}`,
		`{"type":"result","subtype":"success","session_id":"s","total_cost_usd":0.01,"result":"I could not comply","structured_output":null}`,
	} {
		v, parsed, err := ParseStructured[out](blob)
		if !errors.Is(err, ErrNoStructuredOutput) {
			t.Fatalf("%s: err = %v, want ErrNoStructuredOutput", blob, err)
		}
		if want := "claude result has no structured_output (success: I could not comply)"; err.Error() != want {
			t.Errorf("err = %q, want %q", err, want)
		}
		if v != (out{}) || parsed == nil || parsed.SessionID != "s" || parsed.OwnTotals.CostUSD != 0.01 {
			t.Errorf("v = %+v, parsed = %+v", v, parsed)
		}

		dst := out{Severity: "kept"}
		if err := Structured(blob, &dst); !errors.Is(err, ErrNoStructuredOutput) || dst.Severity != "kept" {
			t.Errorf("Structured: err = %v, dst = %+v", err, dst)
		}
	}

	if _, _, err := ParseStructured[out](`{"type":"result"}`); err == nil || err.Error() != ErrNoStructuredOutput.Error() {
		t.Errorf("bare result: err = %v", err)
	}
	// An empty object is an answer, if an empty one.
	if _, _, err := ParseStructured[out](`{"type":"result","structured_output":{}}`); err != nil {
		t.Errorf("empty structured_output: %v", err)
	}
}

func TestRunRejectsInvalidInputs(t *testing.T) {
	if _, err := Run(t.TempDir(), RunOpts{Prompt: "hi", ModelID: "gpt-4"}); err == nil {
		t.Error("Run accepted an invalid model")
	}
	if _, err := Run(t.TempDir(), RunOpts{Prompt: "hi", ModelID: Sonnet, AllowedTools: []string{"--bad"}}); err == nil {
		t.Error("Run accepted an invalid allowed tool")
	}
	if _, err := Run(t.TempDir(), RunOpts{Prompt: "hi", ModelID: Sonnet, DisallowedTools: []string{"--bad"}}); err == nil {
		t.Error("Run accepted an invalid disallowed tool")
	}
}

// TestBuildArgsDisallowedTools — deny rules ride the same validation as allow
// rules and land as repeated --disallowedTools flags, after the allow flags.
func TestBuildArgsDisallowedTools(t *testing.T) {
	args, err := buildArgs(RunOpts{
		ModelID:         Sonnet,
		AllowedTools:    []string{"Bash(git fetch:*)"},
		DisallowedTools: []string{"Bash(git fetch)"},
	})
	if err != nil {
		t.Fatalf("buildArgs: %v", err)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--allowedTools Bash(git fetch:*)") {
		t.Errorf("allow flag missing from args: %q", joined)
	}
	if !strings.Contains(joined, "--disallowedTools Bash(git fetch)") {
		t.Errorf("deny flag missing from args: %q", joined)
	}
}

// TestLogStart — one greppable [start] line per call, carrying the op name
// (pairing with the [cache] completion line), model, and prompt size. A named
// run's prefix carries the name; a blank name stays bare [claude].
func TestLogStart(t *testing.T) {
	got := captureLog(t, "[claude] [triage]", func(l cliexec.Logger) {
		logStart(RunOpts{Name: "triage", ModelID: Sonnet, Prompt: "12345"}, l)
	})
	want := "[claude] [triage] [start] op=triage model=" + string(Sonnet) + " prompt_chars=5\n"
	if got != want {
		t.Errorf("logStart wrote %q, want %q", got, want)
	}

	got = captureLog(t, "[claude]", func(l cliexec.Logger) {
		logStart(RunOpts{ModelID: Sonnet}, l)
	})
	if !strings.HasPrefix(got, "[claude] [start] ") || !strings.Contains(got, "op=unnamed") {
		t.Errorf("blank name should log bare [claude] [start] with op=unnamed, got %q", got)
	}
}

// TestBuildArgsRejectsBadMCPServers — names that could smuggle a flag or
// make mcp__<server>__<tool> ambiguous, and configurations the CLI would
// reject, fail before anything is spawned.
func TestBuildArgsRejectsBadMCPServers(t *testing.T) {
	stdio := MCPServer{Command: "srv"}
	bad := []map[string]MCPServer{
		{"": stdio},
		{"-x": stdio},
		{"--mcp-config": stdio},
		{"_x": stdio},
		{"a__b": stdio},
		{"a_": stdio},
		{"a b": stdio},
		{"a.b": stdio},
		{"a/b": stdio},
		{"ok": {}},
		{"ok": {URL: "https://example.com/mcp"}},
		{"ok": {Type: "stdio", URL: "https://example.com/mcp"}},
		{"ok": {Type: "http"}},
		{"ok": {Type: "stdio"}},
	}
	for _, servers := range bad {
		if _, err := buildArgs(RunOpts{ModelID: Sonnet, MCPServers: servers}); err == nil {
			t.Errorf("buildArgs accepted MCP servers %+v", servers)
		}
	}

	good := map[string]MCPServer{
		"github":       {Command: "gh-mcp", Args: []string{"--read-only"}},
		"brave-search": {Type: "stdio", Command: "brave"},
		"a_b-2":        {Type: "http", URL: "https://example.com/mcp"},
		"9":            {Type: "sse", URL: "https://example.com/sse"},
	}
	if _, err := buildArgs(RunOpts{ModelID: Sonnet, MCPServers: good}); err != nil {
		t.Errorf("buildArgs rejected good MCP servers: %v", err)
	}
}

// TestMCPArgs — --mcp-config takes the written file; --strict-mcp-config
// follows by default when servers are given, and StrictMCPConfig overrides
// that either way.
func TestMCPArgs(t *testing.T) {
	servers := map[string]MCPServer{"gh": {Command: "gh-mcp"}}
	yes, no := true, false
	cases := []struct {
		opts RunOpts
		path string
		want string
	}{
		{RunOpts{}, "", ""},
		{RunOpts{MCPServers: servers}, "/tmp/c.json", "--mcp-config /tmp/c.json --strict-mcp-config"},
		{RunOpts{MCPServers: servers, StrictMCPConfig: &no}, "/tmp/c.json", "--mcp-config /tmp/c.json"},
		{RunOpts{MCPServers: servers, StrictMCPConfig: &yes}, "/tmp/c.json", "--mcp-config /tmp/c.json --strict-mcp-config"},
		{RunOpts{StrictMCPConfig: &yes}, "", "--strict-mcp-config"},
		{RunOpts{StrictMCPConfig: &no}, "", ""},
	}
	for _, c := range cases {
		if got := strings.Join(mcpArgs(c.opts, c.path), " "); got != c.want {
			t.Errorf("mcpArgs(%+v, %q) = %q, want %q", c.opts, c.path, got, c.want)
		}
	}
}

// TestWriteMCPConfig — the file is Claude Code's {"mcpServers": ...} shape,
// readable by the owner only, and gone after cleanup.
func TestWriteMCPConfig(t *testing.T) {
	path, cleanup, err := writeMCPConfig(nil)
	if err != nil || path != "" {
		t.Fatalf("no servers: path = %q, err = %v", path, err)
	}
	cleanup()

	servers := map[string]MCPServer{
		"gh":  {Command: "gh-mcp", Args: []string{"--read-only"}, Env: map[string]string{"GH_TOKEN": "secret-token"}},
		"web": {Type: "http", URL: "https://example.com/mcp", Headers: map[string]string{"Authorization": "Bearer ${TOKEN}"}},
	}
	path, cleanup, err = writeMCPConfig(servers)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"mcpServers":{"gh":{"command":"gh-mcp","args":["--read-only"],"env":{"GH_TOKEN":"secret-token"}},` +
		`"web":{"type":"http","url":"https://example.com/mcp","headers":{"Authorization":"Bearer ${TOKEN}"}}}}`
	if string(data) != want {
		t.Errorf("config = %s, want %s", data, want)
	}
	cleanup()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("config still there after cleanup (stat: %v)", err)
	}
}

// TestLogStartMCPServers — the [start] line names the MCP servers, never
// their configurations.
func TestLogStartMCPServers(t *testing.T) {
	got := captureLog(t, "[claude]", func(l cliexec.Logger) {
		logStart(RunOpts{ModelID: Sonnet, MCPServers: map[string]MCPServer{
			"web": {Type: "http", URL: "https://example.com", Headers: map[string]string{"X-Key": "secret"}},
			"gh":  {Command: "gh-mcp"},
		}}, l)
	})
	want := "[claude] [start] op=unnamed model=" + string(Sonnet) + " prompt_chars=0 mcp_servers=gh,web\n"
	if got != want {
		t.Errorf("logStart wrote %q, want %q", got, want)
	}
}
