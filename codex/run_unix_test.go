//go:build unix

package codex

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeCodex puts an executable named codex first on PATH that discards its
// stdin and prints lines, standing in for the real CLI.
func fakeCodex(t *testing.T, lines ...string) {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "out.jsonl")
	if err := os.WriteFile(out, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncat >/dev/null\ncat '" + out + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// resumedStream is `codex exec resume --json` output for the resumed.jsonl
// fixture's second turn: turn.completed has the thread's running total.
var resumedStream = []string{
	`{"type":"thread.started","thread_id":"` + fixtureThread + `"}`,
	`{"type":"turn.started"}`,
	`{"type":"item.completed","item":{"type":"agent_message","text":"hi"}}`,
	`{"type":"turn.completed","usage":{"input_tokens":55819,"cached_input_tokens":55654,"cache_write_input_tokens":0,"output_tokens":48,"reasoning_output_tokens":0}}`,
}

// A resumed run's result and [usage] line are the run's own, from its
// session file, and priced.
func TestRunPricesFromSessionFile(t *testing.T) {
	fakeCodex(t, resumedStream...)
	home := t.TempDir()
	writeSession(t, filepath.Join(home, "sessions"), "resumed.jsonl", "rollout-2026-12-19T10-00-00-"+fixtureThread+".jsonl")

	var log bytes.Buffer
	text, result, err := Run(t.TempDir(), RunOpts{
		Prompt:          "hi",
		Name:            "w",
		ResumeSessionID: fixtureThread,
		Env:             []string{"CODEX_HOME=" + home},
		LogWriter:       &log,
	})
	if err != nil {
		t.Fatal(err)
	}
	wantUsage := Usage{InputTokens: 13983, CachedInputTokens: 13963, OutputTokens: 5}
	if text != "hi" || result.Usage != wantUsage || !near(result.CostUSD, 0.0059452) || result.Model != "gpt-6.3-astra" {
		t.Errorf("Run = %q, %+v", text, result)
	}
	wantLine := "[codex] [w] [usage] op=w in=13983 out=5 cached=13963 cache_write=0 reasoning=0 cost_usd=0.0059 model=gpt-6.3-astra\n"
	if !strings.Contains(log.String(), wantLine) {
		t.Errorf("log = %q, want a line %q", log.String(), wantLine)
	}
}

// An --ephemeral run has no session file: the stream's usage, no cost.
func TestRunEphemeralKeepsStreamUsage(t *testing.T) {
	fakeCodex(t, resumedStream...)
	home := t.TempDir()
	writeSession(t, filepath.Join(home, "sessions"), "resumed.jsonl", "rollout-2026-12-19T10-00-00-"+fixtureThread+".jsonl")

	var log bytes.Buffer
	_, result, err := Run(t.TempDir(), RunOpts{
		Prompt:    "hi",
		Ephemeral: true,
		Env:       []string{"CODEX_HOME=" + home},
		LogWriter: &log,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Usage != streamTotal || result.CostUSD != 0 || result.Model != "" {
		t.Errorf("result = %+v", result)
	}
	wantLine := "[codex] [usage] op=unnamed in=55819 out=48 cached=55654 cache_write=0 reasoning=0 cost_usd=0.0000\n"
	if !strings.Contains(log.String(), wantLine) {
		t.Errorf("log = %q, want a line %q", log.String(), wantLine)
	}
}

// RunStructured goes through Run, so it is priced too.
func TestRunStructuredPriced(t *testing.T) {
	lines := append([]string(nil), resumedStream...)
	lines[2] = `{"type":"item.completed","item":{"type":"agent_message","text":"{\"ok\":true}"}}`
	fakeCodex(t, lines...)
	home := t.TempDir()
	writeSession(t, filepath.Join(home, "sessions"), "resumed.jsonl", "rollout-2026-12-19T10-00-00-"+fixtureThread+".jsonl")

	v, result, err := RunStructured[struct {
		OK bool `json:"ok"`
	}](t.TempDir(), RunOpts{Prompt: "hi", Env: []string{"CODEX_HOME=" + home}, LogWriter: &bytes.Buffer{}})
	if err != nil {
		t.Fatal(err)
	}
	if !v.OK || !near(result.CostUSD, 0.0059452) || result.Usage.InputTokens != 13983 {
		t.Errorf("RunStructured = %+v, %+v", v, result)
	}
}
