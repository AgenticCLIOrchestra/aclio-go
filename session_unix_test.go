//go:build unix

package aclio

import (
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
