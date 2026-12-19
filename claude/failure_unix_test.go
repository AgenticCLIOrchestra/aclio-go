//go:build unix

package claude

import (
	"bytes"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// failedResult is a result line as Claude Code prints it for a run that hit
// --max-turns, before exiting 1.
const failedResult = `{"type":"result","subtype":"error_max_turns","is_error":true,"num_turns":3,"session_id":"S1","total_cost_usd":0.42,"usage":{"input_tokens":12,"output_tokens":34},"terminal_reason":"max_turns","errors":["Reached maximum number of turns (1)"]}`

// runStream keeps the result line of a CLI that exits non-zero after it.
func TestRunStreamKeepsResultOnFailure(t *testing.T) {
	cmd := writeStream(t, `{"type":"system","subtype":"init"}`, failedResult)
	cmd = exec.Command("sh", "-c", `cat "$1"; exit 1`, "sh", cmd.Args[1])
	res, err := runStream(cmd, discard)
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("err = %v, want the exit error", err)
	}
	if res != failedResult {
		t.Errorf("result blob = %q, want the result line", res)
	}
}

// A run that fails after reporting its result returns it beside an error
// carrying the CLI's reason, in both output modes, and logs its [cache] line.
func TestRunFailureKeepsResult(t *testing.T) {
	for _, streamed := range []bool{false, true} {
		fakeCLIExit(t, "claude", 1, failedResult)
		var log bytes.Buffer
		out, err := Run(t.TempDir(), RunOpts{Prompt: "hi", ModelID: Default, Name: "x", Stream: streamed, LogWriter: &log})
		if err == nil || err.Error() != `claude: exit status 1: error_max_turns: ["Reached maximum number of turns (1)"]` {
			t.Errorf("stream=%v: err = %v", streamed, err)
		}
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Errorf("stream=%v: errors.As(%v, *exec.ExitError) = false", streamed, err)
		}
		if strings.TrimSpace(out) != failedResult {
			t.Errorf("stream=%v: out = %q, want the result line", streamed, out)
		}
		if !strings.Contains(log.String(), "[claude] [x] [cache] op=x in=12 out=34") {
			t.Errorf("stream=%v: no [cache] line: %q", streamed, log.String())
		}
	}
}

// The reason is the result text when the CLI gives no errors, as for an API
// failure reported with subtype success.
func TestRunFailureResultText(t *testing.T) {
	fakeCLIExit(t, "claude", 1, `{"type":"result","subtype":"success","is_error":true,"result":"API Error: 529 overloaded","session_id":"S2","total_cost_usd":0}`)
	_, err := Run(t.TempDir(), RunOpts{Prompt: "hi", ModelID: Default, LogWriter: &bytes.Buffer{}})
	if err == nil || err.Error() != "claude: exit status 1: success: API Error: 529 overloaded" {
		t.Errorf("err = %v", err)
	}
}

// Without a result line, the error is the CLI's own, unchanged.
func TestRunFailureWithoutResult(t *testing.T) {
	fakeCLIExit(t, "claude", 2, `not json`)
	_, err := Run(t.TempDir(), RunOpts{Prompt: "hi", ModelID: Default, LogWriter: &bytes.Buffer{}})
	if err == nil || err.Error() != "exit status 2" {
		t.Errorf("err = %v", err)
	}
}

// RunStructured returns a failed run's result, with its own figures when
// resuming with ResumeTotals.
func TestRunStructuredFailureKeepsResult(t *testing.T) {
	fakeCLIExit(t, "claude", 1, failedResult)
	_, parsed, err := RunStructured[counted](t.TempDir(), RunOpts{
		Prompt:          "hi",
		ModelID:         Default,
		JsonSchema:      `{"type":"object"}`,
		ResumeSessionID: "S1",
		ResumeTotals:    &Totals{CostUSD: 0.40, InputTokens: 2, OutputTokens: 4},
		LogWriter:       &bytes.Buffer{},
	})
	if err == nil || !strings.Contains(err.Error(), "error_max_turns") {
		t.Fatalf("err = %v", err)
	}
	if parsed == nil || parsed.SessionID != "S1" || parsed.Subtype != "error_max_turns" {
		t.Fatalf("parsed = %+v", parsed)
	}
	if d := parsed.TurnCostUSD - 0.02; d > 1e-9 || d < -1e-9 {
		t.Errorf("TurnCostUSD = %v, want 0.02", parsed.TurnCostUSD)
	}
	if parsed.SessionTotals.CostUSD != 0.42 {
		t.Errorf("SessionTotals = %+v", parsed.SessionTotals)
	}
}

// A failed turn returns its result line and RunResult beside the error, and
// its cost is its own: the turns' costs add up to the session's total.
func TestSessionFailedTurnKeepsResult(t *testing.T) {
	fakeSessionCLI(t)
	var log bytes.Buffer
	s := startFake(t, &log)

	var sum float64
	_, parsed, err := SendStructured[counted](s, "go")
	if err != nil {
		t.Fatal(err)
	}
	sum += parsed.TurnCostUSD

	out, err := Send(s, "fail")
	if err == nil || !strings.Contains(err.Error(), "claude turn failed: error_max_turns") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out, `"subtype":"error_max_turns"`) {
		t.Errorf("out = %q, want the failed turn's result line", out)
	}
	_, parsed, err = SendStructured[counted](s, "fail")
	if err == nil || parsed == nil || parsed.SessionID != "s1" {
		t.Fatalf("parsed = %+v, err = %v", parsed, err)
	}
	if d := parsed.TurnCostUSD - 0.01; d > 1e-9 || d < -1e-9 {
		t.Errorf("failed turn: TurnCostUSD = %v, want 0.01", parsed.TurnCostUSD)
	}
	sum += 0.01 + parsed.TurnCostUSD // the Send above, and this one

	_, parsed, err = SendStructured[counted](s, "go")
	if err != nil {
		t.Fatal(err)
	}
	sum += parsed.TurnCostUSD
	if d := sum - parsed.SessionTotals.CostUSD; d > 1e-9 || d < -1e-9 {
		t.Errorf("turn costs add up to %v, session total %v", sum, parsed.SessionTotals.CostUSD)
	}
	if c := strings.Count(log.String(), "[cache]"); c != 4 {
		t.Errorf("%d [cache] lines, want one per turn:\n%s", c, log.String())
	}
}

// An interrupted turn returns its result, for its cost, beside ErrInterrupted.
func TestSessionInterruptKeepsResult(t *testing.T) {
	fakeSessionCLI(t)
	s := startFake(t, &bytes.Buffer{})

	type ret struct {
		parsed *RunResult
		err    error
	}
	done := make(chan ret, 1)
	go func() {
		_, parsed, err := SendStructured[counted](s, "hang")
		done <- ret{parsed, err}
	}()
	time.Sleep(100 * time.Millisecond)
	if err := Interrupt(s); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if !errors.Is(r.err, ErrInterrupted) {
			t.Fatalf("err = %v, want ErrInterrupted", r.err)
		}
		if r.parsed == nil || r.parsed.TurnCostUSD != 0.025 || r.parsed.SessionID != "s1" {
			t.Errorf("parsed = %+v", r.parsed)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("interrupted Send did not return")
	}
}
