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
	"regexp"
	"strings"
	"unicode"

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
// accepts arbitrary provider model names (o3, gpt-6.3-astra, ...), so this is
// a shape check, not a whitelist: the Model constants are a convenience.
var modelRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// RunOpts configures one `codex exec` invocation.
type RunOpts struct {
	// Prompt is fed to the CLI via stdin (never argv), so payload-carrying
	// prompts don't hit OS argument-size limits.
	Prompt string `json:"prompt"`
	// Name is the op label in the per-call [codex] [usage] log line, keeping
	// per-workflow usage greppable. Blank defaults to "unnamed".
	Name string `json:"name"`
	// Model is the --model value: one of the Model constants or any other
	// model name Codex accepts. Empty (Default) leaves Codex on its
	// configured default.
	Model Model `json:"model"`
	// OutputSchema is a JSON Schema (as a string) constraining the agent's
	// final message; it is written as given to a temp file for
	// --output-schema. Codex sends it to OpenAI as a strict structured output,
	// so it must follow the strict rules: see jsonschema.DialectOpenAIStrict
	// and jsonschema.CheckStrict.
	OutputSchema string `json:"output_schema"`
	// Sandbox maps to -s/--sandbox (on a resume, which has no such flag, to
	// -c sandbox_mode="<mode>"); empty leaves Codex on its configured default.
	Sandbox SandboxMode `json:"sandbox"`
	// ResumeSessionID continues a prior session (`codex exec resume <id>`).
	// Codex takes a thread id (as RunResult.ThreadID reports it) or a thread
	// name there. A value starting with a dash (Codex would parse a flag such
	// as --last) or containing a control character is an error before the CLI
	// starts.
	ResumeSessionID string `json:"resume_session_id"`
	// SkipGitRepoCheck maps to --skip-git-repo-check, needed to run outside a
	// git repository.
	SkipGitRepoCheck bool `json:"skip_git_repo_check"`
	// Ephemeral maps to --ephemeral (don't persist session files to disk).
	// Without a session file, the run's cost can't be worked out: the
	// result's CostUSD is zero and its Usage the stream's (see RunResult).
	Ephemeral bool `json:"ephemeral"`
	// IgnoreUserConfig maps to --ignore-user-config: Codex doesn't load
	// $CODEX_HOME/config.toml (the login still comes from CODEX_HOME), so none
	// of the user's own MCP servers start, but neither do the user's default
	// model, reasoning effort, profiles and other settings apply. A project's
	// .codex/config.toml and the system config are still loaded. Give such a
	// run the settings it needs from config.toml through Config.
	IgnoreUserConfig bool `json:"ignore_user_config"`
	// Config holds Codex configuration overrides: a key, the dotted path of a
	// config.toml setting (model_provider, model_providers.<id>.base_url,
	// sandbox_workspace_write.network_access), to its value written as TOML
	// ("http://openai-proxy/v1" with its quotes, 0, true). Each goes on the
	// command line as -c <key>=<value>, sorted by key, on a new run and a
	// resume alike, before the MCP servers' overrides. Unlike
	// $CODEX_HOME/config.toml, they apply with IgnoreUserConfig too, so this
	// is how such a run gets a custom model provider or any other setting
	// without a field of its own. Keys hold letters, digits, _ and -, joined
	// by dots; values are non-empty valid UTF-8 without a newline or NUL; a
	// key under what RunOpts sets itself (sandbox_mode, approval_policy,
	// mcp_servers, model) is an error, as is any other bad entry, before the
	// CLI starts. Codex itself rejects a key it doesn't know at startup. The
	// values are visible in the process list, but never logged (the [start]
	// line lists the keys only) nor written to the debug dumps.
	Config map[string]string `json:"-"`
	// MCPServers maps a server name to its configuration: the MCP servers the
	// agent may use during this run, calling their tools as
	// mcp__<name>__<tool>. `codex exec` has no MCP flag, so they go on the
	// command line as -c mcp_servers.<name>.<key>=<TOML> overrides, visible in
	// the process list; each server's tools are approved up front
	// (default_tools_approval_mode="approve"), and with any server the whole
	// run gets -c approval_policy="never", since `codex exec` can't ask and
	// would cancel a call needing approval. Names may hold letters, digits, _
	// and -, starting with a letter or digit. They are never logged (the
	// [start] line lists their names only) nor written to the debug dumps.
	MCPServers map[string]MCPServer `json:"-"`
	// Stream, when true, logs each JSONL event live as a [codex] line. Events
	// are parsed either way; this only controls log verbosity.
	Stream bool `json:"stream"`
	// TempDir, when set, receives per-call debug dumps (settings, prompt,
	// output, error) as {stamp}-{name}-{kind}, the stamp unique per call
	// (time, pid and counter; see cliexec.DebugStamp) so calls never
	// overwrite each other, even with the same name in the same millisecond;
	// the output-schema file lands there too, as
	// {stamp}-{name}-{random}-schema.json, created exclusively. Empty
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
//
// When the CLI fails, the error carries the reason Codex gave: turn.failed's
// message, else the last error event's that isn't a retry notice, else the
// last lines of its stderr (e.g. "Not logged in"), as
// "codex: exit status 1: <reason>", with the exit error wrapped for
// errors.As. The RunResult then comes back with the error, filled in as far
// as the run got (thread id, and the usage and cost of what ran: none for a
// resumed run that failed before its own turn started); it is nil
// only for an error before the CLI is spawned (an invalid model, say).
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
	// Keep stderr's last lines for the error of a run that fails before
	// reporting anything in the stream, passing everything on as before.
	tail := &stderrTail{w: cmd.Stderr}
	cmd.Stderr = tail
	// The prompt travels via stdin, not as a positional argument: a single
	// argv element is capped at ~128 KB on Linux (MAX_ARG_STRLEN) and the
	// whole argv+env near ~1 MB elsewhere, and payload-carrying prompts blow
	// past that ("argument list too long"). The `-` positional (see buildArgs)
	// tells `codex exec` to read the prompt from stdin.
	cmd.Stdin = strings.NewReader(opts.Prompt)

	// A resumed thread's session file already holds the earlier runs' turns:
	// note its size, so a failed run is only priced for a turn of its own.
	prior := statPrior(absDir, opts)

	result, err := runStream(cmd, opts.Stream, logger)
	if err != nil {
		// Report the run as far as it got: its thread, and the usage and cost
		// of the responses that ran, from the session file. A resumed run that
		// never reached turn.started, or whose session file has no turn after
		// those it held before, made no response of its own: the file's last
		// turn is the previous run's, so the run is priced at nothing.
		err = runError(err, result, tail)
		debugError(opts.TempDir, stamp, opts.Name, err)
		if opts.ResumeSessionID == "" || result.turnStarted {
			priceRun(absDir, opts, result, prior)
		}
		if result.ThreadID != "" {
			logUsage(logger, opts.Name, result)
		}
		return result.FinalText, result, err
	}

	priceRun(absDir, opts, result, priorFile{})
	logUsage(logger, opts.Name, result)
	debugOutput(opts.TempDir, stamp, opts.Name, result.FinalText)

	return result.FinalText, result, nil
}

