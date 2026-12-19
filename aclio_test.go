package aclio

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"

	"github.com/agenticcliorchestra/aclio-go/claude"
	"github.com/agenticcliorchestra/aclio-go/codex"
	"github.com/agenticcliorchestra/aclio-go/internal/cliexec"
)

func TestClaudeOptsMapping(t *testing.T) {
	opts := claudeOpts(Request{
		Provider:   Claude,
		Prompt:     "hi",
		Model:      "sonnet",
		JSONSchema: `{"type":"object"}`,
		ResumeID:   "sess-1",
		Name:       "op",
		Stream:     true,
		ClaudeOpts: &claude.RunOpts{
			AllowedTools:     []string{"Read"},
			SystemPromptFile: "/abs/sys.md",
			MaxTurns:         5,
			ForkSession:      true,
			TempDir:          "/tmp/dbg",
			// These must NOT override the shared fields:
			Prompt:  "IGNORED",
			ModelID: "IGNORED",
		},
	})

	if opts.Prompt != "hi" || opts.ModelID != "sonnet" || opts.ResumeSessionID != "sess-1" {
		t.Errorf("shared fields not taken from Request: %+v", opts)
	}
	if !opts.Stream || opts.Name != "op" || opts.JsonSchema != `{"type":"object"}` {
		t.Errorf("shared fields wrong: %+v", opts)
	}
	if len(opts.AllowedTools) != 1 || opts.SystemPromptFile != "/abs/sys.md" || opts.MaxTurns != 5 || opts.TempDir != "/tmp/dbg" || !opts.ForkSession {
		t.Errorf("claude-only extras not overlaid: %+v", opts)
	}
}

func TestClaudeOptsDefaultModel(t *testing.T) {
	opts := claudeOpts(Request{Provider: Claude, Prompt: "hi"})
	if opts.ModelID != claude.Default {
		t.Errorf("empty model = %q, want %q", opts.ModelID, claude.Default)
	}
}

// A Codex result carries the run's cost, and its input tokens leave out the
// cached and cache-write tokens Codex counts in them, as Claude's do.
func TestCodexResultMapping(t *testing.T) {
	got := codexResult(&codex.RunResult{
		ThreadID:  "th-1",
		FinalText: "done",
		Usage: codex.Usage{
			InputTokens: 14000, CachedInputTokens: 13824, CacheWriteInputTokens: 100,
			OutputTokens: 20, ReasoningOutputTokens: 8,
		},
		CostUSD: 0.0123,
	})
	want := Result{
		Provider: Codex, Text: "done", SessionID: "th-1", CostUSD: 0.0123,
		InputTokens: 76, OutputTokens: 20, CachedTokens: 13824, CacheCreationTokens: 100,
	}
	if got != want {
		t.Errorf("codexResult =\n  %+v\nwant\n  %+v", got, want)
	}
	// Cached tokens over the input (never from Codex) don't go negative.
	if r := codexResult(&codex.RunResult{Usage: codex.Usage{InputTokens: 5, CachedInputTokens: 9}}); r.InputTokens != 0 {
		t.Errorf("InputTokens = %d, want 0", r.InputTokens)
	}
}

func TestCodexOptsMapping(t *testing.T) {
	opts := codexOpts(Request{
		Provider:   Codex,
		Prompt:     "hi",
		Model:      "gpt-6.3-astra",
		JSONSchema: `{"type":"object"}`,
		ResumeID:   "thread-1",
		Name:       "op",
		CodexOpts: &codex.RunOpts{
			Sandbox:          codex.SandboxWorkspaceWrite,
			SkipGitRepoCheck: true,
			Ephemeral:        true,
			TempDir:          "/tmp/dbg",
		},
	})

	if opts.Prompt != "hi" || opts.Model != "gpt-6.3-astra" || opts.ResumeSessionID != "thread-1" {
		t.Errorf("shared fields not taken from Request: %+v", opts)
	}
	if opts.OutputSchema != `{"type":"object"}` || opts.Name != "op" {
		t.Errorf("shared fields wrong: %+v", opts)
	}
	if opts.Sandbox != codex.SandboxWorkspaceWrite || !opts.SkipGitRepoCheck || !opts.Ephemeral || opts.TempDir != "/tmp/dbg" {
		t.Errorf("codex-only extras not overlaid: %+v", opts)
	}
}

