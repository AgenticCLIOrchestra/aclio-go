# aclio-go

The Go implementation of **ACLIO** — **A**gentic-**CLI**-**O**rchestra.

`aclio-go` drives an agentic *coding CLI* — [Claude Code](https://claude.com/claude-code) (`claude -p`) or [Codex](https://openai.com/codex) (`codex exec`) — as a subprocess from your own Go programs. You hand it a prompt and a working directory; it spawns the CLI, streams and logs the agent's activity, hands back the final text or a **typed struct** decoded from schema-constrained structured output, and lets you resume the session. One provider-agnostic API sits in front of both CLIs so switching between them is a field, not a rewrite.

The name is literal about what it is:

- **a** — agentic
- **cli** — the driver is an agentic CLI (`claude -p`, `codex exec`), **not** a hosted API or SDK. That distinction is the whole point: you get the local CLI's tools, sandboxing, and auth, orchestrated from Go.
- **o** — orchestra / orchestrator: it helps you drive those agents.

The `-go` suffix marks this as the Go implementation, leaving the `AgenticCLIOrchestra` org room for siblings in other languages. (The Go **module** is `aclio-go`; the root **package** you import is `aclio` — so calls read `aclio.Run(...)`.)

This is a personal side project: small wrappers I kept rewriting whenever a Go program needed to orchestrate one of these CLIs. Nothing clever, no framework ambitions — just the glue, done once, with tests. If it saves you an afternoon, great.

```
go get github.com/agenticcliorchestra/aclio-go
```

## Packages

| Package      | What it gives you                                                                                                                           |
|--------------|---------------------------------------------------------------------------------------------------------------------------------------------|
| `aclio` (root) | Provider-agnostic front door: pick a `Provider`, use one `Request`/`Result` and `Run` / `RunStructured[T]`, and it routes to the right CLI |
| `claude`     | Controller for Claude Code (`claude -p`): single-shot and streaming runs, typed structured output, session resume, cache-metrics logging     |
| `codex`      | Controller for Codex (`codex exec`): JSONL event parsing, schema-constrained structured output, sandbox modes, session resume                |
| `stream`     | See, change, hold back or drop every log line a run writes, with claude's stream events decoded into typed structs (`stream/claudeevent`) |
| `prompt`     | Substitute params into a prompt template with fail-fast render-time checking, rendering compact JSON for the model and indented JSON for debug dumps in one pass |
| `jsonschema` | Generate a JSON Schema from any Go type via its `json` tags, build union schemas for discriminated payloads, and validate JSON against a schema |
| `terminal`   | Raw-mode `ReadLine` with claude-code-like ergonomics: shift+enter inserts a newline, paste is verbatim, ctrl+c interrupts the read           |

All the CLI-driving packages share one behavior via `internal/cliexec`: the CLI runs **detached in its own session** so it can't grab your terminal (agentic CLIs disable ISIG, which otherwise eats ctrl+c for your whole process group), and a signal guard makes ctrl+c reap the detached child and return `ErrInterrupted`. See [Interrupts](#interrupts). You get that for free on every run.

## aclio — provider-agnostic front door

Pick a provider; the same types and functions route to it.

```go
res, err := aclio.Run(aclio.Request{
    Provider: aclio.Claude,          // or aclio.Codex
    Dir:      "/abs/workdir",
    Prompt:   "Summarize the open TODOs in this repo.",
    Stream:   true,
})
// res.Text, res.SessionID, res.CostUSD, res.InputTokens, res.OutputTokens,
// res.CachedTokens, res.CacheCreationTokens (split: res.CacheCreation1hTokens,
// res.CacheCreation5mTokens), res.SessionTotals
```

Resuming a Claude session (`ResumeID`) reports the session's running cost and token counts, the earlier runs included: since Claude Code 2.1.277 the CLI restores a resumed (or forked) session's totals. To get the run's own figures, pass the previous result's `SessionTotals` as `Request.ResumeTotals`; `res.CostUSD` and the token counts are then this run's own, and `res.SessionTotals` is what to pass to the next resume:

```go
totals := res.SessionTotals
next, err := aclio.Run(aclio.Request{Provider: aclio.Claude, Dir: "/abs/workdir", Prompt: "Go on.",
    ResumeID: res.SessionID, ResumeTotals: &totals})
// next.CostUSD is this run's own, so it adds up across resumes
```

A failed run or session turn returns its `Result` beside the error, on both providers, filled in as far as the run got: `SessionID` (to resume), the usage and `CostUSD` of what ran. A failed Claude session turn's cost is its own, as any turn's, so turn costs still add up to `SessionTotals`. The `Result` is empty only when the CLI reported none (it was killed, or never started).

Structured output — the schema is generated from your result type and decoded back for you, regardless of provider:

```go
type Triage struct {
    Severity string   `json:"severity" enum:"low,medium,high"`
    Files    []string `json:"files"`
    Summary  string   `json:"summary"`
}

triage, res, err := aclio.RunStructured[Triage](aclio.Request{
    Provider: aclio.Codex,
    Dir:      "/abs/workdir",
    Prompt:   "Triage the failing test.",
})
```

`RunStructured` and `SendStructured` generate the schema (when `Request.JSONSchema` is empty) in the provider's dialect, `aclio.SchemaDialect(req.Provider)`: Claude's for Claude, OpenAI's strict one for Codex, whose `--output-schema` is OpenAI's strict structured outputs (see [jsonschema](#jsonschema)). On Codex an optional field is nullable rather than left out of `required`, so Codex writes `null` for one it leaves empty, which decodes as the zero value (a nil pointer, `""`, ...), the same as a field Claude omits: you can't tell `null` from omitted, on either provider. An explicit `JSONSchema` is sent exactly as given, never rewritten; for Codex it must follow the strict rules (`jsonschema.CheckStrict` checks them). A session's schema is fixed by its first `SendStructured`, in the session's provider dialect, and then applies to every later turn, `Send`'s included. A Claude result without `structured_output` (the model answered in plain text, e.g. it declined, or the CLI ran without the schema) is an error wrapping `claude.ErrNoStructuredOutput`, with the CLI's `result` text, returned beside the run's or turn's `Result` (its session id and cost), never a zero value.

The `Request` common fields (`Prompt`, `Model`, `ResumeID` and `ResumeTotals`, `Name`, `Stream`, `JSONSchema`) map to each provider's equivalent. Provider-only knobs ride along without leaving this layer via `Request.ClaudeOpts` / `Request.CodexOpts` (only their *non-shared* fields are consulted — e.g. Claude `AllowedTools` / `DisallowedTools`, Codex `Sandbox`). `aclio.SetLogWriter(w)` redirects logging for every provider at once; `Request.LogWriter` (or `RunOpts.LogWriter` in the provider packages) sends one call's lines to its own writer instead, so concurrent calls don't have to share a sink. `SetLogWriter` is safe to call while runs are in flight. The CLI's own stderr (its warnings and errors) goes to `os.Stderr` unless `Request.Stderr` (or `RunOpts.Stderr`) sends it elsewhere. `Request.Env` (or `RunOpts.Env`) adds `KEY=VALUE` entries to one call's CLI environment, over the host's, so concurrent calls can each carry their own API key without touching the process environment; it is never written to the debug dumps. To change what gets logged rather than where, use an event handler; see [stream](#stream). `Request.MCPServers` and `Request.StrictMCPConfig` give a run (or each process of a Claude session, each turn of a Codex one) MCP servers of your own; see [MCP servers](#mcp-servers) for Claude and [MCP servers on Codex](#mcp-servers-on-codex). On Codex every tool of every server is enabled and approved; a stdio or `http` server maps as is, an `sse` one is an error (Codex has no SSE transport), and since Codex expands no `${VAR}`, an `Env` entry `KEY: "${KEY}"` becomes `EnvVars` `KEY`, a header `"${VAR}"` `EnvHTTPHeaders`, an `Authorization` header `"Bearer ${VAR}"` `BearerTokenEnvVar`, and any other `${` is an error. A stdio server gets `Request.Env` on both providers: on Codex each of its keys the server's `Env` doesn't set is added to the server's `EnvVars`, so Codex copies the value from its own environment and only the name goes on the command line. Beyond that, a Codex stdio server starts with a cleared environment: only Codex's default variables (`HOME`, `PATH`, `USER`, ...) plus its `Env`, so a host variable the server needs, which Claude would pass on, must be listed as `KEY: "${KEY}"`. Strict (`StrictMCPConfig`, nil meaning strict whenever there are servers) is `--ignore-user-config` on Codex, which skips the user's whole `config.toml`, not only its servers. `Request.CodexOpts.MCPServers`, when set, replaces the shared servers (to narrow tools with `EnabledTools` or set timeouts), and `CodexOpts.IgnoreUserConfig` turns the flag on as well. `CodexOpts.Config` gives such a run the settings it would otherwise read from `config.toml`; see [Codex configuration overrides](#codex-configuration-overrides).

### Sessions

A session is one conversation over many turns, whatever the provider:

```go
s, err := aclio.StartSession(aclio.Request{Provider: aclio.Claude, Dir: "/abs/workdir"})
defer aclio.CloseSession(s)

res, err := aclio.Send(s, "Read the failing test.")
triage, res, err := aclio.SendStructured[Triage](s, "Now triage it.")
// res.CostUSD and the token counts are this turn's own, so they add up across turns
```

The `Request` configures every turn; its `Prompt` must be empty, since prompts go to `Send`. `ResumeID` picks up an existing conversation (`ClaudeOpts.ForkSession` forks it), with `ResumeTotals` its totals so far so that the first Claude turn's cost is its own, and `aclio.SessionID(s)` gives the conversation's id so far, for a later `ResumeID`. Nothing is launched until the first turn.

- **Claude:** the session is one long-lived `claude` process spoken to over stream-json, so later turns skip the process start and transcript reload a resumed `Run` pays. The structured output schema is fixed for the whole session: `Request.JSONSchema` if set, otherwise the one the first `SendStructured` generates from its type. The CLI takes the schema only when it starts, so when that first `SendStructured` follows a `Send`, whose process runs without one, the process is closed and the turn resumes the conversation in a new one started with the schema. If the process dies, the next turn starts a new one resuming the conversation, and a turn the death cut short is sent once more. A forked session forks `ResumeID` again on each new process until a turn has reported the fork's own id, so the original conversation is never written to. Since the CLI saves a session's totals only when it exits normally, a process started after a death restores the same totals as the one before, and one started after a schema restart the closed process's, so turn costs stay each turn's own. A failed turn's `Result` (session id, cost) comes back beside the error when the CLI reported a result. `aclio.Interrupt(s)` stops the turn in flight without a signal, from any goroutine.
- **Codex:** every turn is a `Run` resuming the previous turn's thread, so a session behaves exactly like chained `Run`s. `Interrupt` returns an error, since Codex can only stop a turn by ending its process.

After `CloseSession` (which waits for a turn in flight), `Send` returns an error wrapping `aclio.ErrSessionEnded`.

When you need full control, drop to the provider package directly — the root layer is a thin router over them, not a wall.

## claude

```go
out, err := claude.Run("/abs/workdir", claude.RunOpts{
    Name:            "triage",                                 // label for the [claude] [cache] log line
    Prompt:          "Summarize the open TODOs in this repo.", // fed via stdin, so size is a non-issue
    ModelID:         claude.Sonnet,                            // alias, or a pinned ID like claude.Opus55
    AllowedTools:    []string{"Read", "Grep", "Bash(git log:*)"}, // repeated --allowedTools flags
    DisallowedTools: []string{"Bash(git log)"},                // deny rules beat allow rules
    MaxTurns:        10,                                       // 0 = the CLI's default, unlimited
    Stream:          true,                                     // stream-json + live [claude] event logging
})
if err != nil {
    log.Fatal(err)
}
result, err := claude.ParseResult(out)
// result.SessionID, result.Result, result.TotalCostUSD, result.Usage, ...
```

`claude` has a constant for every model ID in Anthropic's model table back to Claude 2.0 (`claude.Fable52` … `claude.Claude20`). In `claude/models.go`, each line ends with the first Claude Code version that supports the model and that version's release date, e.g. `// v2.1.284+ (2026-09-28)`. For models older than Claude Code, that is its first release (v0.2.6), a lower bound. The Mythos models have no version, as Claude Code's changelog never names them as added. Deprecated and retired models are marked (`, retired 2026-06-15`). The retired ones are kept for reference: the Claude API no longer serves them, so a run on one fails, and newer Claude Code moves some of these pins to a newer model itself. The constants are a convenience: any `claude-*` ID is accepted.

When the CLI fails after reporting its result (exit 1 with an `is_error` result such as `error_max_turns`), `Run` returns that result blob beside the error, streamed or not, and logs its `[cache]` line; the error reads `claude: exit status 1: <reason>`, the reason being the result's subtype and its `errors` or `result` text (`error_max_turns: ["Reached maximum number of turns (1)"]`, `success: API Error: …`), with the `*exec.ExitError` still wrapped for `errors.As`. `RunStructured` returns the parsed `RunResult` with the error too.

`TotalCostUSD` and `Usage` are the CLI's figures as it reports them, which for a resumed (or forked) session are the session's running totals (since Claude Code 2.1.277). Set `RunOpts.ResumeTotals` to the previous result's `SessionTotals` and the `[cache]` line shows the run's own figures, with the session's next to them; `RunStructured` then reports them as `result.OwnTotals` (and `result.TurnCostUSD`), with `result.SessionTotals` for the next resume. After `Run` and `ParseResult`, `claude.SplitTotals(result, opts.ResumeTotals)` works them out.

Structured output with the schema generated from your struct's `json` tags:

```go
triage, result, err := claude.RunStructured[Triage]("/abs/workdir", claude.RunOpts{
    Name: "triage", Prompt: "Triage the failing test.", ModelID: claude.Opus,
})
```

`RunStructured` generates the schema from `Triage` (unless `RunOpts.JsonSchema` is set — do that when the schema can't be derived from the type, e.g. discriminated unions behind interface fields), passes it via `--json-schema`, and decodes `structured_output` into the struct straight from the CLI's JSON as printed (`RunResult.StructuredOutput`, a `map[string]any`, holds numbers as `float64`; `RunResult.StructuredOutputRaw` has the bytes as printed). **Warning:** the CLI emits numbers as doubles, so an integer above 2^53 is already rounded in its output; put such values (e.g. 64-bit IDs) in string fields in the schema. A result without `structured_output` is an error wrapping `claude.ErrNoStructuredOutput`, with the CLI's `result` text, and the parsed result beside it. Already holding a result blob? `claude.ParseStructured[Triage](out)` is the decode half on its own.

#### Sessions

`claude.Start(dir, opts)` launches one long-lived `claude` process (`--input-format stream-json`) that runs many turns:

```go
s, err := claude.Start("/abs/workdir", claude.RunOpts{Name: "triage", ModelID: claude.Sonnet})
defer claude.Close(s)

out, err := claude.Send(s, "Read the failing test.")                     // the turn's result line, as Run returns
parsed, err := claude.SendResult(s, "Now read its fixture.")              // the turn's parsed result, with its own totals
triage, result, err := claude.SendStructured[Triage](s, "Now triage it.") // schema: RunOpts.JsonSchema given to Start
// result.TurnCostUSD (result.OwnTotals) is this turn's own; result.TotalCostUSD is the session's running total
```

`opts` configures the whole session as it would one `Run` (model, `JsonSchema` for every turn, tools, system prompt file, `MaxTurns` per turn, `ResumeSessionID` / `ForkSession`, `ResumeTotals` to seed the session's totals, `Env`, `MCPServers` and `StrictMCPConfig`, and the log writer, stderr, event handler factory and `TempDir` used by each turn); `Prompt` must be empty and `Stream` is implied. Each turn is logged and dumped like one `Run`: a `[start]` line, the stream events, a `[cache]` line with the turn's own figures (and the session's totals, from the second turn or when resuming with `ResumeTotals`), and debug files under its own stamp. One turn runs at a time: a concurrent `Send` returns `claude.ErrSessionBusy`. A turn the CLI reports as failed is an error, with the CLI's detail from `RunResult.Errors`, and `SendResult` and `SendStructured` return its parsed result beside the error; `SendStructured` on a turn without `structured_output` returns `claude.ErrNoStructuredOutput`; `RunResult.TerminalReason` says how a turn ended. A failed or interrupted turn logs its `[cache]` line.

`claude.Interrupt(s)` asks the CLI to stop the turn in flight (safe from another goroutine); the interrupted `Send` returns an error wrapping `ErrInterrupted` and the session stays usable. `claude.SessionID(s)` is the conversation's id, for `ResumeSessionID`. Once the process is gone (it exited, was killed, or `Close` ran), `Send` returns an error wrapping `claude.ErrSessionEnded`; to carry on, `Start` a new session resuming `SessionID(s)`. `Close` closes the CLI's stdin so it finishes a turn in flight and exits, escalating to SIGINT and then SIGKILL if it takes too long.

#### MCP servers

`RunOpts.MCPServers` gives a run (or each process of a session) MCP servers of your own, so the agent can call their tools mid-run as `mcp__<server>__<tool>`; let it with `AllowedTools` (e.g. `mcp__gh__*` for all of a server's tools, `mcp__gh__get_*` for some):

```go
out, err := claude.Run("/abs/workdir", claude.RunOpts{
    Prompt:       "Triage issue 123 of acme/widgets.",
    ModelID:      claude.Sonnet,
    AllowedTools: []string{"mcp__gh__*"},
    MCPServers: map[string]claude.MCPServer{
        "gh":   {Command: "/abs/gh-mcp", Args: []string{"--read-only"}, Env: map[string]string{"GH_TOKEN": "${GH_TOKEN}"}}, // stdio
        "docs": {Type: "http", URL: "https://docs.example.com/mcp", Headers: map[string]string{"Authorization": "Bearer ${DOCS_TOKEN}"}},
    },
    Env: []string{"GH_TOKEN=" + ghToken, "DOCS_TOKEN=" + docsToken},
})
```

The servers are written in Claude Code's `{"mcpServers": {...}}` shape to a temporary file in the OS temp dir that only the owner can read (mode 0600), passed with `--mcp-config` and removed when the run ends (a session: when its process exits or `Close` runs). They are never logged — the `[start]` line lists their names as `mcp_servers=docs,gh` — nor written to the `TempDir` dumps. The CLI expands `${VAR}` and `${VAR:-default}` in `command`, `args`, `env`, `url` and `headers` from its environment, so the preferred pattern keeps secrets out of the file, as above, with the values in `RunOpts.Env`; mind that a literal `${...}` in a value gets expanded too. Server names may hold letters, digits, `_` and `-` (no `__`, no trailing `_`, so tool names stay unambiguous); a remote server needs a `Type` (`http`, `sse`, ...) next to its `URL`, a stdio one a `Command`. With servers given, `--strict-mcp-config` makes the CLI load only them, never the user's or the project's (`.mcp.json`, `~/.claude.json`, plugins); set `RunOpts.StrictMCPConfig` to `false` to load those as well, or to `true` to load none of them even without servers.

Set `RunOpts.TempDir` to dump each call's settings/prompt/output/error for debugging — files are named `{stamp}-{name}-{kind}` with one stamp per call, the millisecond-precise time followed by the process id and a counter (`20261219-120000.000-4242-000001`), so calls never overwrite each other, even concurrent ones with the same name, and `ls` lists them chronologically.

#### Stream output

With `Stream: true`, every event the CLI emits is logged to the shared writer as **one line, always prefixed `[claude]`** so it stays greppable when interleaved with other terminal output (`grep '^\[claude\]'`). When `RunOpts.Name` is set, the prefix carries it too — `[claude] [<name>]` — so a named run's lines can be filtered by name as well (`grep '^\[claude\] \[triage\]'`); the vocabulary below shows the bare, unnamed form. The vocabulary:

| Line | Meaning |
|---|---|
| `[claude] [thinking] <text>` | Thinking block — trimmed, truncated to 1000 characters |
| `[claude] [text] <text>` | Assistant text — trimmed, truncated to 1000 characters |
| `[claude] [tool] [<Name>] <summary>` | Tool call. Summary for `Bash`/`Read`/`Edit`/`Write`/`Grep`/`Glob` (the command, path or pattern, truncated to 2000 characters); any other tool (or a known tool with empty input) falls back to its raw JSON input, truncated to 2000 |
| `[claude] [tool] [denied] <content>` | A rejected tool call — content trimmed and truncated to 1000 characters; content given as an array of blocks (as MCP tools return it) is its text blocks joined with newlines |
| `[claude] [system] init` | The init handshake, collapsed to a marker |
| `[claude] [system] <raw>` | Any other system subtype (e.g. `rate_limit_event`), passed through raw so nothing operationally interesting is dropped |
| `[claude] [<type>]` / `[claude] [<type>] [<subtype>]` | An event type this library doesn't specially render |
| `[claude] [cache] op=… in=… out=… cache_read=… cache_write=… 1h=… 5m=… cost_usd=…` | Per-run metrics line (both stream and non-stream modes): the run's own figures, cache writes split into 1-hour and 5-minute (`1h` + `5m` = `cache_write`, which holds for a `ResumeTotals` saved by this version from a CLI 2.1.152 or newer), followed by `session_in=… session_out=… session_cache_read=… session_cache_write=… session_1h=… session_5m=… session_cost_usd=…` when the session's totals differ from them (a resume with `ResumeTotals`, a session's later turns). A resumed run without `ResumeTotals` shows the session's running totals |

Malformed lines are skipped silently. This is the human-facing stream; if you need machine-readable events, consume `--output-format stream-json` directly.

## codex

```go
final, result, err := codex.Run("/abs/workdir", codex.RunOpts{
    Name:             "triage",
    Prompt:           "Summarize the open TODOs in this repo.",
    Model:            codex.GPT63Astra,          // empty (codex.Default) = Codex's configured default
    Sandbox:          codex.SandboxReadOnly,     // read-only | workspace-write | danger-full-access
    SkipGitRepoCheck: true,                       // run outside a git repo
    Stream:           true,                        // live [codex] event logging
})
// final is the agent's last message; result.ThreadID, result.Usage,
// result.CostUSD, result.Model, result.Unpriced
```

`RunOpts.Model` is a `codex.Model`. The package has constants for every model Codex's picker lists, current as of 2026-12 (codex-cli 0.179.0): `codex.GPT63Astra`, `GPT62Sol`, `GPT62Astra`, `GPT61Terra`, `GPT61Sol`, `GPT6Astra`, `GPT6Sol`, `GPT6Luna`, `GPT56Sol`, `GPT56Terra`, `GPT56Luna` and `GPT55`. `codex.Models()` returns them in the picker's order, for a UI to list. `codex.Default` (empty) leaves `--model` off. Codex fetches its catalog per account, so yours may differ. The constants are a convenience, not a whitelist: any other model name made of letters, digits, `.`, `_` and `-` is passed through (`Model: "o3"`).

Codex takes a schema *file*, so the `codex` package writes your schema to a temp file for `--output-schema` and decodes the agent's final message (the JSON document) into your type:

```go
triage, result, err := codex.RunStructured[Triage]("/abs/workdir", codex.RunOpts{
    Name: "triage", Prompt: "Triage the failing test.", Sandbox: codex.SandboxReadOnly,
})
```

Codex sends the schema to OpenAI as a *strict* structured output, which needs every property of every object in `required`, `additionalProperties: false` on every object and an object at the root. So, with `RunOpts.OutputSchema` empty, `codex.RunStructured` generates it from `Triage` in `jsonschema.DialectOpenAIStrict`: an optional field (`omitempty`, or a pointer) is nullable, Codex writes `null` for it, and that decodes as the zero value. A type strict mode can't express (a map, an interface, `json.RawMessage`) is an error naming the field before the CLI starts. An `OutputSchema` you set is written exactly as given; `jsonschema.CheckStrict(schema)` reports the first strict violation in it, with its JSON path, without changing it.

Resume a session by passing a prior `result.ThreadID` as `RunOpts.ResumeSessionID`. With `RunOpts.Sandbox` set, a resume passes it as `-c sandbox_mode="<mode>"`, since `codex exec resume` has no `--sandbox` flag.

When `codex exec` fails, the error carries the reason Codex gave, as `codex: exit status 1: <reason>`: the stream's `turn.failed` message, else its last `error` event's that isn't a `Reconnecting...` retry notice, else the last lines of the CLI's stderr (`Error: Not logged in. …`); an API error body is shown as `<code> (<status>): <message>`. The `*exec.ExitError` stays wrapped for `errors.As`. The `RunResult` comes back beside the error, filled in as far as the run got (`ThreadID`, and the usage and cost of what ran; a resumed run that failed before its own turn started, with no `turn.started` in the stream or no new turn in the session file, made no response and gets no usage, no cost and no `[usage]` line), and so does `aclio.Result` (`SessionID`, usage, `CostUSD`) for a Codex run or session turn.

Codex reports tokens, never dollars, and on a resume its `turn.completed` usage is the thread's running total. So after the run, the `codex` package reads the thread's session file (`$CODEX_HOME/sessions/YYYY/MM/DD/rollout-…-<thread id>.jsonl`; `CODEX_HOME` from `RunOpts.Env` if set there, else the process's, else `~/.codex`) and takes the model responses of its last turn, the run's own (for a failed resume, only when a turn has started in the file since before the run). `result.Usage` is their sum, and `result.CostUSD` prices each response at its model's [LiteLLM](https://github.com/BerriAI/litellm) prices (the source `ccusage` uses for Codex), from a snapshot embedded in the package: fresh input, cache reads, cache writes and output each at their own price, and at the `above_272k_tokens` prices for a response with more than 272,000 input tokens. `result.Model` is the last response's model, and the `[codex] [usage] op=… in=… out=… cached=… cache_write=… reasoning=… cost_usd=…` line shows the same, followed by `model=…` and `unpriced=…`. `aclio.Result.CostUSD` is that cost, and `aclio.Result.InputTokens` leaves out the cached and cache-write tokens Codex counts in its `input_tokens` (they are `CachedTokens` and `CacheCreationTokens`), as for Claude, so sums across providers compare. `codex.PriceOf`, `codex.Cost`, `codex.SessionsDir`, `codex.SessionFile`, `codex.LastTurn` and `codex.PriceResponses` do each step on their own. `go generate ./codex` refreshes the price snapshot from LiteLLM. Limits:

- An `--ephemeral` run (`RunOpts.Ephemeral`) writes no session file: its cost is 0 and its usage the stream's, a resumed thread's running total.
- A model LiteLLM has no price for is listed in `result.Unpriced` and costs 0; a response naming no model is priced as `RunOpts.Model` when that is set.
- Priority, flex and batch processing aren't recorded in the session file, so runs are priced at standard rates.
- Multi-agent (subagent) threads may write their usage to other session files, which aren't read.
- A run on a ChatGPT login isn't billed per token: its cost is what the same usage would cost on an API key.

#### Codex configuration overrides

`RunOpts.Config` gives a run Codex settings that have no `RunOpts` field of their own (a custom model provider, provider retries, the workspace-write sandbox's network, ...): a map from a `config.toml` key, as a dotted path, to its value written as TOML. Each entry goes on the command line as `-c <key>=<value>`, sorted by key, on a new run and on a resume alike, before the MCP servers' overrides. `$CODEX_HOME/config.toml` is skipped with `RunOpts.IgnoreUserConfig` (`--ignore-user-config`), but `-c` overrides still apply, so `Config` is the way to give such a run what it would have read from that file:

```go
final, result, err := codex.Run("/abs/workdir", codex.RunOpts{
    Prompt:           "Fix the failing test.",
    IgnoreUserConfig: true,
    Config: map[string]string{
        "model_provider":                         `"orchestrator"`,
        "model_providers.orchestrator.name":      `"Orchestrator OpenAI proxy"`,
        "model_providers.orchestrator.base_url":  `"http://openai-proxy/v1"`,
        "model_providers.orchestrator.env_key":   `"ORCHESTRATOR_OPENAI_API_KEY"`,
        "model_providers.orchestrator.wire_api":  `"responses"`,
        "sandbox_workspace_write.network_access": "true",
    },
    Env: []string{"ORCHESTRATOR_OPENAI_API_KEY=" + key},
})
```

Through `aclio.Request`, set `CodexOpts.Config`: it reaches every Codex run, a session's turns and their resumes included. A key holds letters, digits, `_` and `-`, joined by dots and not starting with `-`; a value is non-empty valid UTF-8 without a newline or NUL; and a key under what `RunOpts` sets itself (`sandbox_mode`, `approval_policy`, `mcp_servers`, `model`) is rejected, so two values never fight. Any of these is an error before the CLI is spawned. Codex itself rejects a key it doesn't know when it starts. The values are never logged (the `[start]` line lists the keys only, as `config=model_provider,model_providers.orchestrator.base_url,…`) nor written to the `TempDir` dumps, but, as with the MCP servers, they are on the command line, visible in the process list: keep secrets in `RunOpts.Env` and name them (`env_key`). `-c` is marked deprecated in Codex.

#### MCP servers on Codex

`RunOpts.MCPServers` gives a run MCP servers of your own, a map from server name to `codex.MCPServer`: `Command`, `Args`, `Env` and `EnvVars` for a stdio server, or `URL`, `Headers`, `EnvHTTPHeaders` and `BearerTokenEnvVar` for a streamable HTTP one (Codex has no SSE transport), plus `EnabledTools` (nil: all of the server's tools) and `StartupTimeoutSec` / `ToolTimeoutSec` (zero: Codex's defaults). The agent calls their tools as `mcp__<server>__<tool>`, as with Claude. Set `RunOpts.IgnoreUserConfig` (`--ignore-user-config`) to keep the user's own servers out:

```go
final, result, err := codex.Run("/abs/workdir", codex.RunOpts{
    Prompt:           "Fill in the form at http://localhost:8080.",
    Sandbox:          codex.SandboxReadOnly,
    IgnoreUserConfig: true,
    MCPServers: map[string]codex.MCPServer{
        "browser": {Command: "/abs/browser-mcp", EnabledTools: []string{"observe", "act"}, ToolTimeoutSec: 900},
        "docs":    {URL: "https://docs.example.com/mcp", BearerTokenEnvVar: "DOCS_TOKEN"},
    },
    Env: []string{"DOCS_TOKEN=" + docsToken},
})
```

`codex exec` has no MCP flag, so each server goes on the command line as `-c mcp_servers.<name>.<key>=<TOML>` overrides, its values written as TOML (strings escaped, arrays, inline tables). `codex exec` can't ask for approval and cancels an MCP tool call needing it, so every server's tools are approved up front (`default_tools_approval_mode="approve"`) and the run gets `-c approval_policy="never"`. The servers are never logged (the `[start]` line lists their names as `mcp_servers=browser,docs`) nor written to the `TempDir` dumps. Server names may hold letters, digits, `_` and `-`, starting with a letter or digit; a server needs exactly one of `Command` and `URL`; anything else is an error before the CLI is spawned. Codex expands no `${VAR}` and starts a stdio server with a cleared environment (`HOME`, `PATH`, `USER` and a few others), plus `Env` and the variables named in `EnvVars`, copied from its own environment, `RunOpts.Env` included; `EnvHTTPHeaders` and `BearerTokenEnvVar` take header values from it too, so secrets can stay off the command line. Through `aclio.Request`, every key of `Request.Env` is named in each shared stdio server's `EnvVars` (unless its `Env` sets that key), as a Claude stdio server would inherit it; `CodexOpts.MCPServers` and the servers given to `codex.Run` are used exactly as given. Limits:

- `-c` is marked deprecated in Codex ("Prefer a dedicated flag or set the key in `config.toml`"), and there is no dedicated flag for MCP servers yet.
- `--ignore-user-config` skips the user's whole `$CODEX_HOME/config.toml`, not only its MCP servers: its default model, reasoning effort, profiles and so on (the login still comes from `CODEX_HOME`); give the run the settings it needs with `RunOpts.Config`, whose `-c` overrides still apply. A project's `.codex/config.toml` and the system config are still loaded, their servers included.
- `approval_policy="never"` covers the whole run whenever there is a server.
- The servers' configuration, `Env` and `Headers` included, is on the command line, visible in the process list: prefer `EnvVars`, `EnvHTTPHeaders` and `BearerTokenEnvVar` for secrets.
- The server process isn't sandboxed: it runs outside the run's sandbox.

## prompt

Templating for prompts built from parameters. It does one thing — substitute `{lower_snake_case}` placeholders — but catches the mistakes an ad-hoc `strings.ReplaceAll` loop ships silently, and renders JSON params two ways at once: **compact** for the model (indentation is pure token spend at the wire) and **indented** for debug dumps (humans read those), byte-identical apart from that whitespace.

```go
type Ticket struct {
    Key     string `json:"key"`
    Summary string `json:"summary"`
}

res, err := prompt.Render(templateText, map[string]prompt.Param{
    "instruction": prompt.Text("Summarize the ticket below."),
    "ticket":      prompt.JSON(Ticket{Key: "ABC-1", Summary: "login is broken"}),
})
// res.LLM   → send to the model (JSON compact):  {"key":"ABC-1","summary":"login is broken"}
// res.Debug → dump for humans (JSON indented)
claude.Run(dir, claude.RunOpts{Prompt: res.LLM /* ... */})
```

`prompt.JSON` encodes any Go value (a `string` becomes a JSON string, a struct a JSON object); to substitute already-encoded JSON you're holding, pass it as `json.RawMessage` (or `[]byte`) and it is validated and re-emitted rather than re-encoded — malformed pre-encoded JSON is a render error. Use `prompt.Text` for text substituted verbatim.

`Render` **errors** on a dead param (a key with no `{key}` in the template — a typo or a stale template), on JSON that won't marshal, or on a zero-value `Param`. Placeholder-shaped tokens that survive substitution are reported in `res.Unreplaced` (not an error — templates legitimately mention `{filter}` in prose); use `prompt.RenderStrict` when you own the template and every placeholder must be bound — it turns any leftover (e.g. a `{tikcet}` typo) into a render-time error instead of a broken prompt shipped to the model.

Substituted values are never re-scanned, so a param whose value contains `{other}` can't smuggle in a second substitution — rendering is order-independent and injection-proof. Only `{lower_snake_case}` matches, so JSON/shell examples in the template (`{"k": 1}`, `${VAR}`) are never touched. It's not a template language (no conditionals, loops, or `text/template`) and depends on nothing but the stdlib.

## jsonschema

```go
schema, err := jsonschema.FromType(Triage{})       // map[string]any, Claude dialect
data, err  := jsonschema.FromTypeJSON(Triage{})    // []byte, ready for --json-schema

data, err  := jsonschema.FromTypeJSONFor(jsonschema.DialectOpenAIStrict, Triage{}) // for --output-schema
data, err  := jsonschema.FromTypeJSONFor(aclio.SchemaDialect(provider), Triage{})  // whichever the provider takes
```

Follows `encoding/json` semantics: tag names, `-` skips, `,string` on a scalar becomes a string, anonymous embedded structs are flattened, unexported fields ignored, and a name several fields share resolves as `encoding/json` resolves it (the shallowest field wins, then a single tagged one; any other tie leaves the name out), so the schema describes exactly the fields `json.Unmarshal` fills in. Extras:

- fields **without** `omitempty` or `omitzero` land in `required` (in the Claude dialect; see [Dialects](#dialects) for strict)
- every object gets `additionalProperties: false`
- a `description:"..."` struct tag becomes the property description
- an `enum:"a,b,c"` struct tag constrains the property to those values, parsed to the field's kind (`enum:"1,2,3"` on an `int` is `[1, 2, 3]`; a value that doesn't parse as an integer, number or boolean is an error), and on a slice or array constrains each element (the enum goes on `items`)
- `time.Time` → `{"type": "string", "format": "date-time"}`, `[]byte` → base64 string, but `[N]byte` → array of integers, a type implementing `encoding.TextMarshaler` (and not `json.Marshaler`) → string, `any`/`json.RawMessage` → unconstrained (in the Claude dialect; an error in the strict one, see [Dialects](#dialects))
- recursive types return an error instead of looping

`jsonschema.Validate(schema, doc)` and `ValidateValue(schema, v)` check a document (or `v`'s `json.Marshal` output) against a schema. `format` is an annotation there, as in draft 2020-12 and Claude's `--json-schema`: it isn't asserted. A generated schema never allows `null` in the Claude dialect, nor in the strict one for a non-pointer field without `omitempty`/`omitzero`, while `encoding/json` writes a nil pointer, slice or map as `null`: for `ValidateValue` to pass, set such fields or tag them `omitempty` in the Claude dialect; in the strict one, set them (a nil pointer is fine), as every property is required there and a zero `omitempty`/`omitzero` field is left out of the document, so it fails with "missing properties". For a type with a pointer-receiver `MarshalText`, pass `ValidateValue` a pointer: `encoding/json` calls that method only on an addressable value, so a value passed by value is written in its plain shape and fails with "want string".

### Dialects

The schema is generated in a `jsonschema.Dialect`, chosen at generation time. `FromType`, `FromTypeJSON`, `FromReflectType` and `UnionOf` generate `DialectClaude`, the dialect Claude's structured outputs accept (closed objects, no recursion, optional fields left out of `required`), so their output feeds straight into `--json-schema` (or an API `output_config.format`). `FromTypeFor`, `FromTypeJSONFor`, `FromReflectTypeFor` and `UnionOfFor` take the dialect as their first argument.

`DialectOpenAIStrict` is what OpenAI's strict structured outputs, and so Codex's `--output-schema`, require:

- every property of every object is in `required`, and every object has `additionalProperties: false`;
- an optional field (`omitempty`, `omitzero`, or a pointer) is nullable instead: a scalar gets `"type": ["string", "null"]` (and so on), an object or array `"anyOf": [<schema>, {"type": "null"}]` with the description beside the `anyOf`, and an `enum` gains `null`;
- the root must be an object.

What strict mode can't express is an error naming the Go field and type: a map (every key must be named, so use a struct), an "anything" schema (interface fields, `json.RawMessage`, types with a custom `MarshalJSON`), a non-object root, and, as in every dialect, recursive types and non-string map keys. The model writes `null` for an optional field, which `encoding/json` decodes as the zero value, the same as an omitted field: a decoded value can't tell the two apart.

`jsonschema.CheckStrict(schema)` checks a schema you wrote against the strict rules (object root, `required` and `additionalProperties: false` on every object, no `{}`, no `allOf`/`not`/`if`/`dependent*`) and reports the first violation with its JSON path, e.g. `Codex (OpenAI strict) needs every property in required at $.properties.data (missing: answer)`. It never changes the schema, and doesn't check OpenAI's size and nesting limits.

### Union schemas for discriminated payloads

For `{type, data}` envelopes where which of `data`'s fields are valid depends on `type` (and a decoder enforces it), `UnionOf` merges several payload structs into one flat, all-optional object schema:

```go
data, err := jsonschema.UnionOf(MouseAction{}, KeyboardAction{}, WaitAction{})
// one object schema holding the union of all fields; same-name fields are
// merged recursively and must agree on type at every depth (else an error
// naming the path, e.g. field "data.x"), descriptions concatenated
```

The merged schema accepts every variant's documents: an `enum` is kept only when every variant has one (its values unioned), a nested struct holds the union of the variants' properties and requires only what all of them require, slice items and map values merge the same way, a keyword such as `format` is kept only when all variants agree on it, and a field that is "anything" (`{}`) in one variant stays anything, though the other variants must still agree on type.

In `DialectOpenAIStrict`, where that flat merge would make the model write every field of every variant, `UnionOfFor` returns an `anyOf` of one closed object per struct instead, each requiring only its own fields. OpenAI refuses an `anyOf` at the root, so nest it in a property (the `data` of the envelope):

```go
data, err := jsonschema.UnionOfFor(jsonschema.DialectOpenAIStrict, MouseAction{}, KeyboardAction{}, WaitAction{})
// {"anyOf": [<MouseAction>, <KeyboardAction>, <WaitAction>]}
```

### Validation

```go
err := jsonschema.Validate(schemaJSON, docJSON)     // raw JSON vs raw JSON
err := jsonschema.ValidateValue(schemaJSON, value)  // any Go value, marshalled then checked
```

Backed by [santhosh-tekuri/jsonschema](https://github.com/santhosh-tekuri/jsonschema) (draft 2020-12). `nil` means valid.

## stream

Every line aclio-go logs for a run first passes through an optional event handler, which returns the lines to write instead. It can rewrite them (prefix included), drop them, or hold them back and write them later. Without a handler, logging is exactly as described above.

```go
// Keep only the latest of a run of thinking_tokens ticks.
func squashThinking() aclio.EventHandler {
    var held []string
    return func(e aclio.Event) []string {
        if _, ok := e.Data.(claudeevent.ThinkingTokensEvent); ok {
            held = e.Lines
            return nil
        }
        out := slices.Concat(held, e.Lines) // on the final KindEnd event, e.Lines is empty: this flushes
        held = nil
        return out
    }
}

aclio.SetEventHandlerFactory(squashThinking)                       // every run
aclio.Run(aclio.Request{EventHandlerFactory: squashThinking, ...}) // one call (also claude.RunOpts / codex.RunOpts.EventHandlerFactory)
```

- **One handler per run.** You pass a factory, called once at the start of each run, so each run's handler keeps its own state and needs no locking. The factory may be called by concurrent runs.
- **Events, in order:** `KindStart` (the `[start]` line), a `KindStream` for each parsed CLI stream line (only when `Stream` is set), `KindUsage` (the `[cache]` / `[usage]` line, when it's logged), and always exactly one `KindEnd`, last, even when the run fails.
- **What an event carries:** `Lines` (exactly what aclio-go would write, prefix included; return them to keep the default), `Provider`, `Name` and `Prefix`, and for stream events `Type`, `Subtype` (for codex `item.*` events, the item's type), `Raw` (the whole line) and, for claude, `Data`: the line decoded into a `claudeevent` type (`AssistantEvent`, `UserEvent`, or a system event such as `InitEvent`, `ThinkingTokensEvent`, `PermissionDeniedEvent` or `UnknownEvent`).
- **What it can't do:** change what a run returns. The result, session id and usage are recorded before the handler sees a line. Lines that aren't valid JSON never reach it.
- A panic in a handler isn't recovered. `SetEventHandlerFactory` is safe to call while runs are in flight; a run keeps the handler it started with.

## terminal

```go
input, err := terminal.ReadLine("> ")
switch {
case errors.Is(err, terminal.ErrInterrupted): // ctrl+c — clean up, don't die
case errors.Is(err, io.EOF):                  // ctrl+d on empty line / closed stdin
}
```

Runs the terminal in raw mode for the duration of one submission: enter sends, shift+enter inserts a newline (kitty keyboard protocol and xterm modifyOtherKeys both supported; other terminals ignore it), bracketed paste inserts multi-line text without sending, backspace edits within the current line. ctrl+c and ctrl+d work in those keyboard modes too, where the terminal sends them as escape sequences (`CSI 99;5u`, `CSI 27;5;99~`) rather than control bytes. Arrows, function keys (CSI and SS3 forms) and other chords are ignored without leaking into the line, and an escape sequence that arrives split across reads (over ssh, say) is waited for (up to 200 ms after its ESC, on unix) rather than taken for a lone ESC. Falls back to a plain buffered read when stdin isn't a TTY.

## Interrupts

Agentic CLIs grab the controlling terminal even in print mode — they disable ISIG, so a ctrl+c is swallowed for your whole process group while the child runs. To stay interruptible, aclio-go runs the child **detached in its own session** (unix) / process group (windows), then installs a guard for the child's lifetime. On SIGINT/SIGTERM the guard reaps the child's whole tree — a polite SIGINT first, then SIGKILL after a short grace window (a second ctrl+c skips the wait) — and the in-flight `Run` call **returns an error wrapping `ErrInterrupted`** (exported as `aclio.ErrInterrupted` / `claude.ErrInterrupted` / `codex.ErrInterrupted` — all the same value). It does *not* exit your process: deferred cleanup runs, and one interrupted call is a recoverable error.

A Claude session's `Send` handles ctrl+c differently: the first signal asks the CLI to stop just that turn, and `Send` returns an error wrapping `ErrInterrupted` once it has, with the session still usable. If the CLI hasn't stopped within the grace window, or a second ctrl+c arrives, the CLI is killed and the session ends.

```go
_, err := claude.Run(dir, opts)
if errors.Is(err, claude.ErrInterrupted) { // also aclio.ErrInterrupted / codex.ErrInterrupted
    // an embedding library treats this as recoverable; a CLI front-end
    // typically does its cleanup then os.Exit(130) — the exit decision
    // belongs to the binary, not this library.
}
```

**Windows caveat:** there's no session-wide kill via a negative pid and no way to deliver a polite ctrl+c to another group, so on windows the guard skips the grace window and immediately hard-terminates the **direct child only** — grandchildren the CLI spawned may survive. Unix sends the polite SIGINT, waits the grace, then reaps the whole session.

## Requirements

- Go 1.25+
- The relevant CLI on `PATH`: `claude` for the `claude` package, `codex` for the `codex` package (the root `aclio` package needs whichever providers you actually invoke). `jsonschema` and `terminal` have no external dependency.

## Versioning & releases

[SemVer](https://semver.org), tracked in the `VERSION` file, with a [Keep a Changelog](https://keepachangelog.com) `CHANGELOG.md`. Merges to master tag `v{VERSION}` and publish a GitHub release with that version's changelog entry; CI enforces the version bump and changelog format on every PR.

Pre-1.0: the API may still move between minor versions.

## License

MIT
