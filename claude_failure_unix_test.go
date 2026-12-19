//go:build unix

package aclio

import (
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// failingClaude puts a `claude` first on PATH that prints an error_max_turns
// result, as Claude Code does when a run hits --max-turns, and exits 1.
func failingClaude(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
cat >/dev/null
printf '%s\n' '{"type":"result","subtype":"error_max_turns","is_error":true,"session_id":"S1","total_cost_usd":0.42,"usage":{"input_tokens":12,"output_tokens":34},"errors":["Reached maximum number of turns (1)"]}'
exit 1
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func checkFailedClaude(t *testing.T, res Result, err error) {
	t.Helper()
	if err == nil || err.Error() != `claude: exit status 1: error_max_turns: ["Reached maximum number of turns (1)"]` {
		t.Errorf("err = %v", err)
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Errorf("errors.As(%v, *exec.ExitError) = false", err)
	}
	if res.Provider != Claude || res.SessionID != "S1" || res.CostUSD != 0.42 ||
		res.InputTokens != 12 || res.OutputTokens != 34 || res.SessionTotals.CostUSD != 0.42 {
		t.Errorf("res = %+v", res)
	}
}

// A failed Claude run returns its Result (session id, usage, cost) beside an
// error carrying the CLI's reason and wrapping the exit error, streamed or not.
func TestRunClaudeFailure(t *testing.T) {
	failingClaude(t)
	for _, streamed := range []bool{false, true} {
		res, err := Run(Request{Provider: Claude, Dir: t.TempDir(), Prompt: "hi", Stream: streamed, LogWriter: io.Discard})
		checkFailedClaude(t, res, err)
	}
}

func TestRunStructuredClaudeFailure(t *testing.T) {
	failingClaude(t)
	_, res, err := RunStructured[okResp](Request{Provider: Claude, Dir: t.TempDir(), Prompt: "hi", LogWriter: io.Discard})
	checkFailedClaude(t, res, err)
}

// A failed Claude session turn returns its Result: its cost is its own, so
// the turns' costs add up to the session's total.
func TestSendClaudeFailure(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
n=0
while IFS= read -r line; do
  case "$line" in *'"type":"user"'*)
    n=$((n+1))
    case "$line" in
      *fail*) printf '{"type":"result","subtype":"error_max_turns","is_error":true,"session_id":"conv","total_cost_usd":0.%d0,"usage":{"input_tokens":1,"output_tokens":1}}\n' "$n" ;;
      *) printf '{"type":"result","subtype":"success","session_id":"conv","total_cost_usd":0.%d0,"usage":{"input_tokens":1,"output_tokens":1},"structured_output":{"ok":true}}\n' "$n" ;;
    esac ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	s, err := StartSession(Request{Provider: Claude, Dir: t.TempDir(), LogWriter: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	defer CloseSession(s)

	var sum float64
	var last Result
	for _, prompt := range []string{"ok", "fail", "ok"} {
		res, err := Send(s, prompt)
		if (err != nil) != (prompt == "fail") {
			t.Fatalf("%s: err = %v", prompt, err)
		}
		if prompt == "fail" && !strings.Contains(err.Error(), "claude turn failed: error_max_turns") {
			t.Errorf("err = %v", err)
		}
		if res.SessionID != "conv" || math.Abs(res.CostUSD-0.10) > 1e-9 {
			t.Errorf("%s: res = %+v, want the turn's own cost 0.10", prompt, res)
		}
		sum += res.CostUSD
		last = res
	}
	if math.Abs(sum-last.SessionTotals.CostUSD) > 1e-9 {
		t.Errorf("turn costs add up to %v, session total %v", sum, last.SessionTotals.CostUSD)
	}
}