// The per-call LogWriter is a shared field: it always comes from the Request,
// never from the provider escape hatch.
func TestLogWriterMapping(t *testing.T) {
	var reqW, extraW bytes.Buffer

	c := claudeOpts(Request{Provider: Claude, LogWriter: &reqW, ClaudeOpts: &claude.RunOpts{LogWriter: &extraW}})
	if c.LogWriter != &reqW {
		t.Error("claude: LogWriter not taken from Request")
	}
	x := codexOpts(Request{Provider: Codex, LogWriter: &reqW, CodexOpts: &codex.RunOpts{LogWriter: &extraW}})
	if x.LogWriter != &reqW {
		t.Error("codex: LogWriter not taken from Request")
	}

	if claudeOpts(Request{Provider: Claude}).LogWriter != nil || codexOpts(Request{Provider: Codex}).LogWriter != nil {
		t.Error("an unset Request.LogWriter must stay nil so the process-wide sink is used")
	}
}

// Stderr is a shared field too: it always comes from the Request.
func TestStderrMapping(t *testing.T) {
	var reqW, extraW bytes.Buffer

	c := claudeOpts(Request{Provider: Claude, Stderr: &reqW, ClaudeOpts: &claude.RunOpts{Stderr: &extraW}})
	if c.Stderr != &reqW {
		t.Error("claude: Stderr not taken from Request")
	}
	x := codexOpts(Request{Provider: Codex, Stderr: &reqW, CodexOpts: &codex.RunOpts{Stderr: &extraW}})
	if x.Stderr != &reqW {
		t.Error("codex: Stderr not taken from Request")
	}

	if claudeOpts(Request{Provider: Claude}).Stderr != nil || codexOpts(Request{Provider: Codex}).Stderr != nil {
		t.Error("an unset Request.Stderr must stay nil so os.Stderr is used")
	}
}

// Env is a shared field too: it always comes from the Request.
func TestEnvMapping(t *testing.T) {
	reqEnv := []string{"ANTHROPIC_API_KEY=req"}
	extraEnv := []string{"ANTHROPIC_API_KEY=extra"}

	c := claudeOpts(Request{Provider: Claude, Env: reqEnv, ClaudeOpts: &claude.RunOpts{Env: extraEnv}})
	if len(c.Env) != 1 || c.Env[0] != reqEnv[0] {
		t.Errorf("claude: Env = %v, want %v from Request", c.Env, reqEnv)
	}
	x := codexOpts(Request{Provider: Codex, Env: reqEnv, CodexOpts: &codex.RunOpts{Env: extraEnv}})
	if len(x.Env) != 1 || x.Env[0] != reqEnv[0] {
		t.Errorf("codex: Env = %v, want %v from Request", x.Env, reqEnv)
	}

	if claudeOpts(Request{Provider: Claude}).Env != nil || codexOpts(Request{Provider: Codex}).Env != nil {
		t.Error("an unset Request.Env must stay nil so the CLI inherits the host's environment")
	}
}

// ResumeTotals is a shared field too: it always comes from the Request, and
// only along with a ResumeID.
func TestResumeTotalsMapping(t *testing.T) {
	reqT, extraT := &Totals{CostUSD: 1}, &Totals{CostUSD: 2}

	c := claudeOpts(Request{Provider: Claude, ResumeID: "s", ResumeTotals: reqT, ClaudeOpts: &claude.RunOpts{ResumeTotals: extraT}})
	if c.ResumeTotals != reqT {
		t.Error("claude: ResumeTotals not taken from Request")
	}
	if claudeOpts(Request{Provider: Claude, ResumeTotals: reqT}).ResumeTotals != nil {
		t.Error("ResumeTotals without ResumeID must be ignored")
	}
}

