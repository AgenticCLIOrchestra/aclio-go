//go:build unix

package claude

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeSessionCLI puts a `claude` first on PATH that speaks a sliver of the
// stream-json protocol: each user message gets an init, an assistant line and
// a result whose structured_output counts the turns and whose total cost
// grows by 0.01 a turn; an interrupt gets a control_response and an aborted
// result; a message containing "die" makes it exit; one containing "fail"
// gets an error_max_turns result costing 0.01 like any turn; one containing
// "ask" makes it send its own control_request first and wait for the reply;
// one containing "bigint" gets a result whose structured_output n is 2^53+1.
// Its argv is
// written to args.txt in the returned dir.
func fakeSessionCLI(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
printf '%s\n' "$@" > '` + dir + `/args.txt'
n=0
while IFS= read -r line; do
  case "$line" in
    *'"control_response"'*) continue ;;
    *'"subtype":"interrupt"'*)
      id=$(printf '%s' "$line" | sed 's/.*"request_id":"\([^"]*\)".*/\1/')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{}}}\n' "$id"
      printf '{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_streaming","session_id":"s1","total_cost_usd":0.025}\n'
      continue ;;
    *'"type":"user"'*)
      case "$line" in *die*) exit 3 ;; esac
      case "$line" in *hang*) continue ;; esac
      case "$line" in *bigint*)
        printf '{"type":"result","subtype":"success","session_id":"s1","structured_output":{"n":9007199254740993}}\n'
        continue ;;
      esac
      case "$line" in *plain*)
        n=$((n+1))
        printf '{"type":"result","subtype":"success","session_id":"s1","result":"just text","total_cost_usd":0.0%d,"usage":{"input_tokens":10,"output_tokens":5}}\n' "$n"
        continue ;;
      esac
      case "$line" in *fail*)
        n=$((n+1))
        printf '{"type":"result","subtype":"error_max_turns","is_error":true,"session_id":"s1","total_cost_usd":0.0%d,"usage":{"input_tokens":1,"output_tokens":1}}\n' "$n"
        continue ;;
      esac
      case "$line" in *ask*)
        printf '{"type":"control_request","request_id":"cli_1","request":{"subtype":"can_use_tool"}}\n'
        IFS= read -r reply
        case "$reply" in *'"request_id":"cli_1"'*) ;; *) exit 4 ;; esac ;;
      esac
      n=$((n+1))
      printf '{"type":"system","subtype":"init"}\n'
      printf '{"type":"assistant","message":{"content":[{"type":"text","text":"turn %d"}]}}\n' "$n"
      printf '{"type":"result","subtype":"success","session_id":"s1","total_cost_usd":0.0%d,"usage":{"input_tokens":10,"output_tokens":5,"cache_creation_input_tokens":30,"cache_creation":{"ephemeral_1h_input_tokens":20,"ephemeral_5m_input_tokens":10}},"structured_output":{"n":%d}}\n' "$n" "$n" ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

type counted struct {
	N int `json:"n"`
}

func startFake(t *testing.T, log *bytes.Buffer) *Session {
	t.Helper()
	s, err := Start(t.TempDir(), RunOpts{ModelID: Default, Name: "sess", LogWriter: log, JsonSchema: `{"type":"object"}`})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Close(s) })
	return s
}

