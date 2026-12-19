// Package codex drives the Codex CLI (`codex exec`) as a subprocess: live
// parsing of the CLI's JSONL event stream with opt-in [codex]-prefixed event
// and usage logging, structured output backed by a JSON schema, session
// resume, and (via internal/cliexec) a ctrl+c guard that keeps the terminal
// responsive while the CLI runs detached in its own session. Like the claude
// package, but against Codex's flags and event shapes rather than Claude
// Code's.
package codex

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/agenticcliorchestra/aclio-go/internal/cliexec"
	"github.com/agenticcliorchestra/aclio-go/stream"
)

// ErrInterrupted is returned (wrapped) by Run when SIGINT/SIGTERM arrives while
// the CLI runs: the detached child is reaped and the call returns rather than
// exiting the process. Branch on it with errors.Is(err, codex.ErrInterrupted).
var ErrInterrupted = cliexec.ErrInterrupted

// SandboxMode selects Codex's sandbox policy for model-generated commands.
type SandboxMode string

const (
	SandboxReadOnly       SandboxMode = "read-only"
	SandboxWorkspaceWrite SandboxMode = "workspace-write"
	SandboxDangerFull     SandboxMode = "danger-full-access"
)

// modelRegex keeps the --model value from smuggling extra CLI flags. Codex
// accepts arbitrary provider model names (o3, gpt-5.5-codex, ...), so this is
// a shape check, not a whitelist.
var modelRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// RunOpts configures one `codex exec` invocation.
type RunOpts struct {
	// Prompt is fed to the CLI via stdin (never argv), so payload-carrying
	// prompts don't hit OS argument-size limits.
	Prompt string `json:"prompt"`
	// Name is the op label in the per-call [codex] [usage] log line, keeping
	// per-workflow usage greppable. Blank defaults to "unnamed".
	Name string `json:"name"`
	// Model is the --model value; empty leaves Codex on its configured default.
	Model string `json:"model"`
	// OutputSchema is a JSON Schema (as a string) constraining the agent's
	// final message; it is written to a temp file for --output-schema.
	OutputSchema string `json:"output_schema"`
	// Sandbox maps to --sandbox, placed before the resume subcommand (which
	// has no --sandbox of its own) so it also applies to a resumed thread;
	// empty leaves Codex on its configured default (on resume, the thread's
	// own).
	Sandbox SandboxMode `json:"sandbox"`
	// ResumeSessionID continues a prior session (`codex exec resume <id>`).
	ResumeSessionID string `json:"resume_session_id"`
	// SkipGitRepoCheck maps to --skip-git-repo-check, needed to run outside a
	// git repository.
	SkipGitRepoCheck bool `json:"skip_git_repo_check"`
	// Ephemeral maps to --ephemeral (don't persist session files to disk).
	// Without a session file, the run's cost can't be worked out: the
	// result's CostUSD is zero and its Usage the stream's (see RunResult).
	Ephemeral bool `json:"ephemeral"`
	// Stream, when true, logs each JSONL event live as a [codex] line. Events
	// are parsed either way; this only controls log verbosity.
	Stream bool `json:"stream"`
	// TempDir, when set, receives per-call debug dumps (settings, prompt,
	// output, error) as {stamp}-{name}-{kind}, stamped so calls never
	// overwrite each other; the output-schema file lands there too. Empty
	// uses an OS temp dir for the schema and disables dumps.
	TempDir string `json:"-"`
	// LogWriter receives this call's [codex] log lines. nil uses the
	// process-wide sink (see aclio.SetLogWriter), so concurrent calls can log
	// to separate writers. A writer shared between concurrent calls must be
	// safe for concurrent use (an *os.File is; a bytes.Buffer is not).
	LogWriter io.Writer `json:"-"`
	// Stderr receives the codex CLI's own stderr (its warnings and errors,
	// not the [codex] log lines). nil means os.Stderr. A writer shared between
	// concurrent calls must be safe for concurrent use.
	Stderr io.Writer `json:"-"`
	// Env holds KEY=VALUE entries added to the codex CLI's environment for
	// this call only, on top of the host's; an entry wins over the host's
	// value for the same key. Use it to give concurrent calls their own API
	// key without changing the process environment. It is never written to
	// the debug dumps.
	Env []string `json:"-"`
	// EventHandlerFactory is called once at the start of this call and
	// returns the handler that sees, and may change, every line logged for it
	// (see the stream package). nil uses the process-wide factory (see
	// aclio.SetEventHandlerFactory); if neither is set, lines are logged as
	// they are.
	EventHandlerFactory stream.HandlerFactory `json:"-"`
}