// The Result reports a Claude run's own figures, and the session's totals
// for the next resume.
func TestClaudeResultOwnFigures(t *testing.T) {
	r := claudeResult(&claude.RunResult{
		SessionID:     "s",
		TotalCostUSD:  0.5,
		Usage:         claude.Usage{InputTokens: 30, OutputTokens: 40, CacheReadInputTokens: 50, CacheCreationInputTokens: 60, CacheCreation: claude.CacheCreation{Ephemeral1hInputTokens: 40, Ephemeral5mInputTokens: 20}},
		OwnTotals:     Totals{CostUSD: 0.1, InputTokens: 3, OutputTokens: 4, CacheReadTokens: 5, CacheCreationTokens: 6, CacheCreation1hTokens: 4, CacheCreation5mTokens: 2},
		SessionTotals: Totals{CostUSD: 0.5, InputTokens: 30, OutputTokens: 40, CacheReadTokens: 50, CacheCreationTokens: 60, CacheCreation1hTokens: 40, CacheCreation5mTokens: 20},
	})
	if r.CostUSD != 0.1 || r.InputTokens != 3 || r.OutputTokens != 4 || r.CachedTokens != 5 || r.SessionTotals.CostUSD != 0.5 || r.SessionTotals.OutputTokens != 40 {
		t.Errorf("result = %+v", r)
	}
	if r.CacheCreationTokens != 6 || r.CacheCreation1hTokens != 4 || r.CacheCreation5mTokens != 2 ||
		r.SessionTotals.CacheCreation1hTokens != 40 || r.SessionTotals.CacheCreation5mTokens != 20 {
		t.Errorf("result = %+v", r)
	}
}

// EventHandlerFactory is a shared field too: it always comes from the Request. Funcs
// can't be compared, so each factory's handler answers with its own marker.
func TestEventHandlerFactoryMapping(t *testing.T) {
	marker := func(s string) EventHandlerFactory {
		return func() EventHandler {
			return func(Event) []string { return []string{s} }
		}
	}
	answer := func(h EventHandlerFactory) string { return h()(Event{})[0] }

	c := claudeOpts(Request{Provider: Claude, EventHandlerFactory: marker("req"), ClaudeOpts: &claude.RunOpts{EventHandlerFactory: marker("extra")}})
	if c.EventHandlerFactory == nil || answer(c.EventHandlerFactory) != "req" {
		t.Error("claude: EventHandlerFactory not taken from Request")
	}
	x := codexOpts(Request{Provider: Codex, EventHandlerFactory: marker("req"), CodexOpts: &codex.RunOpts{EventHandlerFactory: marker("extra")}})
	if x.EventHandlerFactory == nil || answer(x.EventHandlerFactory) != "req" {
		t.Error("codex: EventHandlerFactory not taken from Request")
	}

	if claudeOpts(Request{Provider: Claude}).EventHandlerFactory != nil || codexOpts(Request{Provider: Codex}).EventHandlerFactory != nil {
		t.Error("an unset Request.EventHandlerFactory must stay nil so the process-wide handler is used")
	}
}

func TestSetEventHandlerFactory(t *testing.T) {
	t.Cleanup(func() { SetEventHandlerFactory(nil) })

	SetEventHandlerFactory(func() EventHandler { return nil })
	if cliexec.DefaultEventHandlerFactory() == nil {
		t.Error("SetEventHandlerFactory did not set the process-wide handler")
	}
	SetEventHandlerFactory(nil)
	if cliexec.DefaultEventHandlerFactory() != nil {
		t.Error("SetEventHandlerFactory(nil) should clear the process-wide handler")
	}
}

func TestSetLogWriter(t *testing.T) {
	t.Cleanup(func() { SetLogWriter(nil) })

	var buf bytes.Buffer
	SetLogWriter(&buf)
	if cliexec.DefaultLogWriter() != &buf {
		t.Error("SetLogWriter did not set the process-wide sink")
	}
	SetLogWriter(nil)
	if cliexec.DefaultLogWriter() != os.Stderr {
		t.Error("SetLogWriter(nil) should restore os.Stderr")
	}
}

