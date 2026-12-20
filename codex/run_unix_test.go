//go:build unix

package codex

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// failedStream is a run Codex refused after starting the thread.
var failedStream = []string{
	`{"type":"thread.started","thread_id":"` + fixtureThread + `"}`,
	`{"type":"turn.started"}`,
	`{"type":"error","message":"Reconnecting... 1/5 (unexpected status 401 Unauthorized)"}`,
	`{"type":"error","message":"unexpected status 401 Unauthorized: Incorrect API key provided"}`,
	`{"type":"turn.failed","error":{"message":"unexpected status 401 Unauthorized: Incorrect API key provided (auth error code: invalid_api_key)"}}`,
}

// A failed run's error has Codex's reason and wraps the exit error, and the
// run comes back as far as it got: its thread, and the usage and cost of what
// ran, from the session file.
func TestRunFailureKeepsReasonAndResult(t *testing.T) {
	fakeCodexExit(t, "2026-12-19T10:00:00Z ERROR codex_api::endpoint::responses_websocket: failed to connect\n", 1, failedStream...)
	home := t.TempDir()
	writeSession(t, filepath.Join(home, "sessions"), "resumed.jsonl", "rollout-2026-12-19T10-00-00-"+fixtureThread+".jsonl")

	var log, stderr bytes.Buffer
	tempDir := t.TempDir()
	_, result, err := Run(t.TempDir(), RunOpts{
		Prompt:    "hi",
		Env:       []string{"CODEX_HOME=" + home},
		LogWriter: &log,
		Stderr:    &stderr,
		TempDir:   tempDir,
	})
	want := "codex: exit status 1: unexpected status 401 Unauthorized: Incorrect API key provided (auth error code: invalid_api_key)"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 1 {
		t.Errorf("errors.As(%v, *exec.ExitError) = false", err)
	}
	if result == nil || result.ThreadID != fixtureThread || result.Usage.InputTokens != 13983 || !near(result.CostUSD, 0.0059452) {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(stderr.String(), "failed to connect") {
		t.Errorf("stderr = %q", stderr.String())
	}
	if !strings.Contains(log.String(), "[codex] [usage]") {
		t.Errorf("log = %q, want a [usage] line", log.String())
	}
	entries, _ := os.ReadDir(tempDir)
	dumped := false
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "-error.txt") {
			data, _ := os.ReadFile(filepath.Join(tempDir, e.Name()))
			dumped = strings.Contains(string(data), "invalid_api_key")
		}
	}
	if !dumped {
		t.Errorf("no error dump with the reason in %v", entries)
	}
}

// A run that fails before any turn starts reports stderr's last line, and
// RunOpts.Stderr still gets everything.
func TestRunFailureNotLoggedIn(t *testing.T) {
	msg := "Error: Not logged in. Run `codex login` or set CODEX_API_KEY."
	fakeCodexExit(t, msg+"\n", 1)

	var stderr bytes.Buffer
	_, result, err := Run(t.TempDir(), RunOpts{Prompt: "hi", Stderr: &stderr, LogWriter: &bytes.Buffer{}})
	if err == nil || err.Error() != "codex: exit status 1: "+msg {
		t.Fatalf("err = %v", err)
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Errorf("errors.As(%v, *exec.ExitError) = false", err)
	}
	if stderr.String() != msg+"\n" {
		t.Errorf("stderr = %q", stderr.String())
	}
	if result == nil || result.ThreadID != "" {
		t.Errorf("result = %+v", result)
	}
}