// validResumeID reports whether id is safe as `resume`'s positional, which
// Codex reads as a thread id or a thread name: it must not start with a dash
// (it would be parsed as a flag) or contain a control character.
func validResumeID(id string) bool {
	return !strings.HasPrefix(id, "-") && !strings.ContainsFunc(id, unicode.IsControl)
}

// buildArgs assembles the `codex exec` arguments. The prompt is passed
// positionally (after a `--` guard so a prompt starting with `-` isn't parsed
// as a flag); resume routes through the `resume <id>` subcommand.
func buildArgs(opts RunOpts, schemaPath string) ([]string, error) {
	if opts.Model != "" && !modelRegex.MatchString(string(opts.Model)) {
		return nil, errors.New("invalid model: " + string(opts.Model))
	}
	switch opts.Sandbox {
	case "", SandboxReadOnly, SandboxWorkspaceWrite, SandboxDangerFull:
	default:
		return nil, errors.New("invalid sandbox mode: " + string(opts.Sandbox))
	}
	// The id sits in `resume`'s positional: one starting with `-` would be
	// parsed as a flag (--last resumes another session; a global flag such
	// as --dangerously-bypass-approvals-and-sandbox applies to the run).
	if opts.ResumeSessionID != "" && !validResumeID(opts.ResumeSessionID) {
		return nil, fmt.Errorf("invalid resume session id: %q", opts.ResumeSessionID)
	}

	args := []string{"exec", "--json"}
	if opts.ResumeSessionID != "" {
		args = append(args, "resume", opts.ResumeSessionID)
	}
	if opts.Model != "" {
		args = append(args, "--model", string(opts.Model))
	}
	if opts.Sandbox != "" {
		if opts.ResumeSessionID != "" {
			// `codex exec resume` has no --sandbox flag, but takes the
			// global -c/--config override Codex expresses it as.
			args = append(args, "-c", `sandbox_mode="`+string(opts.Sandbox)+`"`)
		} else {
			args = append(args, "--sandbox", string(opts.Sandbox))
		}
	}
	if opts.SkipGitRepoCheck {
		args = append(args, "--skip-git-repo-check")
	}
	if opts.Ephemeral {
		args = append(args, "--ephemeral")
	}
	if opts.IgnoreUserConfig {
		args = append(args, "--ignore-user-config")
	}
	config, err := configArgs(opts.Config)
	if err != nil {
		return nil, err
	}
	args = append(args, config...)
	mcp, err := mcpArgs(opts.MCPServers)
	if err != nil {
		return nil, err
	}
	args = append(args, mcp...)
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
// dumps, as {stamp}-{name}-{random}-schema.json. The file is created
// exclusively (os.CreateTemp), so no other call, in this process or another,
// can overwrite it before codex reads it, even with the same stamp and name.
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
	f, err := os.CreateTemp(dir, stamp+"-"+cliexec.DebugName(opts.Name)+"-*-schema.json")
	if err != nil {
		if ephemeral {
			_ = os.RemoveAll(dir)
		}
		return "", func() {}, fmt.Errorf("writing output schema: %w", err)
	}
	path = f.Name()
	_, err = f.WriteString(opts.OutputSchema)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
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
	model := string(opts.Model)
	if model == "" {
		model = "default"
	}
	line := cliexec.Line(logger, "[start] op=%s model=%s prompt_chars=%d", op, model, len(opts.Prompt))
	if len(opts.Config) > 0 {
		// Keys only: the values may carry URLs or tokens.
		line += " config=" + strings.Join(configKeys(opts.Config), ",")
	}
	if len(opts.MCPServers) > 0 {
		// Names only: the configurations may carry secrets.
		line += " mcp_servers=" + strings.Join(mcpServerNames(opts.MCPServers), ",")
	}
	cliexec.Emit(logger, stream.Event{Kind: stream.KindStart}, []string{line})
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