func TestErrInterruptedReExport(t *testing.T) {
	// The public aliases must all be the one sentinel the guard returns, so a
	// consumer's errors.Is matches the wrapped error the runners produce.
	for name, e := range map[string]error{
		"aclio":  ErrInterrupted,
		"claude": claude.ErrInterrupted,
		"codex":  codex.ErrInterrupted,
	} {
		if !errors.Is(e, cliexec.ErrInterrupted) {
			t.Errorf("%s.ErrInterrupted is not the cliexec sentinel", name)
		}
	}
	// Matches across the wrap shape Capture/Stream use.
	wrapped := fmt.Errorf("%w: signal: killed", cliexec.ErrInterrupted)
	if !errors.Is(wrapped, ErrInterrupted) {
		t.Error("errors.Is does not match aclio.ErrInterrupted through a wrap")
	}
}

func TestRunUnknownProvider(t *testing.T) {
	if _, err := Run(Request{Provider: "gemini", Prompt: "hi"}); err == nil {
		t.Error("Run accepted an unknown provider")
	}
	if _, _, err := RunStructured[struct{}](Request{Provider: "gemini"}); err == nil {
		t.Error("RunStructured accepted an unknown provider")
	}
}

// MCP servers are shared fields: they come from the Request, never from
// ClaudeOpts.
func TestClaudeOptsMCPServers(t *testing.T) {
	no := false
	servers := map[string]MCPServer{"gh": {Command: "gh-mcp"}}
	opts := claudeOpts(Request{
		Provider:        Claude,
		MCPServers:      servers,
		StrictMCPConfig: &no,
		ClaudeOpts: &claude.RunOpts{
			MCPServers: map[string]claude.MCPServer{"IGNORED": {Command: "x"}},
		},
	})
	if len(opts.MCPServers) != 1 || opts.MCPServers["gh"].Command != "gh-mcp" {
		t.Errorf("MCPServers = %+v", opts.MCPServers)
	}
	if opts.StrictMCPConfig != &no {
		t.Errorf("StrictMCPConfig = %v", opts.StrictMCPConfig)
	}
}

// The shared MCP servers map to Codex's, every tool enabled; strict is
// --ignore-user-config.
func TestCodexMCPServers(t *testing.T) {
	no, yes := false, true
	servers := map[string]MCPServer{
		"gh":   {Command: "gh-mcp", Args: []string{"-v"}, Env: map[string]string{"GH_TOKEN": "${GH_TOKEN}", "MODE": "ro"}},
		"docs": {Type: "http", URL: "https://docs.example.com/mcp", Headers: map[string]string{"Authorization": "Bearer ${DOCS_TOKEN}", "X-Key": "${DOCS_KEY}", "X-Team": "a"}},
	}
	opts := codexOpts(Request{Provider: Codex, MCPServers: servers})
	want := map[string]codex.MCPServer{
		"gh":   {Command: "gh-mcp", Args: []string{"-v"}, Env: map[string]string{"MODE": "ro"}, EnvVars: []string{"GH_TOKEN"}},
		"docs": {URL: "https://docs.example.com/mcp", Headers: map[string]string{"X-Team": "a"}, EnvHTTPHeaders: map[string]string{"X-Key": "DOCS_KEY"}, BearerTokenEnvVar: "DOCS_TOKEN"},
	}
	if !reflect.DeepEqual(opts.MCPServers, want) || !opts.IgnoreUserConfig {
		t.Errorf("codexOpts = %+v, IgnoreUserConfig %v", opts.MCPServers, opts.IgnoreUserConfig)
	}

	if opts := codexOpts(Request{Provider: Codex, MCPServers: servers, StrictMCPConfig: &no}); opts.IgnoreUserConfig || len(opts.MCPServers) != 2 {
		t.Errorf("StrictMCPConfig false: %+v", opts)
	}
	if opts := codexOpts(Request{Provider: Codex}); opts.IgnoreUserConfig || opts.MCPServers != nil {
		t.Errorf("no servers: %+v", opts)
	}
	if opts := codexOpts(Request{Provider: Codex, StrictMCPConfig: &yes}); !opts.IgnoreUserConfig {
		t.Error("StrictMCPConfig true without servers: no --ignore-user-config")
	}
	if opts := codexOpts(Request{Provider: Codex, CodexOpts: &codex.RunOpts{IgnoreUserConfig: true}}); !opts.IgnoreUserConfig {
		t.Error("CodexOpts.IgnoreUserConfig dropped")
	}

	// CodexOpts.MCPServers replaces the shared ones, even ones Codex can't
	// take, and makes the run strict by default.
	own := map[string]codex.MCPServer{"b": {Command: "b-mcp", EnabledTools: []string{"act"}, ToolTimeoutSec: 900}}
	req := Request{
		Provider:   Codex,
		MCPServers: map[string]MCPServer{"old": {Type: "sse", URL: "https://x"}},
		CodexOpts:  &codex.RunOpts{MCPServers: own},
	}
	if err := checkCodex(req); err != nil {
		t.Errorf("checkCodex = %v", err)
	}
	if opts := codexOpts(req); !reflect.DeepEqual(opts.MCPServers, own) || !opts.IgnoreUserConfig {
		t.Errorf("CodexOpts.MCPServers: %+v", opts)
	}
}