// Turns share one process: the counter in structured_output keeps climbing,
// and each turn reports its own share of the CLI's running cost.
func TestSessionTurnsShareOneProcess(t *testing.T) {
	dir := fakeSessionCLI(t)
	var log bytes.Buffer
	s := startFake(t, &log)

	for want := 1; want <= 3; want++ {
		v, parsed, err := SendStructured[counted](s, "go")
		if err != nil {
			t.Fatalf("turn %d: %v", want, err)
		}
		if v.N != want {
			t.Errorf("turn %d: n = %d", want, v.N)
		}
		if diff := parsed.TurnCostUSD - 0.01; diff > 1e-9 || diff < -1e-9 {
			t.Errorf("turn %d: TurnCostUSD = %v, want 0.01", want, parsed.TurnCostUSD)
		}
	}
	if got := SessionID(s); got != "s1" {
		t.Errorf("SessionID = %q", got)
	}
	if c := strings.Count(log.String(), "[claude] [sess] [start]"); c != 3 {
		t.Errorf("%d [start] lines, want one per turn:\n%s", c, log.String())
	}
	if !strings.Contains(log.String(), "cost_usd=0.0100") {
		t.Errorf("cache line lacks the turn cost:\n%s", log.String())
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args.txt"))
	if !strings.Contains(string(args), "--input-format\nstream-json") || !strings.Contains(string(args), "--output-format\nstream-json") {
		t.Errorf("args = %q", args)
	}
}

// A turn without structured_output is an error for SendStructured, with the
// turn's result and cost beside it; SendResult takes it as it comes.
func TestSessionNoStructuredOutput(t *testing.T) {
	fakeSessionCLI(t)
	s := startFake(t, &bytes.Buffer{})

	v, parsed, err := SendStructured[counted](s, "plain")
	if !errors.Is(err, ErrNoStructuredOutput) || !strings.Contains(err.Error(), "just text") {
		t.Fatalf("err = %v, want ErrNoStructuredOutput with the result text", err)
	}
	if v.N != 0 || parsed == nil || parsed.Result != "just text" || parsed.TurnCostUSD != 0.01 {
		t.Errorf("v = %+v, parsed = %+v", v, parsed)
	}

	parsed, err = SendResult(s, "plain")
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Result != "just text" || parsed.TurnCostUSD < 0.0099 || parsed.TurnCostUSD > 0.0101 || parsed.SessionTotals.CostUSD != 0.02 {
		t.Errorf("parsed = %+v", parsed)
	}
}

// A control_request from the CLI is refused rather than left hanging.
func TestSessionRefusesCLIControlRequests(t *testing.T) {
	fakeSessionCLI(t)
	s := startFake(t, &bytes.Buffer{})
	v, _, err := SendStructured[counted](s, "ask")
	if err != nil || v.N != 1 {
		t.Fatalf("v = %+v, err = %v", v, err)
	}
}

// An integer above 2^53 in a turn's structured_output comes back exactly.
func TestSessionSendStructuredBigInt(t *testing.T) {
	fakeSessionCLI(t)
	s := startFake(t, &bytes.Buffer{})
	v, _, err := SendStructured[struct {
		N int64 `json:"n"`
	}](s, "bigint")
	if err != nil {
		t.Fatal(err)
	}
	if v.N != 9007199254740993 {
		t.Errorf("n = %d, want 9007199254740993", v.N)
	}
}

// Interrupt stops the turn in flight; the session stays usable.
func TestSessionInterrupt(t *testing.T) {
	fakeSessionCLI(t)
	s := startFake(t, &bytes.Buffer{})

	done := make(chan error, 1)
	go func() {
		_, err := Send(s, "hang")
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	if err := Interrupt(s); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrInterrupted) {
			t.Fatalf("err = %v, want ErrInterrupted", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("interrupted Send did not return")
	}

	v, _, err := SendStructured[counted](s, "go")
	if err != nil || v.N != 1 {
		t.Fatalf("after interrupt: v = %+v, err = %v", v, err)
	}
}

// A dead CLI ends the session.
func TestSessionEndsWhenCLIDies(t *testing.T) {
	fakeSessionCLI(t)
	s := startFake(t, &bytes.Buffer{})
	if _, err := Send(s, "die"); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("err = %v, want ErrSessionEnded", err)
	}
	if _, err := Send(s, "go"); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("second err = %v, want ErrSessionEnded", err)
	}
}

// Close is prompt when idle, and harmless twice.
func TestSessionClose(t *testing.T) {
	fakeSessionCLI(t)
	s := startFake(t, &bytes.Buffer{})
	if _, err := Send(s, "go"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := Close(s); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("Close took %s", time.Since(start))
	}
	if err := Close(s); err != nil {
		t.Fatal(err)
	}
}

func TestStartRejectsPrompt(t *testing.T) {
	if _, err := Start(t.TempDir(), RunOpts{Prompt: "hi", ModelID: Default}); err == nil {
		t.Fatal("want error")
	}
}

