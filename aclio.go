// Package aclio — Agentic CLI Orchestra — is a provider-agnostic front door
// for driving an agentic coding CLI from Go. Pick a Provider (Claude Code or
// Codex) and the same Request/Result types and Run/RunStructured functions
// route to the right underlying driver.
//
// The provider packages (claude, codex) are usable directly when you need
// provider-specific knobs the agnostic Request doesn't expose; the escape-hatch
// fields on Request (ClaudeOpts, CodexOpts) carry those through without leaving
// this layer.
//
//	res, err := aclio.Run(aclio.Request{
//	    Provider: aclio.Claude,
//	    Dir:      "/abs/workdir",
//	    Prompt:   "Summarize the open TODOs.",
//	})
//
// Logging (a process-wide sink via SetLogWriter, or a per-call
// Request.LogWriter, with every line passing through an optional event
// handler from SetEventHandlerFactory or Request.EventHandlerFactory), the
// ctrl+c behavior, and structured-output schema generation are shared across
// providers.
package aclio

import (
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/agenticcliorchestra/aclio-go/claude"
	"github.com/agenticcliorchestra/aclio-go/codex"
	"github.com/agenticcliorchestra/aclio-go/internal/cliexec"
	"github.com/agenticcliorchestra/aclio-go/jsonschema"
	"github.com/agenticcliorchestra/aclio-go/stream"
)

// ErrInterrupted is returned (wrapped) by Run / RunStructured when SIGINT or
// SIGTERM arrives while the CLI runs: the detached child is reaped and the call
// returns rather than exiting the process. Branch on it with
// errors.Is(err, aclio.ErrInterrupted).
var ErrInterrupted = cliexec.ErrInterrupted

// Provider selects which agentic CLI backs a request. It is the same type as
// stream.Provider, so it compares directly with Event.Provider.
type Provider = stream.Provider

const (
	Claude = stream.ProviderClaude
	Codex  = stream.ProviderCodex
)

// SchemaDialect is the jsonschema.Dialect p's structured outputs take:
// jsonschema.DialectClaude for Claude, jsonschema.DialectOpenAIStrict for
// Codex (whose --output-schema is OpenAI's strict structured outputs). It is
// the dialect RunStructured and SendStructured generate in, for callers that
// build their own schema (jsonschema.FromTypeJSONFor, UnionOfFor). An unknown
// provider gets DialectClaude.
func SchemaDialect(p Provider) jsonschema.Dialect {
	if p == Codex {
		return jsonschema.DialectOpenAIStrict
	}
	return jsonschema.DialectClaude
}

// SetLogWriter sets the process-wide log sink (default os.Stderr) used by
// every call that doesn't set its own Request.LogWriter, including direct
// calls into the claude and codex packages. Pass io.Discard to silence the
// library, or nil to restore os.Stderr. It is safe to call while runs are in
// flight; a run already in progress keeps the writer it started with.
func SetLogWriter(w io.Writer) { cliexec.SetLogWriter(w) }

// Event is one thing aclio-go is about to log for a run; see the stream
// package.
type Event = stream.Event

// EventHandler gets every Event of one run and returns the lines to log for
// it; see the stream package.
type EventHandler = stream.Handler

// EventHandlerFactory returns a fresh EventHandler for one run; see the stream
// package.
type EventHandlerFactory = stream.HandlerFactory

// SetEventHandlerFactory sets the process-wide event handler factory used by
// every call that doesn't set its own Request.EventHandlerFactory, including
// direct calls into the claude and codex packages. The factory is called once
// at the start of each run. nil clears it, so lines are logged as they are. It
// is safe to call while runs are in flight; a run already in progress keeps
// the handler it started with.
func SetEventHandlerFactory(h EventHandlerFactory) { cliexec.SetEventHandlerFactory(h) }