// A stdio server gets Request.Env's keys as env_vars, as it would inherit
// them on Claude, unless its Env sets them literally; an HTTP server and
// CodexOpts.MCPServers get none.
func TestCodexMCPServersRequestEnv(t *testing.T) {
	req := Request{
		Provider: Codex,
		Env:      []string{"A=1", "B=2", "A=3", "C=4", "NOEQUALS", "=x", "\xff=bad"},
		MCPServers: map[string]MCPServer{
			"s":    {Command: "s-mcp", Env: map[string]string{"B": "x", "C": "${C}"}},
			"t":    {Type: "stdio", Command: "t-mcp"},
			"docs": {Type: "http", URL: "https://docs.example.com/mcp"},
		},
	}
	if err := checkCodex(req); err != nil {
		t.Fatalf("checkCodex = %v", err)
	}
	want := map[string]codex.MCPServer{
		"s":    {Command: "s-mcp", Env: map[string]string{"B": "x"}, EnvVars: []string{"A", "C"}},
		"t":    {Command: "t-mcp", EnvVars: []string{"A", "B", "C"}},
		"docs": {URL: "https://docs.example.com/mcp"},
	}
	if got := codexOpts(req).MCPServers; !reflect.DeepEqual(got, want) {
		t.Errorf("MCPServers = %+v, want %+v", got, want)
	}

	own := map[string]codex.MCPServer{"b": {Command: "b-mcp"}}
	req.CodexOpts = &codex.RunOpts{MCPServers: own}
	if got := codexOpts(req).MCPServers; !reflect.DeepEqual(got, map[string]codex.MCPServer{"b": {Command: "b-mcp"}}) {
		t.Errorf("CodexOpts.MCPServers changed: %+v", got)
	}
}

// What Codex can't run as asked fails before any CLI starts: an SSE or
// unknown transport, or a ${VAR} Codex has no way to read.
func TestCodexRejectsUnmappableMCPServers(t *testing.T) {
	for _, s := range []MCPServer{
		{Type: "sse", URL: "https://x/sse"},
		{Type: "ws", URL: "wss://x"},
		{Command: "srv", URL: "https://x"},
		{Type: "http", URL: "https://x", Command: "srv"},
		{Command: "${BIN}"},
		{Command: "srv", Args: []string{"--token=${T}"}},
		{Command: "srv", Env: map[string]string{"TOKEN": "${OTHER}"}},
		{Command: "srv", Env: map[string]string{"T": "${T:-x}"}},
		{Type: "http", URL: "https://${HOST}/mcp"},
		{Type: "http", URL: "https://x", Headers: map[string]string{"X-Key": "key ${K}"}},
		{Type: "http", URL: "https://x", Headers: map[string]string{"X-Auth": "Bearer ${K}"}},
	} {
		req := Request{Provider: Codex, Prompt: "hi", MCPServers: map[string]MCPServer{"s": s}}
		if _, err := Run(req); err == nil {
			t.Errorf("Run accepted %+v", req)
		}
		if _, _, err := RunStructured[map[string]any](req); err == nil {
			t.Errorf("RunStructured accepted %+v", req)
		}
		req.Prompt = ""
		if _, err := StartSession(req); err == nil {
			t.Errorf("StartSession accepted %+v", req)
		}
	}
}
