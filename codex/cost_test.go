package codex

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// The fixtures' thread and turn ids.
const (
	fixtureThread = "019b3a5e-7c1d-7f20-9a4b-3c2d1e0f9a8b"
	fixtureTurn1  = "019b3a5e-7c1e-7000-8000-00000aa9fbc8"
)

// astra is gpt-6.3-astra's LiteLLM prices.
var astra = Price{
	Input: 8e-06, CacheRead: 4e-07, CacheWrite: 1e-05, Output: 4e-05,
	InputAboveTier: 1.6e-05, CacheReadAboveTier: 8e-07, CacheWriteAboveTier: 2e-05, OutputAboveTier: 6e-05,
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-12 }

// One turn of three responses: a response of the turn's subagent (its
// root_turn_id is the turn's) counts; a record of another turn and a line
// that isn't JSON are skipped.
func TestLastTurnOneTurn(t *testing.T) {
	got, err := LastTurn(filepath.Join("testdata", "one_turn.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Response{
		{Model: "gpt-6.3-astra", Usage: Usage{InputTokens: 13865, CachedInputTokens: 11008, OutputTokens: 5}},
		{Model: "gpt-6.3-astra", Usage: Usage{InputTokens: 14000, CachedInputTokens: 13824, CacheWriteInputTokens: 100, OutputTokens: 20, ReasoningOutputTokens: 8}},
		{Model: "gpt-6.3-astra", Usage: Usage{InputTokens: 15000, CachedInputTokens: 14000, OutputTokens: 30, ReasoningOutputTokens: 10}},
	}
	if !slices.Equal(got, want) {
		t.Errorf("LastTurn =\n  %+v\nwant\n  %+v", got, want)
	}
}

// A resumed thread's file has both turns; the run's own is the second.
func TestLastTurnResumed(t *testing.T) {
	got, err := LastTurn(filepath.Join("testdata", "resumed.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Response{{Model: "gpt-6.3-astra", Usage: Usage{InputTokens: 13983, CachedInputTokens: 13963, OutputTokens: 5}}}
	if !slices.Equal(got, want) {
		t.Errorf("LastTurn = %+v, want %+v", got, want)
	}
}

func TestLastTurnMissingFile(t *testing.T) {
	if _, err := LastTurn(filepath.Join(t.TempDir(), "nope.jsonl")); err == nil {
		t.Error("LastTurn of a missing file returned no error")
	}
}

func TestCost(t *testing.T) {
	cases := []struct {
		name  string
		price Price
		usage Usage
		want  float64
	}{
		// The issue's `codex exec "reply hi"`, worked out by hand:
		// 2,857 × 8e-06 + 11,008 × 4e-07 + 5 × 4e-05.
		{"hand-checked", astra, Usage{InputTokens: 13865, CachedInputTokens: 11008, OutputTokens: 5}, 0.0274592},
		// Reasoning is inside the output tokens, not added again.
		{"reasoning", astra, Usage{InputTokens: 100, OutputTokens: 10, ReasoningOutputTokens: 6}, 100*8e-06 + 10*4e-05},
		{"cache writes", astra, Usage{InputTokens: 1000, CachedInputTokens: 200, CacheWriteInputTokens: 300, OutputTokens: 1},
			500*8e-06 + 200*4e-07 + 300*1e-05 + 1*4e-05},
		{"above the tier", astra, Usage{InputTokens: 300_000, CachedInputTokens: 100_000, CacheWriteInputTokens: 50_000, OutputTokens: 1000},
			150_000*1.6e-05 + 100_000*8e-07 + 50_000*2e-05 + 1000*6e-05},
		{"at the tier", astra, Usage{InputTokens: 272_000, OutputTokens: 1}, 272_000*8e-06 + 4e-05},
		{"above the tier without tier prices", Price{Input: 1e-06, CacheRead: 1e-07, Output: 2e-06},
			Usage{InputTokens: 300_000, CachedInputTokens: 100_000, OutputTokens: 10}, 200_000*1e-06 + 100_000*1e-07 + 10*2e-06},
		{"no cache prices", Price{Input: 3e-06, Output: 1.2e-05},
			Usage{InputTokens: 1000, CachedInputTokens: 400, CacheWriteInputTokens: 100, OutputTokens: 10}, 1000*3e-06 + 10*1.2e-05},
		{"cache over input", astra, Usage{InputTokens: 10, CachedInputTokens: 20}, 20 * 4e-07},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Cost(tc.price, tc.usage); !near(got, tc.want) {
				t.Errorf("Cost = %.10f, want %.10f", got, tc.want)
			}
		})
	}
}

func TestPriceOf(t *testing.T) {
	p, ok := PriceOf("gpt-6.3-astra")
	if !ok || p != astra {
		t.Errorf("PriceOf(gpt-6.3-astra) = %+v, %v; want %+v", p, ok, astra)
	}
	if q, ok := PriceOf("openai/gpt-6.3-astra"); !ok || q != p {
		t.Errorf("PriceOf(openai/gpt-6.3-astra) = %+v, %v", q, ok)
	}
	// An alias gets its model's prices.
	if q, ok := PriceOf("gpt-astra-latest"); !ok || q != p {
		t.Errorf("PriceOf(gpt-astra-latest) = %+v, %v", q, ok)
	}
	if _, ok := PriceOf("no-such-model"); ok {
		t.Error("PriceOf(no-such-model) found a price")
	}
	if len(prices()) < 50 {
		t.Errorf("only %d models in prices.json", len(prices()))
	}
}

// Each response is priced at its own model's prices; a model LiteLLM has no
// price for, or a response naming none, is listed once and adds nothing.
func TestPriceResponses(t *testing.T) {
	mini, ok := PriceOf("gpt-4.1-mini")
	if !ok {
		t.Fatal("no price for gpt-4.1-mini")
	}
	a := Usage{InputTokens: 13865, CachedInputTokens: 11008, OutputTokens: 5}
	b := Usage{InputTokens: 2000, CachedInputTokens: 1000, CacheWriteInputTokens: 10, OutputTokens: 50, ReasoningOutputTokens: 20}
	c := Usage{InputTokens: 7, OutputTokens: 3}
	got := PriceResponses([]Response{
		{Model: "gpt-6.3-astra", Usage: a},
		{Model: "mystery-model", Usage: c},
		{Model: "", Usage: c},
		{Model: "mystery-model", Usage: c},
		{Model: "openai/gpt-4.1-mini", Usage: b},
	})
	if want := 0.0274592 + Cost(mini, b); !near(got.CostUSD, want) {
		t.Errorf("CostUSD = %.10f, want %.10f", got.CostUSD, want)
	}
	wantUsage := Usage{InputTokens: 13865 + 2000 + 21, CachedInputTokens: 12008, CacheWriteInputTokens: 10, OutputTokens: 5 + 50 + 9, ReasoningOutputTokens: 20}
	if got.Usage != wantUsage {
		t.Errorf("Usage = %+v, want %+v", got.Usage, wantUsage)
	}
	if got.Model != "openai/gpt-4.1-mini" {
		t.Errorf("Model = %q", got.Model)
	}
	if want := []string{"mystery-model", ""}; !slices.Equal(got.Unpriced, want) {
		t.Errorf("Unpriced = %q, want %q", got.Unpriced, want)
	}
	if empty := PriceResponses(nil); empty.CostUSD != 0 || empty.Unpriced != nil || empty.Model != "" {
		t.Errorf("PriceResponses(nil) = %+v", empty)
	}
}

// writeSession copies the fixture into dir as threadID's session file, the
// way Codex lays them out, and returns its path.
func writeSession(t *testing.T, dir, fixture, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	day := filepath.Join(dir, "2026", "12", "19")
	if err := os.MkdirAll(day, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(day, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSessionFile(t *testing.T) {
	dir := t.TempDir()
	want := writeSession(t, dir, "resumed.jsonl", "rollout-2026-12-19T10-00-00-"+fixtureThread+".jsonl")
	// Neither another thread whose id ends in this one's, nor a compressed
	// file, is the thread's.
	writeSession(t, dir, "one_turn.jsonl", "rollout-2026-12-19T10-00-00-0000-"+fixtureThread+".jsonl")
	writeSession(t, dir, "one_turn.jsonl", "rollout-2026-12-19T11-00-00-"+fixtureThread+".jsonl.zst")

	got, err := SessionFile(dir, fixtureThread)
	if err != nil || got != want {
		t.Errorf("SessionFile = %q, %v; want %q", got, err, want)
	}

	for _, id := range []string{"019b3a5e-0000-7000-8000-000000000000", "", "*", "0*", "../x", "a/b", "[a]", "a?b"} {
		if _, err := SessionFile(dir, id); !errors.Is(err, ErrNoSessionFile) {
			t.Errorf("SessionFile(%q) error = %v, want ErrNoSessionFile", id, err)
		}
	}
}

// A reverted thread's file, rollout-…-<thread>_<rollout>.jsonl, counts, and
// the most recently modified match wins.
func TestSessionFileReverted(t *testing.T) {
	dir := t.TempDir()
	old := writeSession(t, dir, "resumed.jsonl", "rollout-2026-12-19T10-00-00-"+fixtureThread+".jsonl")
	reverted := writeSession(t, dir, "one_turn.jsonl", "rollout-2026-12-19T10-30-00-"+fixtureThread+"_019b3a60-0000-7000-8000-000000000001.jsonl")
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	if got, err := SessionFile(dir, fixtureThread); err != nil || got != reverted {
		t.Errorf("SessionFile = %q, %v; want %q", got, err, reverted)
	}
	if err := os.Chtimes(reverted, past.Add(-time.Hour), past.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, err := SessionFile(dir, fixtureThread); err != nil || got != old {
		t.Errorf("SessionFile = %q, %v; want %q", got, err, old)
	}
}

func TestSessionsDir(t *testing.T) {
	t.Setenv("CODEX_HOME", "/host/codex")
	cases := []struct {
		name string
		env  []string
		want string
	}{
		{"process", nil, filepath.Join("/host/codex", "sessions")},
		{"run's env", []string{"OPENAI_API_KEY=x", "CODEX_HOME=/run/codex"}, filepath.Join("/run/codex", "sessions")},
		{"last entry wins", []string{"CODEX_HOME=/a", "CODEX_HOME=/b"}, filepath.Join("/b", "sessions")},
		{"relative", []string{"CODEX_HOME=rel"}, filepath.Join("rel", "sessions")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := SessionsDir(tc.env); err != nil || got != tc.want {
				t.Errorf("SessionsDir = %q, %v; want %q", got, err, tc.want)
			}
		})
	}

	// An empty CODEX_HOME is unset, as for Codex: ~/.codex.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	want := filepath.Join(home, ".codex", "sessions")
	if got, err := SessionsDir([]string{"CODEX_HOME="}); err != nil || got != want {
		t.Errorf("SessionsDir with an empty CODEX_HOME = %q, %v; want %q", got, err, want)
	}
	t.Setenv("CODEX_HOME", "")
	if got, err := SessionsDir(nil); err != nil || got != want {
		t.Errorf("SessionsDir without CODEX_HOME = %q, %v; want %q", got, err, want)
	}
}

// streamTotal is what the stream's turn.completed reports for the fixture's
// resumed run: the thread's running total.
var streamTotal = Usage{InputTokens: 55819, CachedInputTokens: 55654, OutputTokens: 48}

// priceRun replaces the stream's usage with the last turn's, and prices it.
func TestPriceRun(t *testing.T) {
	home := t.TempDir()
	writeSession(t, filepath.Join(home, "sessions"), "resumed.jsonl", "rollout-2026-12-19T10-00-00-"+fixtureThread+".jsonl")

	result := &RunResult{ThreadID: fixtureThread, Usage: streamTotal}
	priceRun(t.TempDir(), RunOpts{Env: []string{"CODEX_HOME=" + home}}, result, priorTurns{})
	wantUsage := Usage{InputTokens: 13983, CachedInputTokens: 13963, OutputTokens: 5}
	if result.Usage != wantUsage || !near(result.CostUSD, 0.0059452) || result.Model != "gpt-6.3-astra" || result.Unpriced != nil {
		t.Errorf("result = %+v", result)
	}
}

// A relative CODEX_HOME is the run's directory's, as for Codex.
func TestPriceRunRelativeHome(t *testing.T) {
	absDir := t.TempDir()
	writeSession(t, filepath.Join(absDir, "home", "sessions"), "resumed.jsonl", "rollout-2026-12-19T10-00-00-"+fixtureThread+".jsonl")
	result := &RunResult{ThreadID: fixtureThread, Usage: streamTotal}
	priceRun(absDir, RunOpts{Env: []string{"CODEX_HOME=home"}}, result, priorTurns{})
	if result.Usage.InputTokens != 13983 || !near(result.CostUSD, 0.0059452) {
		t.Errorf("result = %+v", result)
	}
}

// A response naming no model is priced as the run's model when it has one.
func TestPriceRunModelFallback(t *testing.T) {
	home := t.TempDir()
	day := filepath.Join(home, "sessions", "2026", "12", "19")
	if err := os.MkdirAll(day, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := `{"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}
{"type":"token_usage_record","payload":{"turn_id":"t1","root_turn_id":"t1","usage":{"input_tokens":13865,"cached_input_tokens":11008,"output_tokens":5}}}
`
	if err := os.WriteFile(filepath.Join(day, "rollout-2026-12-19T10-00-00-"+fixtureThread+".jsonl"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{"CODEX_HOME=" + home}

	result := &RunResult{ThreadID: fixtureThread}
	priceRun(t.TempDir(), RunOpts{Model: "gpt-6.3-astra", Env: env}, result, priorTurns{})
	if !near(result.CostUSD, 0.0274592) || result.Model != "gpt-6.3-astra" || result.Unpriced != nil {
		t.Errorf("with a model: result = %+v", result)
	}

	result = &RunResult{ThreadID: fixtureThread}
	priceRun(t.TempDir(), RunOpts{Env: env}, result, priorTurns{})
	if result.CostUSD != 0 || result.Usage.InputTokens != 13865 || !slices.Equal(result.Unpriced, []string{""}) {
		t.Errorf("without a model: result = %+v", result)
	}
}

// Without a session file to read, the stream's usage stays, and the cost is
// zero: an --ephemeral run, a missing file, a turn without records.
func TestPriceRunLeavesStreamUsage(t *testing.T) {
	home := t.TempDir()
	writeSession(t, filepath.Join(home, "sessions"), "resumed.jsonl", "rollout-2026-12-19T10-00-00-"+fixtureThread+".jsonl")
	emptyTurn := "019b3a5e-0000-7000-8000-00000000e417"
	writeSession(t, filepath.Join(home, "sessions"), "resumed.jsonl", "rollout-2026-12-19T10-00-00-"+emptyTurn+".jsonl")
	path, err := SessionFile(filepath.Join(home, "sessions"), emptyTurn)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t9"}}` + "\n")
	_ = f.Close()

	env := []string{"CODEX_HOME=" + home}
	cases := []struct {
		name   string
		thread string
		opts   RunOpts
	}{
		{"ephemeral", fixtureThread, RunOpts{Ephemeral: true, Env: env}},
		{"no file", "019b3a5e-0000-7000-8000-000000000000", RunOpts{Env: env}},
		{"no thread id", "", RunOpts{Env: env}},
		{"no records in the last turn", emptyTurn, RunOpts{Env: env}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := &RunResult{ThreadID: tc.thread, Usage: streamTotal}
			priceRun(t.TempDir(), tc.opts, result, priorTurns{})
			if result.Usage != streamTotal || result.CostUSD != 0 || result.Model != "" || result.Unpriced != nil {
				t.Errorf("result = %+v", result)
			}
		})
	}
}