// Request is a provider-agnostic invocation. The common fields map to each
// provider's equivalent; provider-specific extras ride along in ClaudeOpts /
// CodexOpts (only the non-shared fields of those are consulted — Prompt,
// Model, schema, resume id and totals, name, streaming, the log writer,
// stderr, env, the MCP servers and the event handler come from this Request;
// only CodexOpts.MCPServers, when set, replaces the Request's MCP servers,
// and CodexOpts.IgnoreUserConfig adds to its StrictMCPConfig).
type Request struct {
	Provider Provider
	Dir      string
	Prompt   string
	// Model is the provider model string (Claude alias/ID, or Codex model
	// name). Empty leaves each provider on its default.
	Model string
	// JSONSchema constrains structured output. Usually left empty and filled
	// by RunStructured from the result type, in the provider's dialect (see
	// SchemaDialect). When set it is sent as given, never rewritten: for Codex
	// it must follow OpenAI's strict rules (jsonschema.CheckStrict).
	JSONSchema string
	// ResumeID continues a prior session (Claude session id / Codex thread id
	// or name). On Codex a value starting with a dash or containing a control
	// character is an error before the CLI starts (see
	// codex.RunOpts.ResumeSessionID).
	ResumeID string
	// ResumeTotals is the resumed Claude session's running totals as of its
	// last run: the previous Result's SessionTotals. Since Claude Code
	// 2.1.277, a resumed (or forked) Claude run reports the session's running
	// totals, the earlier runs included; with ResumeTotals given, the
	// Result's CostUSD and token counts are the run's own. nil leaves them as
	// the CLI reports them. Ignored without ResumeID, and by Codex.
	ResumeTotals *Totals
	// Name is a short op label for the per-call log line.
	Name string
	// Stream logs events live as they arrive.
	Stream bool
	// LogWriter receives this call's log lines. nil uses the process-wide
	// sink set by SetLogWriter, so concurrent calls can each log to their own
	// writer. A writer shared between concurrent calls must be safe for
	// concurrent use (an *os.File is; a bytes.Buffer is not).
	LogWriter io.Writer
	// Stderr receives the CLI's own stderr (its warnings and errors, not this
	// library's log lines). nil means os.Stderr. A writer shared between
	// concurrent calls must be safe for concurrent use.
	Stderr io.Writer
	// Env holds KEY=VALUE entries added to the CLI's environment for this
	// call only (a session: for each process it starts), on top of the
	// host's; an entry wins over the host's value for the same key. Use it to
	// give concurrent calls their own API key without changing the process
	// environment. It is never written to the debug dumps.
	Env []string
	// MCPServers maps a server name to its configuration: the MCP servers
	// the agent may use during this call (a session: in each process it
	// starts), calling their tools as mcp__<name>__<tool>. They are never
	// logged or dumped.
	//
	// Claude: when ClaudeOpts.AllowedTools lets it. See
	// claude.RunOpts.MCPServers: they go to the CLI in a temporary file only
	// the owner can read, removed afterwards.
	//
	// Codex: every tool of every server, approved up front, the run's
	// approval policy "never" (see codex.RunOpts.MCPServers); they go on the
	// command line, visible in the process list. Codex has no SSE transport
	// and expands no ${VAR}: an Env entry KEY: "${KEY}" passes KEY on from
	// the CLI's environment, a header "${VAR}" or an Authorization header
	// "Bearer ${VAR}" takes its value from VAR, and any other ${ is an error.
	// A stdio server gets Request.Env, as on Claude: each of its keys not
	// already in the server's Env is passed on by name (env_vars), its value
	// copied from the CLI's environment, never on the command line. Beyond
	// that it gets only Codex's default variables (HOME, PATH, USER, ...)
	// plus its Env, not the host's environment as on Claude: list any other
	// host variable it needs as KEY: "${KEY}".
	// To narrow the tools or set timeouts, set CodexOpts.MCPServers, which
	// then replaces these.
	MCPServers map[string]MCPServer
	// StrictMCPConfig makes the CLI load only the given MCP servers, none of
	// the user's own; nil means strict whenever there are servers. Claude:
	// --strict-mcp-config, which skips the project's too (see
	// claude.RunOpts.StrictMCPConfig). Codex: --ignore-user-config, its only
	// way to keep the user's servers out, which skips the user's whole
	// config.toml (default model, reasoning effort, profiles, ...) but not a
	// project's .codex/config.toml (see codex.RunOpts.IgnoreUserConfig).
	StrictMCPConfig *bool
	// EventHandlerFactory is called once at the start of this call and
	// returns the handler that sees, and may change, every line logged for it
	// (see the stream package). nil uses the process-wide factory set by
	// SetEventHandlerFactory; if neither is set, lines are logged as they are.
	EventHandlerFactory EventHandlerFactory

	// ClaudeOpts supplies Claude-only extras (AllowedTools, DisallowedTools,
	// SystemPromptFile, MaxTurns, ForkSession, TempDir). Consulted only when
	// Provider is Claude.
	ClaudeOpts *claude.RunOpts
	// CodexOpts supplies Codex-only extras (Sandbox, SkipGitRepoCheck,
	// Ephemeral, TempDir, IgnoreUserConfig, and MCPServers, which replaces
	// the Request's when set). Consulted only when Provider is Codex.
	CodexOpts *codex.RunOpts
}

