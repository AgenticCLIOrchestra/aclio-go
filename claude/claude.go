// Package claude drives the Claude Code CLI (`claude -p`) as a subprocess:
// single-shot or streaming runs, structured output backed by a JSON schema,
// greppable [claude]-prefixed logging of stream events and cache metrics, and
// (via internal/cliexec) a ctrl+c guard that keeps the terminal responsive
// while the CLI runs detached in its own session.
package claude

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/agenticcliorchestra/aclio-go/internal/cliexec"
	"github.com/agenticcliorchestra/aclio-go/stream"
)

// ErrInterrupted is returned (wrapped) by Run when SIGINT/SIGTERM arrives while
// the CLI runs: the detached child is reaped and the call returns rather than
// exiting the process. Branch on it with errors.Is(err, claude.ErrInterrupted).
var ErrInterrupted = cliexec.ErrInterrupted

// allowedToolRegex accepts tool names like Bash, WebFetch(domain:...),
// mcp__server__tool, mcp__my-server__tool or mcp__server__* (MCP server names
// may hold -, and * matches a server's tools). It's a shape check, not a
// whitelist: the goal is to keep the value from smuggling extra CLI flags (it
// must start with a letter), not to track the CLI's tool set.
var allowedToolRegex = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_*-]*(\(.*\))?$`)

func isValidAllowedTool(tool string) bool {
	return allowedToolRegex.MatchString(tool)
}

// RunOpts configures one claude CLI invocation.
type RunOpts struct {
	// Prompt is fed to the CLI via stdin (never argv), so payload-carrying
	// prompts don't hit OS argument-size limits.
	Prompt string `json:"prompt"`
	// JsonSchema is passed to --json-schema; the result's structured_output
	// then conforms to it. RunStructured fills this from the result type.
	JsonSchema string `json:"json_schema"`
	// Name is the op label in the per-call [claude] [cache] log line, keeping
	// per-workflow cache hits greppable. Blank defaults to "unnamed".
	Name string `json:"name"`
	// AllowedTools maps to repeated --allowedTools flags; values are
	// shape-checked so one can't smuggle extra CLI flags.
	AllowedTools []string `json:"allowed_tools"`
	// DisallowedTools maps to --disallowedTools; the CLI evaluates deny rules
	// before allow rules.
	DisallowedTools []string `json:"disallowed_tools"`
	// MaxTurns maps to --max-turns; 0 omits the flag (the CLI's default).
	MaxTurns int `json:"max_turns"`
	// ModelID maps to --model: an alias or a pinned claude-* ID, validated by
	// IsValidModel.
	ModelID Model `json:"model_id"`
	// SystemPromptFile maps to --system-prompt-file. Absolute path only — a
	// relative one would resolve against absDir, not the caller's CWD.
	SystemPromptFile string `json:"system_prompt_file"`
	// Stream selects stream-json output with live [claude] event logging;
	// otherwise one JSON result blob is captured silently.
	Stream bool `json:"stream"`
	// ResumeSessionID maps to --resume: a prior result's SessionID, continuing
	// that conversation instead of starting fresh.
	ResumeSessionID string `json:"resume_session_id"`
	// ForkSession maps to --fork-session: the resumed conversation continues
	// under a new session id, leaving the original session untouched. Valid
	// only alongside ResumeSessionID — there is no session to fork otherwise,
	// and buildArgs rejects it.
	ForkSession bool `json:"fork_session"`
	// ResumeTotals is the resumed session's running totals as of its last run
	// (the previous result's SessionTotals), so the result's OwnTotals and the
	// [cache] line are this run's own: since Claude Code 2.1.277, a resumed or
	// forked run reports the session's running totals, the earlier runs
	// included. nil leaves them as the CLI reports them. Ignored without
	// ResumeSessionID. For Start, it seeds the session's totals, so the first
	// turn's cost is its own.
	ResumeTotals *Totals `json:"-"`
	// TempDir, when set, receives per-call debug dumps (settings, prompt,
	// output, error) as {stamp}-{name}-{kind}, the stamp unique per call
	// (time, pid and counter; see cliexec.DebugStamp) so calls never
	// overwrite each other, even with the same name in the same millisecond.
	// Empty disables the dumps.
	TempDir string `json:"-"`
	// LogWriter receives this call's [claude] log lines. nil uses the
	// process-wide sink (see aclio.SetLogWriter), so concurrent calls can log
	// to separate writers. A writer shared between concurrent calls must be
	// safe for concurrent use (an *os.File is; a bytes.Buffer is not).
	LogWriter io.Writer `json:"-"`
	// Stderr receives the claude CLI's own stderr (its warnings and errors,
	// not the [claude] log lines). nil means os.Stderr. A writer shared between
	// concurrent calls must be safe for concurrent use.
	Stderr io.Writer `json:"-"`
	// Env holds KEY=VALUE entries added to the claude CLI's environment for
	// this call only (a session: for its process), on top of the host's; an
	// entry wins over the host's value for the same key. Use it to give
	// concurrent calls their own ANTHROPIC_API_KEY without changing the
	// process environment. It is never written to the debug dumps.
	Env []string `json:"-"`
	// MCPServers maps a server name to its configuration: the MCP servers
	// this call (a session: each process it starts) loads, whose tools the
	// agent calls as mcp__<name>__<tool> when AllowedTools lets it (e.g.
	// "mcp__<name>__*"). They are written to a temporary file only the owner
	// can read, passed as --mcp-config and removed when the call (a session:
	// its process) ends. Names may hold letters, digits, _ and -, without
	// "__" or a trailing _. The servers may carry secrets, so they are never
	// logged (the [start] line names them only) or written to the debug
	// dumps. Prefer ${VAR} references with the values in Env; see MCPServer.
	MCPServers map[string]MCPServer `json:"-"`
	// StrictMCPConfig maps to --strict-mcp-config: the CLI loads only
	// MCPServers, none from the user's or the project's settings (.mcp.json,
	// ~/.claude.json, plugins). nil means strict whenever MCPServers is set;
	// point it at false to load those too, at true to load none of them even
	// without MCPServers.
	StrictMCPConfig *bool `json:"strict_mcp_config,omitempty"`
	// EventHandlerFactory is called once at the start of this call and
	// returns the handler that sees, and may change, every line logged for it
	// (see the stream package). nil uses the process-wide factory (see
	// aclio.SetEventHandlerFactory); if neither is set, lines are logged as
	// they are.
	EventHandlerFactory stream.HandlerFactory `json:"-"`
}

// Run invokes the claude CLI in absDir and returns its result blob (JSON in
// both output modes; the last stream-json line when opts.Stream is set).
// Decode it with ParseResult or Structured.
//
// If SIGINT/SIGTERM arrives while the CLI runs, Run reaps the detached child
// and returns an error wrapping ErrInterrupted rather than exiting the process;
// branch on it with errors.Is(err, claude.ErrInterrupted).
//
// When the CLI fails (exits non-zero) after reporting its result, as it does
// for error_max_turns or an API error, Run returns that result blob beside
// the error in both output modes, so the session id to resume, the cost and
// the usage aren't lost, and the [cache] line is logged. The error then reads
// "claude: <err>: <reason>", the reason being the result's subtype and its
// errors or result text; err stays wrapped, so errors.As finds the
// *exec.ExitError and errors.Is ErrInterrupted.
func Run(absDir string, opts RunOpts) (string, error) {
	stamp := cliexec.DebugStamp()

	args, err := buildArgs(opts)
	if err != nil {
		debugError(opts.TempDir, stamp, opts.Name, err)
		return "", err
	}
	mcpConfig, cleanup, err := writeMCPConfig(opts.MCPServers)
	if err != nil {
		debugError(opts.TempDir, stamp, opts.Name, err)
		return "", err
	}
	defer cleanup()
	args = append(args, mcpArgs(opts, mcpConfig)...)

	logger := cliexec.NewLogger(opts.LogWriter, stream.ProviderClaude, opts.Name, opts.EventHandlerFactory)
	defer cliexec.End(logger)
	logStart(opts, logger)
	debugSettings(opts.TempDir, stamp, opts)
	debugPrompt(opts.TempDir, stamp, opts.Name, opts.Prompt)

	cmd := cliexec.Command(absDir, "claude", args, opts.Stderr, opts.Env)
	// The prompt travels via stdin, not as a `-p` argument: a single argv
	// element is capped at ~128 KB on Linux (MAX_ARG_STRLEN) and the whole
	// argv+env near ~1 MB elsewhere, and payload-carrying prompts blow past
	// that ("argument list too long"). The bare `-p` flag (see buildArgs)
	// keeps the CLI in non-interactive print mode, reading the prompt from
	// stdin.
	cmd.Stdin = strings.NewReader(opts.Prompt)

	var out string
	if opts.Stream {
		out, err = runStream(cmd, logger)
	} else {
		out, err = cliexec.Capture(cmd)
	}

	logCacheMetrics(logger, opts.Name, out, resumeTotals(opts))
	err = runError(err, out)
	if out != "" {
		debugOut(opts.TempDir, stamp, opts.Name, out)
	}
	debugError(opts.TempDir, stamp, opts.Name, err)

	return out, err
}

// runError adds the reason a failed run's result gave (see failureReason) to
// its error, truncated to cliexec.MaxText, as "claude: <err>: <reason>",
// keeping err wrapped. Without an error, or a failed result in out, err is
// returned as it is.
func runError(err error, out string) error {
	if err == nil || out == "" {
		return err
	}
	parsed, perr := ParseResult(out)
	if perr != nil {
		return err
	}
	reason := failureReason(parsed)
	if reason == "" {
		return err
	}
	return fmt.Errorf("claude: %w: %s", err, cliexec.Truncate(reason, cliexec.MaxText))
}

// buildArgs assembles the CLI arguments from opts, validating the model and
// tools before anything is spawned.
func buildArgs(opts RunOpts) ([]string, error) {
	outputFormat := "json"
	if opts.Stream {
		outputFormat = "stream-json"
	}

	// Bare -p (no value): print mode; the prompt is fed on stdin by Run.
	args := []string{"-p", "--output-format", outputFormat}

	if opts.ForkSession && opts.ResumeSessionID == "" {
		return nil, errors.New("ForkSession requires ResumeSessionID: there is no session to fork")
	}
	if opts.ResumeSessionID != "" {
		args = append(args, "--resume", opts.ResumeSessionID)
		if opts.ForkSession {
			args = append(args, "--fork-session")
		}
	}
	if opts.Stream {
		args = append(args, "--verbose")
	}
	if opts.JsonSchema != "" {
		args = append(args, "--json-schema", opts.JsonSchema)
	}
	if opts.MaxTurns > 0 {
		args = append(args, "--max-turns", fmt.Sprintf("%d", opts.MaxTurns))
	}
	if opts.SystemPromptFile != "" {
		args = append(args, "--system-prompt-file", opts.SystemPromptFile)
	}

	if !IsValidModel(opts.ModelID) {
		return nil, errors.New("invalid model ID: " + string(opts.ModelID))
	}
	args = append(args, "--model", string(opts.ModelID))

	for _, tool := range opts.AllowedTools {
		if !isValidAllowedTool(tool) {
			return nil, errors.New("invalid allowed tool: " + tool)
		}
		args = append(args, "--allowedTools", tool)
	}
	for _, tool := range opts.DisallowedTools {
		if !isValidAllowedTool(tool) {
			return nil, errors.New("invalid disallowed tool: " + tool)
		}
		args = append(args, "--disallowedTools", tool)
	}
	if err := validateMCPServers(opts.MCPServers); err != nil {
		return nil, err
	}

	return args, nil
}

// logStart writes one greppable [start] line per call (the logger's prefix is "[claude]" or
// "[claude] [name]"), announcing the spawn. It pairs with the [cache]
// completion line via the shared op name; the prompt size is an early tell for
// runaway payload growth. Emitted only after arg validation, so a start line
// means a process was actually launched.
func logStart(opts RunOpts, logger cliexec.Logger) {
	op := opts.Name
	if op == "" {
		op = "unnamed"
	}
	line := cliexec.Line(logger, "[start] op=%s model=%s prompt_chars=%d", op, opts.ModelID, len(opts.Prompt))
	if len(opts.MCPServers) > 0 {
		// Names only: the configurations may carry secrets.
		line += " mcp_servers=" + strings.Join(mcpServerNames(opts.MCPServers), ",")
	}
	cliexec.Emit(logger, stream.Event{Kind: stream.KindStart}, []string{line})
}

// logCacheMetrics writes one greppable [cache] line per call (the logger's prefix is
// "[claude]" or "[claude] [name]"). Best-effort: the CLI's result blob is
// JSON-shaped in both --output-format modes (the last stream-json line for
// stream mode), so we just try to parse and silently bail on anything
// unexpected.
// The figures are the run's own when prior (RunOpts.ResumeTotals) is given.
// A failed run is logged too when it reported its result: its spend is real.
func logCacheMetrics(logger cliexec.Logger, name, output string, prior *Totals) {
	if output == "" {
		return
	}
	op := name
	if op == "" {
		op = "unnamed"
	}
	parsed, err := ParseResult(output)
	if err != nil {
		return
	}
	withTotals(parsed, prior)
	logUsage(logger, op, parsed)
}

// resumeTotals is opts.ResumeTotals when opts resumes a session, else nil.
func resumeTotals(opts RunOpts) *Totals {
	if opts.ResumeSessionID == "" {
		return nil
	}
	return opts.ResumeTotals
}

// logUsage writes the [cache] line for one parsed result with its OwnTotals:
// the run's or the turn's own figures. When the session's running totals
// differ from those (a session's later turns, a run resuming with
// ResumeTotals), they follow as session_* fields. The 1h and 5m split of
// cache writes is the run's or turn's own too, with the session's as
// session_1h and session_5m.
func logUsage(logger cliexec.Logger, name string, parsed *RunResult) {
	op := name
	if op == "" {
		op = "unnamed"
	}
	u := parsed.Usage
	// A zero-usage result usually means we parsed an event that isn't the
	// CLI's result blob (shouldn't happen in either mode, but harmless).
	if u.InputTokens == 0 && u.OutputTokens == 0 &&
		u.CacheReadInputTokens == 0 && u.CacheCreationInputTokens == 0 {
		return
	}
	own, session := parsed.OwnTotals, parsed.SessionTotals
	line := cliexec.Line(logger,
		"[cache] op=%s in=%d out=%d cache_read=%d cache_write=%d 1h=%d 5m=%d cost_usd=%.4f",
		op,
		own.InputTokens,
		own.OutputTokens,
		own.CacheReadTokens,
		own.CacheCreationTokens,
		own.CacheCreation1hTokens,
		own.CacheCreation5mTokens,
		own.CostUSD,
	)
	if session != own {
		line += fmt.Sprintf(" session_in=%d session_out=%d session_cache_read=%d session_cache_write=%d session_1h=%d session_5m=%d session_cost_usd=%.4f",
			session.InputTokens,
			session.OutputTokens,
			session.CacheReadTokens,
			session.CacheCreationTokens,
			session.CacheCreation1hTokens,
			session.CacheCreation5mTokens,
			session.CostUSD,
		)
	}
	cliexec.Emit(logger, stream.Event{Kind: stream.KindUsage}, []string{line})
}
