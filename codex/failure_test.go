package codex

import (
	"bytes"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/agenticcliorchestra/aclio-go/internal/cliexec"
)

// badKeyStream is what `codex exec --json` prints for a refused API key
// (codex-cli 0.179.0): retry notices, a WebSocket fallback warning, the final
// error, then turn.failed.
var badKeyStream = []string{
	`{"type":"thread.started","thread_id":"th-key"}`,
	`{"type":"turn.started"}`,
	`{"type":"error","message":"Reconnecting... 1/5 (unexpected status 401 Unauthorized: Incorrect API key provided: sk-bogus*****test.)"}`,
	`{"type":"error","message":"Reconnecting... 2/5 (unexpected status 401 Unauthorized: Incorrect API key provided: sk-bogus*****test.)"}`,
	`{"type":"item.completed","item":{"id":"item_0","type":"error","message":"Falling back from WebSockets to HTTPS transport. unexpected status 401 Unauthorized","severity":"warning"}}`,
	`{"type":"error","message":"Reconnecting... waiting for network"}`,
	`{"type":"error","message":"unexpected status 401 Unauthorized: Incorrect API key provided: sk-bogus*****test., auth error code: invalid_api_key"}`,
	`{"type":"turn.failed","error":{"message":"unexpected status 401 Unauthorized: Incorrect API key provided: sk-bogus*****test. (auth error code: invalid_api_key)"}}`,
}

// schemaStream is the stream for an output schema OpenAI rejects: the API's
// error body is the message.
var schemaStream = []string{
	`{"type":"thread.started","thread_id":"th-schema"}`,
	`{"type":"turn.started"}`,
	`{"type":"error","message":"{\"type\":\"error\",\"error\":{\"message\":\"Invalid schema for response_format 'codex_output_schema': Missing 'note'.\",\"type\":\"invalid_request_error\",\"param\":\"text.format.schema\",\"code\":\"invalid_json_schema\"},\"status\":400}"}`,
	`{"type":"turn.failed","error":{"message":"{\"type\":\"error\",\"error\":{\"message\":\"Invalid schema for response_format 'codex_output_schema': Missing 'note'.\",\"type\":\"invalid_request_error\",\"param\":\"text.format.schema\",\"code\":\"invalid_json_schema\"},\"status\":400}"}}`,
}

func failureOf(lines ...string) (*RunResult, string) {
	var result RunResult
	for _, line := range lines {
		handleStreamLine(line, &result, false, cliexec.Logger{})
	}
	return &result, streamFailure(&result)
}

func TestStreamFailure(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		want  string
	}{
		{"bad key: turn.failed wins over the retries", badKeyStream,
			"unexpected status 401 Unauthorized: Incorrect API key provided: sk-bogus*****test. (auth error code: invalid_api_key)"},
		{"schema: the API error body is unwrapped", schemaStream,
			"invalid_json_schema (400): Invalid schema for response_format 'codex_output_schema': Missing 'note'."},
		{"an error event without turn.failed", []string{
			`{"type":"thread.started","thread_id":"t"}`,
			`{"type":"error","message":"stream disconnected before completion"}`,
			`{"type":"error","message":"Reconnecting... 1/5"}`,
		}, "stream disconnected before completion"},
		{"only retry notices and warnings", []string{
			`{"type":"error","message":"Reconnecting... 1/5"}`,
			`{"type":"item.completed","item":{"type":"error","message":"deprecated flag","severity":"warning"}}`,
		}, ""},
		{"an error item that isn't a warning", []string{
			`{"type":"item.completed","item":{"type":"error","message":"something broke"}}`,
		}, "something broke"},
		{"a run with no error", resumedStream, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, got := failureOf(tc.lines...); got != tc.want {
				t.Errorf("streamFailure = %q, want %q", got, tc.want)
			}
		})
	}
	if got := streamFailure(nil); got != "" {
		t.Errorf("streamFailure(nil) = %q", got)
	}
}

// A failed stream still records its thread.
func TestStreamFailureKeepsThread(t *testing.T) {
	if result, _ := failureOf(badKeyStream...); result.ThreadID != "th-key" {
		t.Errorf("ThreadID = %q", result.ThreadID)
	}
}

