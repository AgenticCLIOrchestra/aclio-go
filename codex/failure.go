package codex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/agenticcliorchestra/aclio-go/internal/cliexec"
)

// isRetryNotice reports whether an error event's message is one of Codex's
// retry notices ("Reconnecting... 2/5 (…)", "Reconnecting... waiting for
// network"): Codex goes on after them, so they aren't why a run failed. The
// JSONL error event has no will_retry flag, so the prefix is all there is.
func isRetryNotice(message string) bool {
	return strings.HasPrefix(strings.TrimSpace(message), "Reconnecting...")
}

// streamFailure is the reason for a failed run that Codex gave in the stream,
// or "" when it gave none: turn.failed's message, which is Codex's last word;
// otherwise the last error event's that isn't a retry notice. Error items are
// only warnings and notices (a model reroute, say), never a failure. A message
// that is itself an API error body is unwrapped (see unwrapAPIError).
func streamFailure(r *RunResult) string {
	if r == nil {
		return ""
	}
	for _, m := range []string{r.turnFailed, r.streamError} {
		if m = strings.TrimSpace(m); m != "" {
			return unwrapAPIError(m)
		}
	}
	return ""
}

// apiError is an OpenAI API error body, which Codex passes on as an error
// message as it is: {"type":"error","error":{"message":…,"code":…},"status":…}.
type apiError struct {
	Error *struct {
		Message string          `json:"message"`
		Code    json.RawMessage `json:"code"`
	} `json:"error"`
	Status json.RawMessage `json:"status"`
}

// unwrapAPIError turns a message that starts with an API error body into
// "<code> (<status>): <message>", code and status when present, followed by
// whatever came after the body (Codex appends " (<details>)" to a message
// that has details). Any other message is returned as it is.
func unwrapAPIError(message string) string {
	if !strings.HasPrefix(message, "{") {
		return message
	}
	dec := json.NewDecoder(strings.NewReader(message))
	var body apiError
	if err := dec.Decode(&body); err != nil || body.Error == nil || strings.TrimSpace(body.Error.Message) == "" {
		return message
	}
	var prefix []string
	if code := jsonScalar(body.Error.Code); code != "" {
		prefix = append(prefix, code)
	}
	if status := jsonScalar(body.Status); status != "" {
		prefix = append(prefix, "("+status+")")
	}
	out := strings.TrimSpace(body.Error.Message)
	if len(prefix) > 0 {
		out = strings.Join(prefix, " ") + ": " + out
	}
	if tail := strings.TrimSpace(message[dec.InputOffset():]); tail != "" {
		out += " " + tail
	}
	return out
}

// jsonScalar renders a JSON string or number as text, and anything else
// (null, absent, an object) as "".
func jsonScalar(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		return n.String()
	}
	return ""
}

// stderrTail passes everything written to it on to w, and keeps the CLI's
// last non-empty stderr lines, for the error of a run that failed before
// reporting anything in the stream ("Error: Not logged in. …"). Codex's own
// log lines ("<timestamp> ERROR codex_…") are kept apart, and used only when
// there is nothing else. exec.Cmd writes to it from a single goroutine and
// Wait returns only once that is done, so it needs no lock.
type stderrTail struct {
	w       io.Writer
	partial []byte
	lines   []string // the last tailLines non-log lines
	lastLog string   // the last log line
}

// tailLines is how many of stderr's last lines a failed run's error keeps;
// maxTailLine caps the bytes held for one line.
const (
	tailLines   = 2
	maxTailLine = 4096
)

func (t *stderrTail) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	rest := p
	for {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			break
		}
		t.addLine(append(t.partial, rest[:i]...))
		t.partial = t.partial[:0]
		rest = rest[i+1:]
	}
	if room := maxTailLine - len(t.partial); room > 0 {
		t.partial = append(t.partial, rest[:min(len(rest), room)]...)
	}
	return n, err
}

func (t *stderrTail) addLine(b []byte) {
	line := strings.TrimSpace(ansiEscape.ReplaceAllString(cliexec.Truncate(string(b), maxTailLine), ""))
	switch {
	case line == "":
	case isCodexLogLine(line):
		t.lastLog = line
	default:
		t.lines = append(t.lines, line)
		if len(t.lines) > tailLines {
			t.lines = t.lines[len(t.lines)-tailLines:]
		}
	}
}

// stderrFailure is the reason for a failed run that the CLI's stderr gives:
// its last non-log lines, joined with "; ", else its last log line, else "".
func stderrFailure(t *stderrTail) string {
	if t == nil {
		return ""
	}
	if len(t.partial) > 0 {
		t.addLine(t.partial)
		t.partial = nil
	}
	if len(t.lines) > 0 {
		return strings.Join(t.lines, "; ")
	}
	return t.lastLog
}

// ansiEscape matches a terminal escape sequence (colours, mostly).
var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// isCodexLogLine reports whether line is one of Codex's tracing log lines:
// "<timestamp> <LEVEL> <target>: <message>", e.g.
// "2026-12-19T10:00:00.123456Z ERROR codex_api::endpoint::responses_websocket: …".
func isCodexLogLine(line string) bool {
	fields := strings.Fields(line)
	if len(fields) < 3 || fields[0] == "" || fields[0][0] < '0' || fields[0][0] > '9' || !strings.Contains(fields[0], ":") {
		return false
	}
	switch fields[1] {
	case "TRACE", "DEBUG", "INFO", "WARN", "ERROR":
		return true
	}
	return false
}

// runError adds the reason a failed run gave to its error: the stream's
// failure, else stderr's, truncated to cliexec.MaxText, as
// "codex: <err>: <reason>". err stays wrapped, so errors.As finds the
// *exec.ExitError and errors.Is ErrInterrupted. Without a reason, err is
// returned as it is.
func runError(err error, result *RunResult, tail *stderrTail) error {
	reason := streamFailure(result)
	if reason == "" {
		reason = stderrFailure(tail)
	}
	if reason == "" {
		return err
	}
	return fmt.Errorf("codex: %w: %s", err, cliexec.Truncate(reason, cliexec.MaxText))
}
