//go:build unix

package aclio

import (
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenticcliorchestra/aclio-go/claude"
)

// fakeSchemaClaude puts a `claude` first on PATH that gives structured_output
// only when started with --json-schema, as the CLI does, and appends
// "<resume> <schema yes|no>" to starts.txt each time it starts. Its
// total_cost_usd grows by 0.01 a turn; like the CLI, it saves the session's
// cost when it exits normally (stdin closed) and restores it on --resume.
func fakeSchemaClaude(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
resume=none
schema=no
while [ $# -gt 0 ]; do
  case "$1" in --resume) resume=$2 ;; --json-schema) schema=yes ;; esac
  shift
done
echo "$resume $schema" >> '` + dir + `/starts.txt'
cost=0
[ "$resume" != none ] && [ -f '` + dir + `/cost' ] && cost=$(cat '` + dir + `/cost')
while IFS= read -r line; do
  case "$line" in *'"type":"user"'*)
    cost=$((cost+1))
    so=
    text='plain answer'
    [ $schema = yes ] && so=',"structured_output":{"ok":true}' && text='{\"ok\":true}'
    printf '{"type":"result","subtype":"success","session_id":"conv","result":"%s","total_cost_usd":0.0%d,"usage":{"input_tokens":1,"output_tokens":1}%s}\n' "$text" "$cost" "$so" ;;
  esac
done
echo "$cost" > '` + dir + `/cost'
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// SendStructured after Send on a Claude session restarts the process with the
// schema, resuming the conversation, and decodes the answer; every turn's cost
// stays its own across the restart, and the schema stays for later turns.
func TestSendStructuredAfterSendClaude(t *testing.T) {
	dir := fakeSchemaClaude(t)
	s, err := StartSession(Request{Provider: Claude, Dir: t.TempDir(), LogWriter: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	defer CloseSession(s)

	turns := []func() (Result, error){
		func() (Result, error) { return Send(s, "hi") },
		func() (Result, error) { return Send(s, "hi again") },
		func() (Result, error) {
			v, res, err := SendStructured[okResp](s, "now structured")
			if err == nil && !v.OK {
				t.Errorf("v = %+v", v)
			}
			return res, err
		},
		func() (Result, error) { return Send(s, "plain again") },
		func() (Result, error) {
			v, res, err := SendStructured[okResp](s, "structured again")
			if err == nil && !v.OK {
				t.Errorf("v = %+v", v)
			}
			return res, err
		},
	}
	for i, turn := range turns {
		res, err := turn()
		if err != nil {
			t.Fatalf("turn %d: %v", i+1, err)
		}
		if math.Abs(res.CostUSD-0.01) > 1e-9 {
			t.Errorf("turn %d: CostUSD = %v, want the turn's own 0.01", i+1, res.CostUSD)
		}
		wantText := "plain answer"
		if i >= 2 { // the schema is fixed from turn 3: the CLI's result is the JSON, Send's too
			wantText = `{"ok":true}`
		}
		if res.Text != wantText || res.SessionID != "conv" {
			t.Errorf("turn %d: %+v", i+1, res)
		}
	}
	if math.Abs(s.last.CostUSD-0.05) > 1e-9 {
		t.Errorf("session totals = %+v, want cost 0.05", *s.last)
	}
	starts, _ := os.ReadFile(filepath.Join(dir, "starts.txt"))
	if got := strings.Split(strings.TrimSpace(string(starts)), "\n"); len(got) != 2 || got[0] != "none no" || got[1] != "conv yes" {
		t.Errorf("starts = %q, want a start without schema, then one resuming conv with it", got)
	}
}

// A Claude result without structured_output is an error, with the run's
// Result beside it, never a zero value.
func TestRunStructuredClaudeNoStructuredOutput(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\ncat >/dev/null\n" +
		`echo '{"type":"result","subtype":"success","session_id":"s1","result":"I could not comply","total_cost_usd":0.01,"usage":{"input_tokens":1,"output_tokens":1}}'` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	v, res, err := RunStructured[okResp](Request{Provider: Claude, Dir: t.TempDir(), Prompt: "x", LogWriter: io.Discard})
	if !errors.Is(err, claude.ErrNoStructuredOutput) || !strings.Contains(err.Error(), "I could not comply") {
		t.Fatalf("err = %v, want ErrNoStructuredOutput with the result text", err)
	}
	if v.OK || res.SessionID != "s1" || res.CostUSD != 0.01 || res.Text != "I could not comply" {
		t.Errorf("v = %+v, res = %+v", v, res)
	}
}

// A Claude session turn without structured_output (the CLI ignored the
// schema) is an error with the turn's Result, and the session carries on.
func TestSendStructuredClaudeNoStructuredOutput(t *testing.T) {
	fakeClaudePlain(t)
	s, err := StartSession(Request{Provider: Claude, Dir: t.TempDir(), LogWriter: io.Discard, JSONSchema: `{"type":"object"}`})
	if err != nil {
		t.Fatal(err)
	}
	defer CloseSession(s)

	v, res, err := SendStructured[okResp](s, "go")
	if !errors.Is(err, claude.ErrNoStructuredOutput) {
		t.Fatalf("err = %v, want ErrNoStructuredOutput", err)
	}
	if v.OK || res.SessionID != "conv" || res.CostUSD != 0.01 {
		t.Errorf("v = %+v, res = %+v", v, res)
	}
	if _, err := Send(s, "go"); err != nil {
		t.Errorf("Send after: %v", err)
	}
}

// fakeClaudePlain puts a `claude` first on PATH that answers every turn in
// plain text, schema or not.
func fakeClaudePlain(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
n=0
while IFS= read -r line; do
  case "$line" in *'"type":"user"'*)
    n=$((n+1))
    printf '{"type":"result","subtype":"success","session_id":"conv","result":"text","total_cost_usd":0.0%d,"usage":{"input_tokens":1,"output_tokens":1}}\n' "$n" ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}