func TestUnwrapAPIError(t *testing.T) {
	cases := []struct{ in, want string }{
		{`{"type":"error","error":{"message":"Bad.","code":"invalid_json_schema"},"status":400}`, "invalid_json_schema (400): Bad."},
		{`{"type":"error","error":{"message":"Bad.","code":null}}`, "Bad."},
		{`{"error":{"message":"Bad."},"status":429}`, "(429): Bad."},
		{`{"error":{"message":"Bad.","code":"c"}} (request id: req_1)`, "c: Bad. (request id: req_1)"},
		{`{"error":{"code":"c"}}`, `{"error":{"code":"c"}}`},
		{`{not json`, `{not json`},
		{`plain text`, `plain text`},
	}
	for _, tc := range cases {
		if got := unwrapAPIError(tc.in); got != tc.want {
			t.Errorf("unwrapAPIError(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStderrTail(t *testing.T) {
	var out bytes.Buffer
	tail := &stderrTail{w: &out}
	input := "warming up\n" +
		"2026-12-19T10:00:00.123456Z ERROR codex_api::endpoint::responses_websocket: failed to connect to Responses WebSocket\n" +
		"\x1b[31mfirst\x1b[0m\n\n" +
		"Error: Not logged in. Run `codex login` or set CODEX_API_KEY.\n" +
		"2026-12-19T10:00:01.5Z ERROR codex_api::endpoint::responses_websocket: again\n"
	// Written in odd pieces, as a pipe delivers it.
	for i := 0; i < len(input); i += 7 {
		if _, err := tail.Write([]byte(input[i:min(i+7, len(input))])); err != nil {
			t.Fatal(err)
		}
	}
	if out.String() != input {
		t.Errorf("passed on %q, want %q", out.String(), input)
	}
	want := "first; Error: Not logged in. Run `codex login` or set CODEX_API_KEY."
	if got := stderrFailure(tail); got != want {
		t.Errorf("stderrFailure = %q, want %q", got, want)
	}

	// Only log lines: the last one.
	logs := &stderrTail{w: &bytes.Buffer{}}
	logs.Write([]byte("2026-12-19T10:00:00Z ERROR codex_core: one\n2026-12-19T10:00:01Z ERROR codex_core: two"))
	if got := stderrFailure(logs); got != "2026-12-19T10:00:01Z ERROR codex_core: two" {
		t.Errorf("stderrFailure = %q", got)
	}
	if got := stderrFailure(nil); got != "" {
		t.Errorf("stderrFailure(nil) = %q", got)
	}
}

func TestRunError(t *testing.T) {
	exitErr := exec.Command("sh", "-c", "exit 1").Run()
	result, _ := failureOf(badKeyStream...)
	tail := &stderrTail{w: &bytes.Buffer{}}
	tail.Write([]byte("stderr says something\n"))

	err := runError(exitErr, result, tail)
	want := "codex: exit status 1: unexpected status 401 Unauthorized: Incorrect API key provided: sk-bogus*****test. (auth error code: invalid_api_key)"
	if err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Errorf("errors.As(%v, *exec.ExitError) = false", err)
	}

	// No stream failure: stderr's.
	if err := runError(exitErr, &RunResult{}, tail); err.Error() != "codex: exit status 1: stderr says something" {
		t.Errorf("err = %q", err)
	}
	// No reason at all: the error as it is.
	if err := runError(exitErr, &RunResult{}, &stderrTail{w: &bytes.Buffer{}}); err != exitErr {
		t.Errorf("err = %v, want the exit error itself", err)
	}
	// Interrupted stays interrupted.
	if err := runError(cliexec.ErrInterrupted, result, nil); !errors.Is(err, ErrInterrupted) {
		t.Errorf("errors.Is(%v, ErrInterrupted) = false", err)
	}
	// A long reason is truncated.
	long := &RunResult{turnFailed: strings.Repeat("x", 3*cliexec.MaxText)}
	if err := runError(exitErr, long, nil); len(err.Error()) > cliexec.MaxText+100 {
		t.Errorf("err is %d bytes long", len(err.Error()))
	}
}