// Result is the provider-agnostic outcome. Fields a provider doesn't report
// are zero (e.g. Codex has no cache-write split by lifetime, nor
// SessionTotals).
type Result struct {
	Provider  Provider
	Text      string
	SessionID string
	// CostUSD and the token counts are this run's (or session turn's) own.
	// For a Claude run resuming a session without Request.ResumeTotals, they
	// are the session's running totals, as the CLI reports them.
	//
	// Codex reports no cost: a Codex run's CostUSD is its model responses
	// priced at LiteLLM's prices, and its token counts are its own, both
	// from the thread's session file (see codex.RunResult). Without one (an
	// --ephemeral run) the cost is zero and the counts are what the stream
	// reports, the thread's running totals on a resume.
	CostUSD float64
	// InputTokens is the input tokens not read from or written to the prompt
	// cache, for both providers, so sums across providers compare: a Codex
	// run's is Codex's input_tokens less its cached and cache-write tokens.
	InputTokens int
	// OutputTokens includes Codex's reasoning tokens.
	OutputTokens int
	// CachedTokens is the tokens read from the prompt cache.
	CachedTokens int
	// CacheCreationTokens is the tokens written to the prompt cache, split by
	// cache lifetime into CacheCreation1hTokens (1 hour) and
	// CacheCreation5mTokens (5 minutes); 1-hour writes cost more. Codex
	// reports no split, so its runs have only CacheCreationTokens.
	CacheCreationTokens   int
	CacheCreation1hTokens int
	CacheCreation5mTokens int
	// SessionTotals is the Claude session's running totals as of this run,
	// the earlier runs included, as the CLI keeps them: pass it as
	// Request.ResumeTotals when resuming the session. Zero for Codex.
	SessionTotals Totals
}

// Totals is a Claude session's cost and token totals; see claude.Totals.
type Totals = claude.Totals

// MCPServer is one MCP server's configuration; see claude.MCPServer.
type MCPServer = claude.MCPServer

// checkCodex rejects what Codex can't run as asked, rather than run without
// it: shared MCP servers codexMCPServers can't map (unless CodexOpts.MCPServers
// replaces them).
func checkCodex(req Request) error {
	if req.CodexOpts != nil && req.CodexOpts.MCPServers != nil {
		return nil
	}
	_, err := codexMCPServers(req.MCPServers, req.Env)
	return err
}

