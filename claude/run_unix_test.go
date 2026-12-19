//go:build unix

package claude

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/agenticcliorchestra/aclio-go/stream"
)

// fakeCLI puts an executable named name first on PATH that discards its stdin
// and prints lines, standing in for the real CLI.
func fakeCLI(t *testing.T, name string, lines ...string) {
	t.Helper()
	fakeCLIExit(t, name, 0, lines...)
}

// fakeCLIExit is fakeCLI exiting with code once it has printed lines.
func fakeCLIExit(t *testing.T, name string, code int, lines ...string) {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "out.jsonl")
	if err := os.WriteFile(out, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncat >/dev/null\ncat '" + out + "'\nexit " + strconv.Itoa(code) + "\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A run's events arrive start, stream..., usage, end, and End comes last
// even though it is deferred.
func TestRunEventOrder(t *testing.T) {
	fakeCLI(t, "claude",
		`{"type":"system","subtype":"init"}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}]}}`,
		`{"type":"result","session_id":"s1","result":"done","total_cost_usd":0.01,"usage":{"input_tokens":10,"output_tokens":5}}`,
	)
	var kinds []string
	var buf bytes.Buffer
	_, err := Run(t.TempDir(), RunOpts{
		Prompt:    "hi",
		ModelID:   Default,
		Stream:    true,
		LogWriter: &buf,
		EventHandlerFactory: func() stream.Handler {
			return func(e stream.Event) []string {
				k := string(e.Kind)
				if e.Kind == stream.KindStream {
					k += ":" + e.Type
				}
				kinds = append(kinds, k)
				if e.Kind == stream.KindEnd {
					return []string{"end"}
				}
				return e.Lines
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"start", "stream:system", "stream:assistant", "stream:result", "usage", "end"}
	if !reflect.DeepEqual(kinds, want) {
		t.Errorf("kinds = %q, want %q", kinds, want)
	}
	if !strings.HasSuffix(buf.String(), "\nend\n") || !strings.Contains(buf.String(), "[claude] [cache] op=unnamed") {
		t.Errorf("log = %q", buf.String())
	}
}

// Without streaming there are no stream events, but start, usage and end
// still go through the handler.
func TestRunEventsWithoutStream(t *testing.T) {
	fakeCLI(t, "claude",
		`{"type":"result","session_id":"s1","result":"done","usage":{"input_tokens":10,"output_tokens":5}}`,
	)
	var kinds []stream.Kind
	_, err := Run(t.TempDir(), RunOpts{
		Prompt:    "hi",
		ModelID:   Default,
		LogWriter: &bytes.Buffer{},
		EventHandlerFactory: func() stream.Handler {
			return func(e stream.Event) []string {
				kinds = append(kinds, e.Kind)
				return e.Lines
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []stream.Kind{stream.KindStart, stream.KindUsage, stream.KindEnd}; !reflect.DeepEqual(kinds, want) {
		t.Errorf("kinds = %q, want %q", kinds, want)
	}
}

// A resumed run given the session's totals so far logs, and RunStructured
// reports, its own figures, with the session's totals next to them.
func TestRunResumeTotals(t *testing.T) {
	fakeCLI(t, "claude",
		`{"type":"result","session_id":"S","total_cost_usd":0.00543,"usage":{"input_tokens":30,"output_tokens":577,"cache_read_input_tokens":68260,"cache_creation_input_tokens":2700,"cache_creation":{"ephemeral_1h_input_tokens":2050,"ephemeral_5m_input_tokens":650}},"structured_output":{"n":1}}`,
	)
	prior := &Totals{CostUSD: 0.00511, InputTokens: 20, OutputTokens: 573, CacheReadTokens: 37914, CacheCreationTokens: 2600, CacheCreation1hTokens: 2000, CacheCreation5mTokens: 600}
	var log bytes.Buffer
	v, parsed, err := RunStructured[struct {
		N int `json:"n"`
	}](t.TempDir(), RunOpts{
		Prompt:          "hi",
		ModelID:         Default,
		Name:            "again",
		JsonSchema:      `{"type":"object"}`,
		ResumeSessionID: "S",
		ResumeTotals:    prior,
		LogWriter:       &log,
	})
	if err != nil || v.N != 1 {
		t.Fatalf("v = %+v, err = %v", v, err)
	}
	wantOwn := Totals{CostUSD: 0.00032, InputTokens: 10, OutputTokens: 4, CacheReadTokens: 30346, CacheCreationTokens: 100, CacheCreation1hTokens: 50, CacheCreation5mTokens: 50}
	if !sameTotals(parsed.OwnTotals, wantOwn) || !sameTotals(parsed.SessionTotals, reportedTotals(parsed)) {
		t.Errorf("own = %+v, session = %+v", parsed.OwnTotals, parsed.SessionTotals)
	}
	if parsed.TurnCostUSD != parsed.OwnTotals.CostUSD || parsed.TotalCostUSD != 0.00543 || parsed.Usage.OutputTokens != 577 {
		t.Errorf("TurnCostUSD = %v, the CLI's own figures changed: %+v", parsed.TurnCostUSD, parsed)
	}
	want := "[claude] [again] [cache] op=again in=10 out=4 cache_read=30346 cache_write=100 1h=50 5m=50 cost_usd=0.0003 " +
		"session_in=30 session_out=577 session_cache_read=68260 session_cache_write=2700 session_1h=2050 session_5m=650 session_cost_usd=0.0054\n"
	if !strings.HasSuffix(log.String(), want) {
		t.Errorf("log = %q, want it to end with %q", log.String(), want)
	}
}

// Without ResumeSessionID, ResumeTotals is ignored.
func TestRunResumeTotalsNeedResume(t *testing.T) {
	fakeCLI(t, "claude",
		`{"type":"result","session_id":"S","total_cost_usd":0.002,"usage":{"input_tokens":3,"output_tokens":4},"structured_output":{}}`,
	)
	var log bytes.Buffer
	_, parsed, err := RunStructured[map[string]any](t.TempDir(), RunOpts{
		Prompt:       "hi",
		ModelID:      Default,
		JsonSchema:   `{"type":"object"}`,
		ResumeTotals: &Totals{CostUSD: 0.001, OutputTokens: 1},
		LogWriter:    &log,
	})
	if err != nil {
		t.Fatal(err)
	}
	if parsed.OwnTotals != reportedTotals(parsed) || parsed.SessionTotals != parsed.OwnTotals {
		t.Errorf("own = %+v, session = %+v", parsed.OwnTotals, parsed.SessionTotals)
	}
	if !strings.HasSuffix(log.String(), "in=3 out=4 cache_read=0 cache_write=0 1h=0 5m=0 cost_usd=0.0020\n") {
		t.Errorf("log = %q", log.String())
	}
}

// fakeMCPCLI puts a `claude` first on PATH that writes its argv to args.txt in
// the returned dir and copies the --mcp-config file there as mcp.json, with
// its mode in mode.txt, then prints a result.
func fakeMCPCLI(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
printf '%s\n' "$@" > '` + dir + `/args.txt'
prev=
for a in "$@"; do
  if [ "$prev" = --mcp-config ]; then
    cp "$a" '` + dir + `/mcp.json'
    stat -c %a "$a" 2>/dev/null > '` + dir + `/mode.txt' || stat -f %Lp "$a" > '` + dir + `/mode.txt'
  fi
  prev=$a
done
cat >/dev/null
printf '{"type":"result","session_id":"s1","result":"done","usage":{"input_tokens":1,"output_tokens":1}}\n'
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// A run with MCPServers hands the CLI a 0600 config file holding them, with
// --strict-mcp-config, removes the file afterwards, and keeps the servers'
// secrets out of the log and the debug dumps.
func TestRunMCPServers(t *testing.T) {
	dir := fakeMCPCLI(t)
	dumps := t.TempDir()
	var log bytes.Buffer
	_, err := Run(t.TempDir(), RunOpts{
		Prompt:       "hi",
		ModelID:      Default,
		Name:         "mcp",
		AllowedTools: []string{"mcp__gh__*"},
		MCPServers: map[string]MCPServer{
			"gh": {Command: "gh-mcp", Env: map[string]string{"GH_TOKEN": "secret-token"}},
		},
		TempDir:   dumps,
		LogWriter: &log,
	})
	if err != nil {
		t.Fatal(err)
	}

	args, err := os.ReadFile(filepath.Join(dir, "args.txt"))
	if err != nil {
		t.Fatal(err)
	}
	argv := strings.Split(strings.TrimSpace(string(args)), "\n")
	i := slices.Index(argv, "--mcp-config")
	if i < 0 || i != len(argv)-3 || argv[len(argv)-1] != "--strict-mcp-config" {
		t.Fatalf("argv = %q, want it to end with --mcp-config <file> --strict-mcp-config", argv)
	}
	path := argv[i+1]
	if strings.HasPrefix(path, dumps) {
		t.Errorf("config file %s is in the debug dir", path)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("config file %s still there after Run (stat: %v)", path, err)
	}
	if mode, _ := os.ReadFile(filepath.Join(dir, "mode.txt")); strings.TrimSpace(string(mode)) != "600" {
		t.Errorf("config file mode = %q, want 600", mode)
	}
	want := `{"mcpServers":{"gh":{"command":"gh-mcp","env":{"GH_TOKEN":"secret-token"}}}}`
	if got, _ := os.ReadFile(filepath.Join(dir, "mcp.json")); string(got) != want {
		t.Errorf("config = %s, want %s", got, want)
	}

	if strings.Contains(log.String(), "secret-token") || !strings.Contains(log.String(), "mcp_servers=gh") {
		t.Errorf("log = %q", log.String())
	}
	entries, err := os.ReadDir(dumps)
	if err != nil || len(entries) == 0 {
		t.Fatalf("no debug dumps (err %v)", err)
	}
	for _, e := range entries {
		data, _ := os.ReadFile(filepath.Join(dumps, e.Name()))
		if strings.Contains(string(data), "secret-token") || strings.Contains(string(data), "gh-mcp") {
			t.Errorf("debug dump %s leaked the MCP config: %s", e.Name(), data)
		}
	}
}

// A bad server name fails the run before the CLI is spawned.
func TestRunRejectsBadMCPServerName(t *testing.T) {
	dir := fakeMCPCLI(t)
	_, err := Run(t.TempDir(), RunOpts{
		Prompt:     "hi",
		ModelID:    Default,
		LogWriter:  &bytes.Buffer{},
		MCPServers: map[string]MCPServer{"--strict-mcp-config": {Command: "x"}},
	})
	if err == nil {
		t.Fatal("Run accepted a bad MCP server name")
	}
	if _, err := os.Stat(filepath.Join(dir, "args.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the CLI was spawned (stat: %v)", err)
	}
}