// Run invokes `codex exec` in absDir and returns the agent's final message
// text alongside a RunResult (thread/session id, the run's own token usage and
// its cost, both from the thread's session file; see RunResult).
//
// If SIGINT/SIGTERM arrives while the CLI runs, Run reaps the detached child
// and returns an error wrapping ErrInterrupted rather than exiting the process;
// branch on it with errors.Is(err, codex.ErrInterrupted).
func Run(absDir string, opts RunOpts) (string, *RunResult, error) {
	stamp := cliexec.DebugStamp()

	schemaPath, cleanup, err := writeSchemaFile(opts, stamp)
	if err != nil {
		debugError(opts.TempDir, stamp, opts.Name, err)
		return "", nil, err
	}
	defer cleanup()

	args, err := buildArgs(opts, schemaPath)
	if err != nil {
		debugError(opts.TempDir, stamp, opts.Name, err)
		return "", nil, err
	}

	logger := cliexec.NewLogger(opts.LogWriter, stream.ProviderCodex, opts.Name, opts.EventHandlerFactory)
	defer cliexec.End(logger)
	logStart(opts, logger)
	debugSettings(opts.TempDir, stamp, opts)
	debugPrompt(opts.TempDir, stamp, opts.Name, opts.Prompt)

	cmd := cliexec.Command(absDir, "codex", args, opts.Stderr, opts.Env)
	// The prompt travels via stdin, not as a positional argument: a single
	// argv element is capped at ~128 KB on Linux (MAX_ARG_STRLEN) and the
	// whole argv+env near ~1 MB elsewhere, and payload-carrying prompts blow
	// past that ("argument list too long"). The `-` positional (see buildArgs)
	// tells `codex exec` to read the prompt from stdin.
	cmd.Stdin = strings.NewReader(opts.Prompt)

	result, err := runStream(cmd, opts.Stream, logger)
	if err != nil {
		debugError(opts.TempDir, stamp, opts.Name, err)
		return "", nil, err
	}

	priceRun(absDir, opts, result)
	logUsage(logger, opts.Name, result)
	cliexec.DebugString(opts.TempDir, stamp+"-"+opts.Name+"-output.txt", result.FinalText)

	return result.FinalText, result, nil
}

// buildArgs assembles the `codex exec` arguments. The prompt is passed
// positionally (after a `--` guard so a prompt starting with `-` isn't parsed
// as a flag); resume routes through the `resume <id>` subcommand.
func buildArgs(opts RunOpts, schemaPath string) ([]string, error) {
	if opts.Model != "" && !modelRegex.MatchString(opts.Model) {
		return nil, errors.New("invalid model: " + opts.Model)
	}
	switch opts.Sandbox {
	case "", SandboxReadOnly, SandboxWorkspaceWrite, SandboxDangerFull:
	default:
		return nil, errors.New("invalid sandbox mode: " + string(opts.Sandbox))
	}

	args := []string{"exec", "--json"}
	if opts.Sandbox != "" {
		// --sandbox is a root option of `codex exec`, not of its `resume`
		// subcommand, so it comes before `resume <id>`; Codex then applies it
		// to the resumed thread too.
		args = append(args, "--sandbox", string(opts.Sandbox))
	}
	if opts.ResumeSessionID != "" {
		args = append(args, "resume", opts.ResumeSessionID)
	}
	if opts.Model != "" {
		args = append(args, "--model", opts.Model)
	}
	if opts.SkipGitRepoCheck {
		args = append(args, "--skip-git-repo-check")
	}
	if opts.Ephemeral {
		args = append(args, "--ephemeral")
	}
	if schemaPath != "" {
		args = append(args, "--output-schema", schemaPath)
	}
	// `-` as the positional prompt tells `codex exec` to read the prompt from
	// stdin (fed by Run); the `--` guard keeps it unambiguously positional.
	args = append(args, "--", "-")
	return args, nil
}

