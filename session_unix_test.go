//go:build unix

package aclio

import (
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/agenticcliorchestra/aclio-go/claude"
)

// fakeClaude puts a `claude` first on PATH that answers each user message
// with a result counting its turns, exits after its second turn (simulating a
// crash), and appends its --resume arg to starts.txt each time it starts.
func fakeClaude(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
resume=none
while [ $# -gt 0 ]; do [ "$1" = --resume ] && resume=$2; shift; done
echo "$resume" >> '` + dir + `/starts.txt'
n=0
while IFS= read -r line; do
  case "$line" in *'"type":"user"'*)
    n=$((n+1))
    [ -f '` + dir + `/crashed' ] || { [ $n -eq 2 ] && touch '` + dir + `/crashed' && exit 1; }
    printf '{"type":"result","subtype":"success","session_id":"conv","total_cost_usd":0.0%d,"usage":{"input_tokens":1,"output_tokens":1},"structured_output":{"ok":true}}\n' "$n" ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

type okResp struct {
	OK bool `json:"ok"`
}

// A Claude session reuses one process, and when it dies mid-turn the turn is
// resent once on a new process resuming the conversation.
func TestClaudeSessionResumesAfterCrash(t *testing.T) {
	dir := fakeClaude(t)
	s, err := StartSession(Request{Provider: Claude, Dir: t.TempDir(), LogWriter: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	defer CloseSession(s)

	for i := 0; i < 3; i++ {
		v, res, err := SendStructured[okResp](s, "go")
		if err != nil || !v.OK {
			t.Fatalf("turn %d: v = %+v, err = %v", i+1, v, err)
		}
		if res.CostUSD <= 0 {
			t.Errorf("turn %d: CostUSD = %v, want the turn's own (positive) cost", i+1, res.CostUSD)
		}
	}
	starts, _ := os.ReadFile(filepath.Join(dir, "starts.txt"))
	if got := strings.Fields(string(starts)); len(got) != 2 || got[0] != "none" || got[1] != "conv" {
		t.Errorf("starts = %q, want one fresh start then one resume of conv", got)
	}
	if SessionID(s) != "conv" {
		t.Errorf("SessionID = %q", SessionID(s))
	}
	if err := CloseSession(s); err != nil {
		t.Fatal(err)
	}
	if _, err := Send(s, "go"); err == nil {
		t.Fatal("Send after CloseSession: want error")
	}
}

// fakeForkClaude puts a `claude` first on PATH that appends each start's
// arguments as one line to starts.txt and answers each user message with a
// result from the session id "FORK" — except the crashAt-th user message of a
// process, on which the first `crashes` processes to reach it exit 1
// (simulating a crash) before any result.
func fakeForkClaude(t *testing.T, crashAt, crashes int) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
echo "$*" >> '` + dir + `/starts.txt'
n=0
while IFS= read -r line; do
  case "$line" in *'"type":"user"'*)
    n=$((n+1))
    if [ $n -eq ` + strconv.Itoa(crashAt) + ` ] && [ "$(cat '` + dir + `/crashed' 2>/dev/null | wc -l)" -lt ` + strconv.Itoa(crashes) + ` ]; then
      echo x >> '` + dir + `/crashed'; exit 1
    fi
    printf '{"type":"result","subtype":"success","session_id":"FORK","total_cost_usd":0.0%d,"usage":{"input_tokens":1,"output_tokens":1},"result":"ok"}\n' "$n" ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// forkStarts returns the recorded starts of fakeForkClaude: whether each
// forked, and the session it resumed.
func forkStarts(t *testing.T, dir string) (forks []bool, resumes []string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "starts.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		args := strings.Fields(line)
		fork, resume := false, ""
		for i, a := range args {
			switch {
			case a == "--fork-session":
				fork = true
			case a == "--resume" && i+1 < len(args):
				resume = args[i+1]
			}
		}
		forks = append(forks, fork)
		resumes = append(resumes, resume)
	}
	return forks, resumes
}

// A forked session whose process dies before the fork's first result forks
// the caller's conversation again: it never resumes it without
// --fork-session, which would write the turn into it.
func TestClaudeSessionForkRestartBeforeFirstResult(t *testing.T) {
	dir := fakeForkClaude(t, 1, 1)
	s, err := StartSession(Request{Provider: Claude, Dir: t.TempDir(), LogWriter: io.Discard,
		ResumeID: "ORIG", ClaudeOpts: &claude.RunOpts{ForkSession: true}})
	if err != nil {
		t.Fatal(err)
	}
	defer CloseSession(s)

	if _, err := Send(s, "die"); err != nil {
		t.Fatalf("first turn: %v", err)
	}
	if _, err := Send(s, "go"); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	forks, resumes := forkStarts(t, dir)
	if len(forks) != 2 {
		t.Fatalf("starts: forks = %v, resumes = %q; want 2 starts", forks, resumes)
	}
	for i := range forks {
		if resumes[i] != "ORIG" || !forks[i] {
			t.Errorf("start %d: --resume %q, --fork-session %v; want --resume ORIG --fork-session", i+1, resumes[i], forks[i])
		}
	}
	if got := SessionID(s); got != "FORK" {
		t.Errorf("SessionID = %q, want FORK", got)
	}
}

// A forked session whose process dies after the fork's first result resumes
// the fork, without forking again.
func TestClaudeSessionForkRestartAfterFirstResult(t *testing.T) {
	dir := fakeForkClaude(t, 2, 1)
	s, err := StartSession(Request{Provider: Claude, Dir: t.TempDir(), LogWriter: io.Discard,
		ResumeID: "ORIG", ClaudeOpts: &claude.RunOpts{ForkSession: true}})
	if err != nil {
		t.Fatal(err)
	}
	defer CloseSession(s)

	for i := 0; i < 2; i++ {
		if _, err := Send(s, "go"); err != nil {
			t.Fatalf("turn %d: %v", i+1, err)
		}
	}
	forks, resumes := forkStarts(t, dir)
	if len(forks) != 2 || resumes[0] != "ORIG" || !forks[0] || resumes[1] != "FORK" || forks[1] {
		t.Errorf("starts: forks = %v, resumes = %q; want --resume ORIG --fork-session, then --resume FORK", forks, resumes)
	}
	if got := SessionID(s); got != "FORK" {
		t.Errorf("SessionID = %q, want FORK", got)
	}
}

// A forked session whose first turn fails without a result, its one retry
// dying too, forks the caller's conversation again on the next turn.
func TestClaudeSessionForkNextTurnAfterFailedFirstTurn(t *testing.T) {
	dir := fakeForkClaude(t, 1, 2)
	s, err := StartSession(Request{Provider: Claude, Dir: t.TempDir(), LogWriter: io.Discard,
		ResumeID: "ORIG", ClaudeOpts: &claude.RunOpts{ForkSession: true}})
	if err != nil {
		t.Fatal(err)
	}
	defer CloseSession(s)

	if _, err := Send(s, "die"); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("first turn: err = %v, want ErrSessionEnded", err)
	}
	if got := SessionID(s); got != "ORIG" {
		t.Errorf("SessionID after the failed turn = %q, want ORIG", got)
	}
	if _, err := Send(s, "go"); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	forks, resumes := forkStarts(t, dir)
	if len(forks) != 3 {
		t.Fatalf("starts: forks = %v, resumes = %q; want 3 starts", forks, resumes)
	}
	for i := range forks {
		if resumes[i] != "ORIG" || !forks[i] {
			t.Errorf("start %d: --resume %q, --fork-session %v; want --resume ORIG --fork-session", i+1, resumes[i], forks[i])
		}
	}
	if got := SessionID(s); got != "FORK" {
		t.Errorf("SessionID = %q, want FORK", got)
	}
}