// A session resuming one with ResumeTotals seeds its totals from them: the
// first turn's cost is its own, and the session's token totals add up the
// turns' usage, which in stream-json input mode covers only the turn.
func TestSessionResumeTotals(t *testing.T) {
	fakeSessionCLI(t)
	var log bytes.Buffer
	s, err := Start(t.TempDir(), RunOpts{
		ModelID:         Default,
		Name:            "sess",
		LogWriter:       &log,
		JsonSchema:      `{"type":"object"}`,
		ResumeSessionID: "s1",
		ResumeTotals:    &Totals{CostUSD: 0.004, InputTokens: 100, OutputTokens: 50, CacheCreationTokens: 300, CacheCreation1hTokens: 200, CacheCreation5mTokens: 100},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Close(s) })

	want := []struct{ own, session Totals }{
		{Totals{CostUSD: 0.006, InputTokens: 10, OutputTokens: 5, CacheCreationTokens: 30, CacheCreation1hTokens: 20, CacheCreation5mTokens: 10}, Totals{CostUSD: 0.01, InputTokens: 110, OutputTokens: 55, CacheCreationTokens: 330, CacheCreation1hTokens: 220, CacheCreation5mTokens: 110}},
		{Totals{CostUSD: 0.01, InputTokens: 10, OutputTokens: 5, CacheCreationTokens: 30, CacheCreation1hTokens: 20, CacheCreation5mTokens: 10}, Totals{CostUSD: 0.02, InputTokens: 120, OutputTokens: 60, CacheCreationTokens: 360, CacheCreation1hTokens: 240, CacheCreation5mTokens: 120}},
	}
	for i, w := range want {
		_, parsed, err := SendStructured[counted](s, "go")
		if err != nil {
			t.Fatalf("turn %d: %v", i+1, err)
		}
		if !sameTotals(parsed.OwnTotals, w.own) || !sameTotals(parsed.SessionTotals, w.session) {
			t.Errorf("turn %d: own = %+v, session = %+v; want %+v, %+v", i+1, parsed.OwnTotals, parsed.SessionTotals, w.own, w.session)
		}
		if parsed.TurnCostUSD != parsed.OwnTotals.CostUSD {
			t.Errorf("turn %d: TurnCostUSD = %v", i+1, parsed.TurnCostUSD)
		}
	}
	if !strings.Contains(log.String(), "in=10 out=5 cache_read=0 cache_write=30 1h=20 5m=10 cost_usd=0.0060 session_in=110 session_out=55 session_cache_read=0 session_cache_write=330 session_1h=220 session_5m=110 session_cost_usd=0.0100\n") {
		t.Errorf("first turn's cache line lacks its own and the session's figures:\n%s", log.String())
	}
}

// A session's MCP config file lives as long as its process: passed with
// --mcp-config before the session's own flags, there between turns, and
// removed by Close.
func TestSessionMCPConfig(t *testing.T) {
	dir := fakeSessionCLI(t)
	s, err := Start(t.TempDir(), RunOpts{
		ModelID:    Default,
		LogWriter:  &bytes.Buffer{},
		MCPServers: map[string]MCPServer{"gh": {Command: "gh-mcp", Env: map[string]string{"GH_TOKEN": "secret-token"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Close(s) })
	if _, err := Send(s, "go"); err != nil {
		t.Fatal(err)
	}

	args, _ := os.ReadFile(filepath.Join(dir, "args.txt"))
	argv := strings.Split(strings.TrimSpace(string(args)), "\n")
	i := slices.Index(argv, "--mcp-config")
	if i < 0 || !slices.Equal(argv[i+2:], []string{"--strict-mcp-config", "--input-format", "stream-json"}) {
		t.Fatalf("argv = %q", argv)
	}
	path := argv[i+1]
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("config file gone while the session is live: %v", err)
	}
	if !strings.Contains(string(data), "secret-token") {
		t.Errorf("config = %s", data)
	}

	if err := Close(s); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("config file still there after Close (stat: %v)", err)
	}
}

// When the CLI dies, its MCP config file goes with it.
func TestSessionMCPConfigRemovedWhenCLIDies(t *testing.T) {
	dir := fakeSessionCLI(t)
	s, err := Start(t.TempDir(), RunOpts{
		ModelID:    Default,
		LogWriter:  &bytes.Buffer{},
		MCPServers: map[string]MCPServer{"gh": {Command: "gh-mcp"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Close(s) })
	if _, err := Send(s, "die"); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("err = %v, want ErrSessionEnded", err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args.txt"))
	argv := strings.Split(strings.TrimSpace(string(args)), "\n")
	i := slices.Index(argv, "--mcp-config")
	if i < 0 {
		t.Fatalf("argv = %q", argv)
	}
	if _, err := os.Stat(argv[i+1]); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("config file still there after the CLI died (stat: %v)", err)
	}
}

// CloseReport says a CLI that exits when stdin closes exited cleanly, and one
// that has to be signalled did not.
func TestCloseReport(t *testing.T) {
	fakeSessionCLI(t)
	s := startFake(t, &bytes.Buffer{})
	if clean, err := CloseReport(s); !clean || err != nil {
		t.Errorf("idle close: clean = %v, err = %v", clean, err)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := closePatience
	closePatience = 100 * time.Millisecond
	defer func() { closePatience = old }()
	s = startFake(t, &bytes.Buffer{})
	if clean, err := CloseReport(s); clean || err != nil {
		t.Errorf("stuck close: clean = %v, err = %v, want not clean (signalled)", clean, err)
	}
}