// writeSchemaFile materialises opts.OutputSchema to a file for --output-schema
// (Codex takes a path, not an inline schema), stamp-prefixed like the debug
// dumps so repeated calls into the same TempDir don't overwrite each other.
// Returns an empty path and a no-op cleanup when no schema is set.
func writeSchemaFile(opts RunOpts, stamp string) (path string, cleanup func(), err error) {
	if opts.OutputSchema == "" {
		return "", func() {}, nil
	}
	dir := opts.TempDir
	ephemeral := false
	if dir == "" {
		dir, err = os.MkdirTemp("", "codex-schema-*")
		if err != nil {
			return "", func() {}, fmt.Errorf("creating schema temp dir: %w", err)
		}
		ephemeral = true
	} else if err := os.MkdirAll(dir, 0755); err != nil {
		return "", func() {}, fmt.Errorf("creating schema dir: %w", err)
	}
	path = filepath.Join(dir, stamp+"-"+cliexec.DebugName(opts.Name)+"-schema.json")
	if err := os.WriteFile(path, []byte(opts.OutputSchema), 0644); err != nil {
		if ephemeral {
			_ = os.RemoveAll(dir)
		}
		return "", func() {}, fmt.Errorf("writing output schema: %w", err)
	}
	if ephemeral {
		return path, func() { _ = os.RemoveAll(dir) }, nil
	}
	return path, func() {}, nil
}

// logStart writes one greppable [start] line per call (the logger's prefix is "[codex]" or
// "[codex] [name]"), announcing the spawn. It pairs with the [usage] completion
// line via the shared op name; the prompt size is an early tell for runaway
// payload growth. Emitted only after schema and arg validation, so a start line
// means a process was actually launched. An unset model logs as "default" —
// Codex runs on its configured default.
func logStart(opts RunOpts, logger cliexec.Logger) {
	op := opts.Name
	if op == "" {
		op = "unnamed"
	}
	model := opts.Model
	if model == "" {
		model = "default"
	}
	cliexec.Emit(logger, stream.Event{Kind: stream.KindStart},
		[]string{cliexec.Line(logger, "[start] op=%s model=%s prompt_chars=%d", op, model, len(opts.Prompt))})
}

// logUsage writes one greppable [usage] line per call (the logger's prefix is "[codex]" or
// "[codex] [name]"): the run's own usage and cost (see RunResult), its model
// when the session file names one, and the models LiteLLM has no price for.
func logUsage(logger cliexec.Logger, name string, r *RunResult) {
	if r == nil {
		return
	}
	op := name
	if op == "" {
		op = "unnamed"
	}
	u := r.Usage
	if u.InputTokens == 0 && u.OutputTokens == 0 && u.CachedInputTokens == 0 && u.CacheWriteInputTokens == 0 {
		return
	}
	line := cliexec.Line(logger,
		"[usage] op=%s in=%d out=%d cached=%d cache_write=%d reasoning=%d cost_usd=%.4f",
		op, u.InputTokens, u.OutputTokens, u.CachedInputTokens, u.CacheWriteInputTokens, u.ReasoningOutputTokens, r.CostUSD)
	if r.Model != "" {
		line += " model=" + r.Model
	}
	if len(r.Unpriced) > 0 {
		names := make([]string, len(r.Unpriced))
		for i, m := range r.Unpriced {
			names[i] = cmp.Or(m, "none") // a response naming no model
		}
		line += " unpriced=" + strings.Join(names, ",")
	}
	cliexec.Emit(logger, stream.Event{Kind: stream.KindUsage}, []string{line})
}