func TestStartSessionChecks(t *testing.T) {
	if _, err := StartSession(Request{Provider: Claude, Prompt: "x"}); err == nil {
		t.Error("Prompt: want error")
	}
	if _, err := StartSession(Request{Provider: "nope"}); err == nil {
		t.Error("provider: want error")
	}
}

// A Claude session resuming one with ResumeTotals reports each turn's own
// cost, also after its process died: the CLI saves a session's totals only on
// a normal exit, so the new process restores the same totals as the first.
func TestClaudeSessionResumeTotals(t *testing.T) {
	fakeClaude(t)
	s, err := StartSession(Request{Provider: Claude, Dir: t.TempDir(), LogWriter: io.Discard,
		ResumeID: "conv", ResumeTotals: &Totals{CostUSD: 0.004}})
	if err != nil {
		t.Fatal(err)
	}
	defer CloseSession(s)

	// The fake reports 0.01 and then dies; the new process reports 0.01, 0.02.
	for i, want := range []float64{0.006, 0.006, 0.01} {
		_, res, err := SendStructured[okResp](s, "go")
		if err != nil {
			t.Fatalf("turn %d: %v", i+1, err)
		}
		if math.Abs(res.CostUSD-want) > 1e-9 {
			t.Errorf("turn %d: CostUSD = %v, want %v", i+1, res.CostUSD, want)
		}
	}
}

// A resumed Run given the session's totals so far reports its own figures,
// and the session's totals for the next resume.
func TestClaudeRunResumeTotals(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\ncat >/dev/null\n" +
		`echo '{"type":"result","session_id":"S","result":"ok","total_cost_usd":0.00543,"usage":{"input_tokens":30,"output_tokens":577,"cache_read_input_tokens":68260}}'` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	prior := Totals{CostUSD: 0.00511, InputTokens: 20, OutputTokens: 573, CacheReadTokens: 37914}
	res, err := Run(Request{Provider: Claude, Dir: t.TempDir(), Prompt: "Reply with just: ok", LogWriter: io.Discard,
		ResumeID: "S", ResumeTotals: &prior})
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(res.CostUSD-0.00032) > 1e-9 || res.InputTokens != 10 || res.OutputTokens != 4 || res.CachedTokens != 30346 {
		t.Errorf("own figures = %+v", res)
	}
	if want := (Totals{CostUSD: 0.00543, InputTokens: 30, OutputTokens: 577, CacheReadTokens: 68260}); res.SessionTotals != want {
		t.Errorf("SessionTotals = %+v, want %+v", res.SessionTotals, want)
	}

	// Without them, the figures are the CLI's: the session's running totals.
	res, err = Run(Request{Provider: Claude, Dir: t.TempDir(), Prompt: "Reply with just: ok", LogWriter: io.Discard, ResumeID: "S"})
	if err != nil {
		t.Fatal(err)
	}
	if res.CostUSD != 0.00543 || res.OutputTokens != 577 || res.SessionTotals.CostUSD != 0.00543 {
		t.Errorf("without ResumeTotals: %+v", res)
	}
}