// envRefRegex matches a whole ${VAR} reference, VAR in group 1.
var envRefRegex = regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$`)

// bearerRefRegex matches "Bearer ${VAR}", VAR in group 1.
var bearerRefRegex = regexp.MustCompile(`^Bearer \$\{([A-Za-z_][A-Za-z0-9_]*)\}$`)

// codexMCPServers maps the shared servers to Codex's, every tool enabled.
// Codex expands no ${VAR}, so the references Claude Code would expand become
// Codex's own ways of reading the environment: an Env entry KEY: "${KEY}" is
// passed on as env_vars KEY, a header "${VAR}" read from VAR
// (env_http_headers), and an Authorization header "Bearer ${VAR}" sent from
// VAR (bearer_token_env_var). Any other ${ in a value is an error, as is an
// SSE server (Codex has stdio and streamable HTTP only) or another type.
//
// A stdio server also gets every key of env (Request.Env, already in Codex's
// environment) as env_vars, as it would inherit them on Claude, except a key
// its Env sets to a literal value, which wins there as on Claude. Only names
// go on the command line, sorted and deduplicated; a key that isn't valid
// UTF-8 is left out, as Codex's config can't name it. An HTTP server gets
// none: it has no process environment.
func codexMCPServers(servers map[string]MCPServer, env []string) (map[string]codex.MCPServer, error) {
	if len(servers) == 0 {
		return nil, nil
	}
	out := make(map[string]codex.MCPServer, len(servers))
	for name, s := range servers {
		literal := func(what, v string) error {
			if strings.Contains(v, "${") {
				return fmt.Errorf("aclio: MCP server %q: Codex expands no ${VAR}, and its %s %q can't be mapped: set CodexOpts.MCPServers instead", name, what, v)
			}
			return nil
		}
		c := codex.MCPServer{Command: s.Command, Args: s.Args, URL: s.URL}
		stdio := false
		switch s.Type {
		case "", "stdio":
			if s.URL != "" {
				return nil, fmt.Errorf("aclio: MCP server %q is a stdio server (type %q) but has a url", name, s.Type)
			}
			stdio = true
		case "http":
			if s.Command != "" {
				return nil, fmt.Errorf("aclio: MCP server %q of type http has a command", name)
			}
		case "sse":
			return nil, fmt.Errorf("aclio: MCP server %q: Codex has no SSE transport, only stdio and streamable HTTP", name)
		default:
			return nil, fmt.Errorf("aclio: MCP server %q: Codex has no %q transport, only stdio and streamable HTTP", name, s.Type)
		}
		if err := literal("command", s.Command); err != nil {
			return nil, err
		}
		if err := literal("url", s.URL); err != nil {
			return nil, err
		}
		for _, a := range s.Args {
			if err := literal("argument", a); err != nil {
				return nil, err
			}
		}
		for k, v := range s.Env {
			if m := envRefRegex.FindStringSubmatch(v); m != nil && m[1] == k {
				c.EnvVars = append(c.EnvVars, k)
				continue
			}
			if err := literal("env "+k, v); err != nil {
				return nil, err
			}
			if c.Env == nil {
				c.Env = map[string]string{}
			}
			c.Env[k] = v
		}
		if stdio {
			c.EnvVars = append(c.EnvVars, envKeys(env, c.Env)...)
		}
		sort.Strings(c.EnvVars)
		c.EnvVars = slices.Compact(c.EnvVars)
		for h, v := range s.Headers {
			if m := envRefRegex.FindStringSubmatch(v); m != nil {
				if c.EnvHTTPHeaders == nil {
					c.EnvHTTPHeaders = map[string]string{}
				}
				c.EnvHTTPHeaders[h] = m[1]
				continue
			}
			if m := bearerRefRegex.FindStringSubmatch(v); m != nil && strings.EqualFold(h, "Authorization") {
				c.BearerTokenEnvVar = m[1]
				continue
			}
			if err := literal("header "+h, v); err != nil {
				return nil, err
			}
			if c.Headers == nil {
				c.Headers = map[string]string{}
			}
			c.Headers[h] = v
		}
		out[name] = c
	}
	return out, nil
}

// envKeys is the keys of env's KEY=VALUE entries, leaving out those in skip,
// entries without a key and keys that aren't valid UTF-8.
func envKeys(env []string, skip map[string]string) []string {
	var keys []string
	for _, e := range env {
		k, _, ok := strings.Cut(e, "=")
		if !ok || k == "" || !utf8.ValidString(k) {
			continue
		}
		if _, set := skip[k]; set {
			continue
		}
		keys = append(keys, k)
	}
	return keys
}

// Run routes the request to the selected provider and returns a normalized
// Result. When a run fails, the Result comes back with the error, filled in
// as far as the run got (SessionID, and the usage and cost of what ran), and
// the error carries the reason the CLI gave (see claude.Run and codex.Run).
// A Claude run's Result is empty only when the CLI reported no result (it
// was killed, say, or never started).
func Run(req Request) (Result, error) {
	switch req.Provider {
	case Claude:
		opts := claudeOpts(req)
		out, err := claude.Run(req.Dir, opts)
		if err != nil {
			if out == "" {
				return Result{}, err
			}
			parsed, perr := claude.ParseResult(out)
			if perr != nil {
				return Result{}, err
			}
			parsed.OwnTotals, parsed.SessionTotals = claude.SplitTotals(parsed, opts.ResumeTotals)
			return claudeResult(parsed), err
		}
		parsed, err := claude.ParseResult(out)
		if err != nil {
			return Result{}, fmt.Errorf("parsing claude output: %w", err)
		}
		parsed.OwnTotals, parsed.SessionTotals = claude.SplitTotals(parsed, opts.ResumeTotals)
		return claudeResult(parsed), nil
	case Codex:
		if err := checkCodex(req); err != nil {
			return Result{}, err
		}
		text, result, err := codex.Run(req.Dir, codexOpts(req))
		if result == nil {
			return Result{}, err
		}
		result.FinalText = text
		return codexResult(result), err
	default:
		return Result{}, fmt.Errorf("unknown provider %q", req.Provider)
	}
}

// RunStructured routes the request and decodes the provider's structured
// output into T. When req.JSONSchema is empty it is generated from T's json
// tags in the provider's dialect (SchemaDialect): Claude's, or OpenAI's strict
// one for Codex, where an optional field is nullable and Codex writes null for
// it, which decodes as the zero value, as an omitted field does. Set it
// explicitly for types a schema can't be derived from (e.g. discriminated
// unions behind interface fields); an explicit schema is sent as given.
// A failed Codex run, or one whose output doesn't decode, returns its Result
// beside the error, as Run does. A Claude result without structured output
// (the model answered in plain text, say) is an error wrapping
// claude.ErrNoStructuredOutput, beside the run's Result, as is one that
// doesn't decode.
func RunStructured[T any](req Request) (T, Result, error) {
	var zero T

	if req.JSONSchema == "" {
		schema, err := jsonschema.FromTypeJSONFor(SchemaDialect(req.Provider), zero)
		if err != nil {
			return zero, Result{}, fmt.Errorf("generating schema for %T: %w", zero, err)
		}
		req.JSONSchema = string(schema)
	}

	switch req.Provider {
	case Claude:
		v, parsed, err := claude.RunStructured[T](req.Dir, claudeOpts(req))
		if parsed == nil {
			return zero, Result{}, err
		}
		return v, claudeResult(parsed), err
	case Codex:
		if err := checkCodex(req); err != nil {
			return zero, Result{}, err
		}
		v, result, err := codex.RunStructured[T](req.Dir, codexOpts(req))
		if result == nil {
			return zero, Result{}, err
		}
		return v, codexResult(result), err
	default:
		return zero, Result{}, fmt.Errorf("unknown provider %q", req.Provider)
	}
}

// claudeOpts maps the agnostic Request to claude.RunOpts, overlaying the
// Claude-only extras from req.ClaudeOpts when present.
func claudeOpts(req Request) claude.RunOpts {
	model := claude.Model(req.Model)
	if req.Model == "" {
		model = claude.Default
	}
	opts := claude.RunOpts{
		Prompt:              req.Prompt,
		JsonSchema:          req.JSONSchema,
		Name:                req.Name,
		ModelID:             model,
		Stream:              req.Stream,
		ResumeSessionID:     req.ResumeID,
		ResumeTotals:        resumeTotals(req),
		LogWriter:           req.LogWriter,
		Stderr:              req.Stderr,
		Env:                 req.Env,
		MCPServers:          req.MCPServers,
		StrictMCPConfig:     req.StrictMCPConfig,
		EventHandlerFactory: req.EventHandlerFactory,
	}
	if e := req.ClaudeOpts; e != nil {
		opts.AllowedTools = e.AllowedTools
		opts.DisallowedTools = e.DisallowedTools
		opts.SystemPromptFile = e.SystemPromptFile
		opts.MaxTurns = e.MaxTurns
		opts.ForkSession = e.ForkSession
		opts.TempDir = e.TempDir
	}
	return opts
}

// codexOpts maps the agnostic Request to codex.RunOpts, overlaying the
// Codex-only extras from req.CodexOpts when present. The MCP servers are
// req.MCPServers mapped by codexMCPServers (checkCodex has checked they map),
// unless CodexOpts.MCPServers is set, which replaces them; strict
// (req.StrictMCPConfig, nil meaning strict whenever there are servers) is
// --ignore-user-config, which CodexOpts.IgnoreUserConfig can also turn on.
func codexOpts(req Request) codex.RunOpts {
	opts := codex.RunOpts{
		Prompt:              req.Prompt,
		OutputSchema:        req.JSONSchema,
		Name:                req.Name,
		Model:               req.Model,
		Stream:              req.Stream,
		ResumeSessionID:     req.ResumeID,
		LogWriter:           req.LogWriter,
		Stderr:              req.Stderr,
		Env:                 req.Env,
		EventHandlerFactory: req.EventHandlerFactory,
	}
	if e := req.CodexOpts; e != nil {
		opts.Sandbox = e.Sandbox
		opts.SkipGitRepoCheck = e.SkipGitRepoCheck
		opts.Ephemeral = e.Ephemeral
		opts.TempDir = e.TempDir
	}
	opts.MCPServers, _ = codexMCPServers(req.MCPServers, req.Env)
	if e := req.CodexOpts; e != nil && e.MCPServers != nil {
		opts.MCPServers = e.MCPServers
	}
	strict := len(opts.MCPServers) > 0
	if req.StrictMCPConfig != nil {
		strict = *req.StrictMCPConfig
	}
	opts.IgnoreUserConfig = strict || (req.CodexOpts != nil && req.CodexOpts.IgnoreUserConfig)
	return opts
}

// resumeTotals is req.ResumeTotals when req resumes a session, else nil.
func resumeTotals(req Request) *Totals {
	if req.ResumeID == "" {
		return nil
	}
	return req.ResumeTotals
}

// claudeResult reports r's own figures (OwnTotals) as the run's.
func claudeResult(r *claude.RunResult) Result {
	return Result{
		Provider:              Claude,
		Text:                  r.Result,
		SessionID:             r.SessionID,
		CostUSD:               r.OwnTotals.CostUSD,
		InputTokens:           r.OwnTotals.InputTokens,
		OutputTokens:          r.OwnTotals.OutputTokens,
		CachedTokens:          r.OwnTotals.CacheReadTokens,
		CacheCreationTokens:   r.OwnTotals.CacheCreationTokens,
		CacheCreation1hTokens: r.OwnTotals.CacheCreation1hTokens,
		CacheCreation5mTokens: r.OwnTotals.CacheCreation5mTokens,
		SessionTotals:         r.SessionTotals,
	}
}

// codexResult reports r's cost and usage, with InputTokens less the cached
// and cache-write tokens Codex counts in it, as Claude's are.
func codexResult(r *codex.RunResult) Result {
	u := r.Usage
	return Result{
		Provider:            Codex,
		Text:                r.FinalText,
		SessionID:           r.ThreadID,
		CostUSD:             r.CostUSD,
		InputTokens:         max(u.InputTokens-u.CachedInputTokens-u.CacheWriteInputTokens, 0),
		OutputTokens:        u.OutputTokens,
		CachedTokens:        u.CachedInputTokens,
		CacheCreationTokens: u.CacheWriteInputTokens,
	}
}