// RunStructured returns the failed run's result too.
func TestRunStructuredFailureKeepsResult(t *testing.T) {
	fakeCodexExit(t, "", 1, failedStream...)
	_, result, err := RunStructured[struct {
		OK bool `json:"ok"`
	}](t.TempDir(), RunOpts{Prompt: "hi", Ephemeral: true, LogWriter: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "invalid_api_key") {
		t.Fatalf("err = %v", err)
	}
	if result == nil || result.ThreadID != fixtureThread {
		t.Errorf("result = %+v", result)
	}
}

// A resumed run that fails before its own turn starts made no response: the
// session file's last turn is the previous run's, so it gets no usage, no
// cost and no [usage] line.
func TestRunFailedResumeBeforeTurn(t *testing.T) {
	for name, lines := range map[string][]string{
		// The stream never reached turn.started.
		"no turn.started": {`{"type":"thread.started","thread_id":"` + fixtureThread + `"}`},
		// It did, but the session file got no task_started of its own.
		"no task_started": {`{"type":"thread.started","thread_id":"` + fixtureThread + `"}`, `{"type":"turn.started"}`},
	} {
		t.Run(name, func(t *testing.T) {
			fakeCodexExit(t, "Error: stream disconnected\n", 1, lines...)
			home := t.TempDir()
			writeSession(t, filepath.Join(home, "sessions"), "resumed.jsonl", "rollout-2026-12-19T10-00-00-"+fixtureThread+".jsonl")

			var log bytes.Buffer
			_, result, err := Run(t.TempDir(), RunOpts{
				Prompt:          "hi",
				ResumeSessionID: fixtureThread,
				Env:             []string{"CODEX_HOME=" + home},
				LogWriter:       &log,
				Stderr:          &bytes.Buffer{},
			})
			if err == nil || err.Error() != "codex: exit status 1: Error: stream disconnected" {
				t.Fatalf("err = %v", err)
			}
			if result == nil || result.ThreadID != fixtureThread || result.Usage != (Usage{}) || result.CostUSD != 0 || result.Model != "" {
				t.Errorf("result = %+v, want the thread and no usage or cost", result)
			}
			if strings.Contains(log.String(), "[usage]") {
				t.Errorf("log = %q, want no [usage] line", log.String())
			}
		})
	}
}

// A resumed run that fails after its turn started is priced for the
// responses its turn wrote to the session file, not the previous turn's.
func TestRunFailedResumeAfterTurn(t *testing.T) {
	fakeCodexExit(t, "", 1, failedStream...)
	home := t.TempDir()
	session := writeSession(t, filepath.Join(home, "sessions"), "resumed.jsonl", "rollout-2026-12-19T10-00-00-"+fixtureThread+".jsonl")

	// Wrap the fake to append this run's turn to the session file while it
	// runs, as Codex does: a task_started and one response.
	turn := `{"timestamp":"2026-12-19T10:10:00.000Z","ordinal":9,"type":"event_msg","payload":{"type":"task_started","turn_id":"019b3a60-0000-7000-8000-000000000009"}}` + "\n" +
		`{"timestamp":"2026-12-19T10:10:02.000Z","ordinal":10,"type":"token_usage_record","payload":{"thread_id":"` + fixtureThread + `","turn_id":"019b3a60-0000-7000-8000-000000000009","root_turn_id":"019b3a60-0000-7000-8000-000000000009","model":"gpt-6.3-astra","usage":{"input_tokens":20000,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":100,"reasoning_output_tokens":0}}}` + "\n"
	turnFile := filepath.Join(t.TempDir(), "turn.jsonl")
	if err := os.WriteFile(turnFile, []byte(turn), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Dir(lookPath(t, "codex"))
	if err := os.Rename(filepath.Join(bin, "codex"), filepath.Join(bin, "codex-real")); err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\ncat '" + turnFile + "' >> '" + session + "'\nexec '" + filepath.Join(bin, "codex-real") + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}

	var log bytes.Buffer
	_, result, err := Run(t.TempDir(), RunOpts{
		Prompt:          "hi",
		ResumeSessionID: fixtureThread,
		Env:             []string{"CODEX_HOME=" + home},
		LogWriter:       &log,
		Stderr:          &bytes.Buffer{},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid_api_key") {
		t.Fatalf("err = %v", err)
	}
	price, ok := PriceOf("gpt-6.3-astra")
	if !ok {
		t.Fatal("no price for gpt-6.3-astra")
	}
	wantUsage := Usage{InputTokens: 20000, OutputTokens: 100}
	if result == nil || result.Usage != wantUsage || !near(result.CostUSD, Cost(price, wantUsage)) || result.Model != "gpt-6.3-astra" {
		t.Errorf("result = %+v, want usage %+v", result, wantUsage)
	}
	if !strings.Contains(log.String(), "[usage] op=unnamed in=20000 out=100 ") {
		t.Errorf("log = %q, want this turn's [usage] line", log.String())
	}
}

// fakeCodex puts an executable named codex first on PATH that discards its
// stdin and prints lines, standing in for the real CLI.
func fakeCodex(t *testing.T, lines ...string) {
	t.Helper()
	fakeCodexExit(t, "", 0, lines...)
}

// fakeCodexExit is fakeCodex writing stderr to its stderr and exiting with
// code.
func fakeCodexExit(t *testing.T, stderr string, code int, lines ...string) {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "out.jsonl")
	if err := os.WriteFile(out, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	errFile := filepath.Join(dir, "err.txt")
	if err := os.WriteFile(errFile, []byte(stderr), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncat >/dev/null\ncat '" + out + "'\ncat '" + errFile + "' >&2\nexit " + strconv.Itoa(code) + "\n"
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

// A run with MCP servers passes them to the CLI as -c overrides, names them
// on the [start] line and keeps their configurations out of the debug dumps.
func TestRunMCPServers(t *testing.T) {
	fakeCodex(t, resumedStream...)
	// Wrap the fake to record its arguments, one per line.
	bin := filepath.Dir(lookPath(t, "codex"))
	argsFile := filepath.Join(t.TempDir(), "args")
	if err := os.Rename(filepath.Join(bin, "codex"), filepath.Join(bin, "codex-real")); err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsFile + "'\nexec '" + filepath.Join(bin, "codex-real") + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}

	var log bytes.Buffer
	tempDir := t.TempDir()
	_, _, err := Run(t.TempDir(), RunOpts{
		Prompt:           "hi",
		Ephemeral:        true,
		IgnoreUserConfig: true,
		TempDir:          tempDir,
		LogWriter:        &log,
		MCPServers: map[string]MCPServer{
			"gh":   {Command: "gh-mcp", Env: map[string]string{"GH_TOKEN": "s3cret"}},
			"docs": {URL: "https://docs.example.com/mcp", Headers: map[string]string{"Authorization": "Bearer t0ken"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"--ignore-user-config\n",
		"approval_policy=\"never\"\n",
		`mcp_servers.gh.env={"GH_TOKEN" = "s3cret"}` + "\n",
		`mcp_servers.docs.http_headers={"Authorization" = "Bearer t0ken"}` + "\n",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("args = %q, want %q", got, want)
		}
	}
	if !strings.Contains(log.String(), "[codex] [start] op=unnamed model=default prompt_chars=2 mcp_servers=docs,gh\n") {
		t.Errorf("log = %q", log.String())
	}
	if strings.Contains(log.String(), "s3cret") || strings.Contains(log.String(), "t0ken") {
		t.Errorf("log leaks a secret: %q", log.String())
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	settings := false
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(tempDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "s3cret") || strings.Contains(string(data), "t0ken") {
			t.Errorf("%s leaks a secret: %s", e.Name(), data)
		}
		if strings.HasSuffix(e.Name(), "-settings.json") {
			settings = true
			if !strings.Contains(string(data), `"ignore_user_config": true`) {
				t.Errorf("%s = %s", e.Name(), data)
			}
		}
	}
	if !settings {
		t.Errorf("no settings dump in %v", entries)
	}
}

// A run with Config passes it to the CLI as -c overrides, with
// --ignore-user-config, names its keys on the [start] line and keeps its
// values out of the log and the debug dumps.
func TestRunConfig(t *testing.T) {
	fakeCodex(t, resumedStream...)
	bin := filepath.Dir(lookPath(t, "codex"))
	argsFile := filepath.Join(t.TempDir(), "args")
	if err := os.Rename(filepath.Join(bin, "codex"), filepath.Join(bin, "codex-real")); err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsFile + "'\nexec '" + filepath.Join(bin, "codex-real") + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}

	var log bytes.Buffer
	tempDir := t.TempDir()
	_, _, err := Run(t.TempDir(), RunOpts{
		Prompt:           "hi",
		Ephemeral:        true,
		IgnoreUserConfig: true,
		TempDir:          tempDir,
		LogWriter:        &log,
		Config: map[string]string{
			"model_provider":                        `"orchestrator"`,
			"model_providers.orchestrator.base_url": `"http://pr0xy.example/v1"`,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	want := "--ignore-user-config\n-c\nmodel_provider=\"orchestrator\"\n-c\nmodel_providers.orchestrator.base_url=\"http://pr0xy.example/v1\"\n"
	if !strings.Contains(string(got), want) {
		t.Errorf("args = %q, want %q", got, want)
	}
	if !strings.Contains(log.String(), "[codex] [start] op=unnamed model=default prompt_chars=2 config=model_provider,model_providers.orchestrator.base_url\n") {
		t.Errorf("log = %q", log.String())
	}
	if strings.Contains(log.String(), "pr0xy") || strings.Contains(log.String(), `"orchestrator"`) {
		t.Errorf("log leaks a value: %q", log.String())
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("no debug dumps")
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(tempDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "pr0xy") || strings.Contains(string(data), "orchestrator") {
			t.Errorf("%s leaks a value: %s", e.Name(), data)
		}
	}
}

func lookPath(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// fakeCodexEchoSchema puts a fake `codex` on PATH whose final message is the
// base64 of the file it was given as --output-schema, read when it starts, as
// the real CLI reads it.
func fakeCodexEchoSchema(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
cat >/dev/null
schema=
while [ $# -gt 0 ]; do [ "$1" = --output-schema ] && schema="$2"; shift; done
enc=$(base64 < "$schema" | tr -d '\n')
echo '{"type":"thread.started","thread_id":"` + fixtureThread + `"}'
echo '{"type":"turn.started"}'
echo '{"type":"item.completed","item":{"type":"agent_message","text":"'"$enc"'"}}'
echo '{"type":"turn.completed","usage":{"input_tokens":1,"cached_input_tokens":0,"output_tokens":1}}'
`
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Concurrent runs with the same Name into the same TempDir each hand codex
// their own schema, and each leaves its own dumps: none overwrites another's.
func TestRunConcurrentSameNameSchemas(t *testing.T) {
	fakeCodexEchoSchema(t)
	tempDir := t.TempDir()
	home := t.TempDir()
	const n = 20

	type outcome struct {
		text string
		err  error
	}
	got := make([]outcome, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			text, _, err := Run(t.TempDir(), RunOpts{
				Prompt:       fmt.Sprintf("prompt-%d", i),
				Name:         "worker",
				OutputSchema: fmt.Sprintf(`{"type":"object","title":"schema-%d"}`, i),
				Ephemeral:    true,
				TempDir:      tempDir,
				Env:          []string{"CODEX_HOME=" + home},
				LogWriter:    io.Discard,
			})
			got[i] = outcome{text, err}
		}()
	}
	wg.Wait()

	for i, o := range got {
		if o.err != nil {
			t.Errorf("run %d: %v", i, o.err)
			continue
		}
		read, err := base64.StdEncoding.DecodeString(o.text)
		if err != nil {
			t.Errorf("run %d: final message %q not base64: %v", i, o.text, err)
			continue
		}
		if want := fmt.Sprintf(`{"type":"object","title":"schema-%d"}`, i); string(read) != want {
			t.Errorf("run %d sent schema %s, codex read %s", i, want, read)
		}
	}

	// Every run leaves its own settings, prompt, output and schema files.
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	prompts := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		for _, kind := range []string{"-worker-settings.json", "-worker-prompt.md", "-worker-output.txt", "-schema.json"} {
			if strings.HasSuffix(name, kind) {
				kinds[kind]++
			}
		}
		if strings.HasSuffix(name, "-worker-prompt.md") {
			data, err := os.ReadFile(filepath.Join(tempDir, name))
			if err != nil {
				t.Fatal(err)
			}
			prompts[string(data)] = true
		}
	}
	for _, kind := range []string{"-worker-settings.json", "-worker-prompt.md", "-worker-output.txt", "-schema.json"} {
		if kinds[kind] != n {
			t.Errorf("%d files *%s, want %d (one per run)", kinds[kind], kind, n)
		}
	}
	if len(prompts) != n {
		t.Errorf("%d distinct prompt dumps, want %d", len(prompts), n)
	}
}

// A successful run's output dump is named through cliexec.DebugName like the
// call's other dumps, whatever the name: never written into a subdirectory or
// outside TempDir, and "unnamed" for an empty name.
func TestRunOutputDumpName(t *testing.T) {
	for _, c := range []struct{ name, want string }{
		{"Step/One", "step-one"},
		{"../escaped", "---escaped"},
		{"", "unnamed"},
	} {
		t.Run(c.want, func(t *testing.T) {
			fakeCodex(t, resumedStream...)
			tempDir := t.TempDir()
			if _, _, err := Run(t.TempDir(), RunOpts{Prompt: "hi", Name: c.name, Ephemeral: true, TempDir: tempDir, LogWriter: &bytes.Buffer{}}); err != nil {
				t.Fatal(err)
			}
			entries, _ := os.ReadDir(tempDir)
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			var prompt, output string
			for _, n := range names {
				switch {
				case strings.HasSuffix(n, "-"+c.want+"-prompt.md"):
					prompt = n
				case strings.HasSuffix(n, "-"+c.want+"-output.txt"):
					output = n
				}
			}
			if prompt == "" || output == "" || strings.TrimSuffix(prompt, "-prompt.md") != strings.TrimSuffix(output, "-output.txt") {
				t.Fatalf("dumps = %v, want a prompt and an output dump named %q", names, c.want)
			}
			if data, _ := os.ReadFile(filepath.Join(tempDir, output)); string(data) != "hi" {
				t.Errorf("output dump = %q, want %q", data, "hi")
			}
		})
	}
}
