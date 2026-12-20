# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.28.0] - 2026-12-20

### Added
- `codex.RunOpts.Config`, Codex configuration overrides: a key (the dotted path of a `config.toml` setting, e.g. `model_providers.orchestrator.base_url`) to its value written as TOML (`"http://openai-proxy/v1"`, `0`, `true`). Each becomes `-c <key>=<value>`, sorted by key, on a new run and on a resume alike, after `--ignore-user-config` and before the MCP overrides and `--output-schema`. Unlike `$CODEX_HOME/config.toml`, the overrides apply with `IgnoreUserConfig`, so a run that sets it (or gets it from `aclio` with MCP servers) can still get a custom model provider and other settings with no `RunOpts` field of their own
  - checked before the CLI starts: a key is letters, digits, `_` and `-` joined by dots, not starting with `-`; a value is non-empty valid UTF-8 without a newline or NUL; a key under what `RunOpts` already sets (`sandbox_mode`, `approval_policy`, `mcp_servers`, `model`, compared as whole segments, so `model_provider` is allowed) is an error. Error messages name the key, never the value
  - never logged: the `[start]` line lists the keys only (`config=model_provider,…`), and the debug dumps leave `Config` out. The values are still visible in the process list
- `aclio.Request.CodexOpts.Config` is passed through to every Codex run, `RunStructured` and session turns and their resumes included
- README: a "Codex configuration overrides" section, and notes that `Config` is how to give Codex settings when `--ignore-user-config` is on
- Tests: `buildArgs` emits sorted `-c` pairs on a new run and a resume, with `IgnoreUserConfig`, and none without `Config`; bad keys, bad values and reserved keys are rejected without quoting the value; a fake `codex` sees the overrides from `codex.Run` and from `aclio.Run` and a session's first and resumed turns; the `[start]` line names the keys and neither it nor the dumps hold a value

## [0.27.0] - 2026-12-19

### Added
- `claude` constants for every other model ID in Anthropic's model table, back to Claude 2.0:
  - current: `Fable51` (`claude-fable-5-1`), `Mythos52`, `Mythos51`, `Mythos5`, `Opus5`, `Opus47`, `Opus46` and `Sonnet46`
  - deprecated: `MythosPreview` and `Opus45` (`claude-opus-4-5-20251101`)
  - retired: `Opus41`, `Opus4`, `Opus3`, `Sonnet45`, `Sonnet4`, `Sonnet37`, `Sonnet35`, `Sonnet35June` (`claude-3-5-sonnet-20240620`), `Sonnet3`, `Haiku35`, `Haiku3`, `Claude21` (`claude-2.1`) and `Claude20` (`claude-2.0`)

  Existing constants keep their names and values. The retired ones are for reference: the Claude API no longer serves them, so a run on one fails, or newer Claude Code moves the pin to a newer model itself
- Tests: `IsValidModel` accepts every constant; every pinned ID's value is checked, retired ones included

### Changed
- `claude/models.go` lists the pinned IDs by family, newest first. The block comments with versions are gone: each line now ends with the first Claude Code version that supports the model and its npm release date (`// v2.1.284+ (2026-09-28)`), plus `deprecated` or `retired <date>` where it applies. For models older than Claude Code, v0.2.6 (its first release) is a lower bound. The Mythos lines have no version, as Claude Code's changelog never names them as added. The `Model` doc comment and the README explain this

## [0.26.0] - 2026-12-19

### Added
- `codex.Model`, with constants for every model Codex's picker lists, current as of 2026-12 (`codex debug models`, codex-cli 0.179.0): `GPT63Astra` (`gpt-6.3-astra`), `GPT62Sol`, `GPT62Astra`, `GPT61Terra`, `GPT61Sol`, `GPT6Astra`, `GPT6Sol`, `GPT6Luna`, `GPT56Sol`, `GPT56Terra`, `GPT56Luna` (`gpt-5.6-luna`) and `GPT55` (`gpt-5.5`), plus `Default` (empty: `--model` is left off and Codex runs on its configured default). Models that have an upgrade target are included; Codex's internal models are left out. `codex.Models()` returns the constants in the picker's order, a new slice each call. The constants are a convenience, not a whitelist: any model name passing the existing shape check is still accepted. Codex fetches its catalog per account, so an account's models can differ
- Tests: every constant passes the shape check, reaches `buildArgs` as `--model <slug>` and has a price in the embedded `prices.json`; `Default` leaves `--model` off; other model names are still accepted and malformed ones rejected; `Models()` returns the documented order

### Changed
- **Breaking:** `codex.RunOpts.Model` is now a `codex.Model` instead of a `string`, matching `claude.RunOpts.ModelID`. Constants and untyped string literals compile unchanged; a `string` variable needs `codex.Model(s)`. `aclio.Request.Model` stays a plain string
- The README's Codex example used `gpt-5.5-codex`, which is neither in Codex's catalog nor priced (a run on it was reported in `Unpriced` at cost 0); it now uses `codex.GPT63Astra`, and the Codex section describes the constants

## [0.25.0] - 2026-12-19

### Added
- `claude` constants pinning the current model IDs: `Fable52` (`claude-fable-5-2`, Claude Code v2.1.321+), `Opus55` (`claude-opus-5-5`, v2.1.280+), `Sonnet55` (`claude-sonnet-5-5`, v2.1.284+) and `Haiku55` (`claude-haiku-5-5`, v2.1.293+). The previous ones (`Fable5`, `Opus48`, `Sonnet5`, `Haiku45`) stay, unchanged, as those models are still served. The README example now names `claude.Opus55`
- Tests: every pinned constant's ID, and the new constants in `IsValidModel`

## [0.24.5] - 2026-12-19

### Fixed
- An interrupted run's error (`ErrInterrupted`, from Claude and Codex runs and sessions) flattened the child's wait error to text, so `errors.As` didn't find the `*exec.ExitError` its doc, the README and the 0.20.1 entry promise. It now wraps both: `errors.Is(err, ErrInterrupted)` and `errors.As(err, &exitErr)` hold. The message is unchanged
- Truncated log lines and Codex failure reasons were up to 3 characters over their limit: the ellipsis came after the limit's worth of text. The ellipsis now counts, so a Claude or Codex `[text]`, `[thinking]`/`[reasoning]`, `[tool] [denied]` or Codex `[error]` line keeps at most 1000 characters, a tool call's input or Codex `[command]` at most 2000, a Codex error's reason and a failed Claude run's reason at most 1000, and the result text in a Claude `ErrNoStructuredOutput` error at most 1000, as documented
- Tests: the Codex output dump's name for odd and empty names (a regression test; the code already named it right), `errors.As` and `errors.Is` through an interrupt, and truncation's length never above its limit

## [0.24.4] - 2026-12-19

### Fixed
- `jsonschema` generated schemas that contradict what `encoding/json` writes and reads, in both dialects and so for `RunStructured` and `SendStructured` on Claude and Codex: `ValidateValue` rejected a value's own `json.Marshal` output, and a model following the schema wrote JSON that `json.Unmarshal` rejects. Now:
  - a `[N]byte` array is an array of integers (`[1,2,3,4]`), no longer a base64 string; only a `[]byte` slice is one, and not when its element type marshals itself
  - an `enum` tag's values are parsed to the field's kind: `enum:"1,2,3"` on an `int` is `[1,2,3]` (it was `["1","2","3"]`, which no integer matches), on a `float64` numbers, on a `bool` booleans; in the `map[string]any` that `FromType` and `UnionOf` return, the numbers are `json.Number` (the JSON output is unchanged), so a `float32` keeps its 32-bit form and integer enums of `int` and `uint` fields merge; a string, a `,string` scalar or a TextMarshaler keeps strings. On a slice or array the enum goes on `items`, constraining each element, no longer on the array. A value that doesn't parse to the field's kind (or overflows it), or an enum on a struct or map, is now an error naming the field instead of a schema nothing satisfies
  - a type implementing `encoding.TextMarshaler` (value or pointer receiver), and not `json.Marshaler`, is `{"type":"string"}`, as `encoding/json` writes it (`netip.Addr`, or a `type Level int` with `MarshalText`, was an object or an integer)
  - `omitzero` (Go 1.24+) makes a field optional, as `omitempty` does: left out of `required` in the Claude dialect, nullable in the strict one
- The doc comments and README now say that `Validate` doesn't assert `format` (an annotation, as in draft 2020-12 and Claude's `--json-schema`), and that `ValidateValue` expects nil pointer, slice and map fields to be set (or tagged `omitempty`, in the Claude dialect only; in the strict one every property is required, so a zero `omitempty`/`omitzero` field fails, while a nil pointer is fine), as a generated schema never allows the `null` `encoding/json` writes for them in the Claude dialect (nor for a nil slice or map in the strict one)
- The `ValidateValue` doc comment and README now say that for a pointer-receiver `MarshalText` you pass a pointer, as `encoding/json` calls it only on an addressable value
- Tests: a table checking, in both dialects, that each case's `json.Marshal` output validates and decodes back to the value and that the old shape is rejected, the typed enum schemas pinned in both dialects, `omitzero` in the strict dialect, the enum errors, and `UnionOf` merging integer enums

## [0.24.3] - 2026-12-19

### Fixed
- A resumed Codex run (`RunOpts.ResumeSessionID`, and so every `aclio` Codex session turn after the first) that failed before its own turn started was charged the previous run's turn: its `RunResult` (and `aclio.Result`) got that turn's usage, cost and model, with a `[usage]` line, and summing costs across turns counted it twice. `codex.Run` priced the session file's last turn whenever the stream named a thread, but Codex prints `thread.started` before it starts the turn, so a run that died in between (a failed `turn/start`, a network error, ctrl+c) left only earlier turns in the file. A failed resumed run is now priced only when its stream reached `turn.started` and a `task_started` was appended to its session file after the CLI started; otherwise it gets no usage, no cost and no `[usage]` line. Successful runs and new threads are priced as before
- Tests: a failed resume with no `turn.started`, and one with `turn.started` but no new turn in the session file, get nothing; a failed resume whose turn wrote one response is priced for that response only

## [0.24.2] - 2026-12-19

### Fixed
- `terminal.ReadLine` ignored ctrl+c and ctrl+d in the keyboard modes it turns on itself: the kitty form (`CSI 99;5u`) and the xterm modifyOtherKeys form (`CSI 27;5;99~`) were dropped. Both are now decoded: ctrl+c returns `ErrInterrupted`, and ctrl+d returns `io.EOF` on an empty line and is ignored otherwise. Shift is tolerated and the key is compared case-insensitively, so ctrl+shift+c/d (kitty `CSI 99;6u`, xterm `CSI 27;6;67~`) behave the same
- SS3 keys (F1-F4, arrows in application mode) leaked a letter into the line: the whole `ESC O ...` sequence is now consumed, and `ESC O` with nothing after it is alt+shift+o
- An escape sequence split right after its ESC (e.g. a bracketed paste arriving in two reads) was read as a lone ESC and broke the paste. On unix, an ESC with nothing buffered now waits up to 200 ms for the rest. Windows keeps the old lone-ESC behaviour
- Caps lock and num lock no longer break shift+enter, `CSI 13;20u` is no longer read as shift+enter, key-release events are ignored, and a plain character reported as `CSI <code>u` is inserted. Other ctrl and alt chords are still ignored
- Tests: `TestDecodeLine*` and `TestDecodeKey` (every case of the issue plus the ones above, each checking nothing is left over), and `TestReadLineRawPty`, a real pty test including the split paste with a 100 ms pause

## [0.24.1] - 2026-12-19

### Fixed
- A failed Claude run kept nothing it had reported. A streamed `claude.Run` whose CLI exited non-zero after its result line (an `error_max_turns` result and exit 1, say) returned `""`; it now returns that line beside the error, as the non-streamed run already did, and logs its `[cache]` line in both modes. When the result is an error, the error reads `claude: exit status 1: <reason>`, the reason being the result's subtype and its `errors` or `result` text (`error_max_turns: ["Reached maximum number of turns (1)"]`, `success: API Error: …`), rather than a bare `exit status 1`; the exit error stays wrapped, so `errors.As` finds the `*exec.ExitError` and `errors.Is(err, ErrInterrupted)` still holds. `claude.RunStructured` returns the parsed `RunResult` (session id, usage, cost, its totals split by `ResumeTotals`) with the error
- `claude.Send` on a failed or interrupted turn returned `""`; it now returns the turn's result line beside the error, and an interrupted turn logs its `[cache]` line too
- `aclio.Run` and `aclio.RunStructured` on Claude return the `Result` (`SessionID`, usage, `CostUSD`) beside the error whenever the CLI reported a result, as on Codex. The `Result` is still empty when the CLI reported none (it was killed, or never started)
- Tests: `TestRunStreamKeepsResultOnFailure`, `TestRunFailureKeepsResult`, `TestRunFailureResultText`, `TestRunFailureWithoutResult`, `TestRunStructuredFailureKeepsResult`, `TestSessionFailedTurnKeepsResult`, `TestSessionInterruptKeepsResult`, and root-package `TestRunClaudeFailure`, `TestRunStructuredClaudeFailure` and `TestSendClaudeFailure`, with fake `claude` CLIs printing an `is_error` result and exiting 1

## [0.24.0] - 2026-12-19

### Added
- `claudeevent.UserContentBlock.ContentBlocks` and `claudeevent.ToolResultContent`: a tool result whose content is an array of content blocks, as MCP tools (and some built-in tools) return it, keeps its items there (type, and text for `text` items), and `Content` holds the text of its non-blank `text` items joined with `"\n"`; image, document and other items add no text. String content is kept in `Content` as before, with `ContentBlocks` nil

### Fixed
- A Claude user line with a `tool_result` whose content was an array failed `claudeevent.ParseUser` for the whole message, so the stream logged nothing for it and lost the `[tool] [denied]` line of every refused tool call in it, even those with string content, and the handler got the line with nil `Data`. Array content now decodes (a denial with array content logs its joined text), and the blocks of a user message decode one by one: a block that still doesn't match `UserContentBlock` keeps whichever of `Type`, `ToolUseID` and `IsError` decode, and its siblings decode as usual. A message that isn't an object, whose role isn't a string or whose content isn't an array still fails, as before
- `claudeevent.ContentBlock`'s doc said a block of an unknown type kept only `Type`; it keeps whichever of `Text`, `Name`, `Input` and `Thinking` its JSON carries (a `server_tool_use` block keeps `Name` and `Input`)
- Tests: `ParseUser` on array, mixed text and image, empty, absent and `null` content, and on blocks of the wrong shape beside good ones; the renderer logging the denial beside an MCP result and a denial with array content; the handler getting the `UserEvent`; and a `server_tool_use` assistant block

## [0.23.1] - 2026-12-19

### Fixed
- `jsonschema.UnionOf` (and `UnionOfFor(DialectClaude, …)`) merged only the top level of a field several variants share, the first variant's schema winning below it, so the merged schema, and Claude's structured output constrained by it, rejected valid documents of the other variants. Shared fields are now merged recursively: an `enum` only one variant has is dropped (it was kept, in either argument order), a nested struct holds the union of the variants' properties and requires only what all of them require, slice `items` and map values are merged, `format` and any other keyword are kept only when all variants agree on them (`time.Time` merged with `string` is a plain string), descriptions are concatenated at every level, and a field that is "anything" (`{}`) in one variant stays anything, though the other variants must still agree on type. A type disagreement at any depth is an error naming the field path, e.g. `field "data.x"`, `field "l[]"` for slice items, `field "m{}"` for map values, or a struct against a map. Compatible variants without such differences get the same schemas as before; `UnionOfFor(DialectOpenAIStrict, …)` is unchanged
- Tests: variants differing in a nested struct, an enum, a slice's items format and an "anything" field, validated against both argument orders; the merged schema map (dropped `enum` and `format`, merged nested properties, intersected `required`); nested type conflicts naming their path, and an "anything" variant first, middle or last never hiding a type conflict among the others

## [0.23.0] - 2026-12-19

### Added
- `claude.ErrNoStructuredOutput`, returned (wrapped, with the result's subtype and `result` text) when a structured run's or turn's result has no `structured_output`
- `claude.CloseReport(s)`: `Close` that also reports whether the CLI exited by itself (clean) or had to be signalled
- `claude.SendResult(s, prompt)`: one session turn's parsed `RunResult` (its own figures in `OwnTotals` and `TurnCostUSD`, the session's in `SessionTotals`), without decoding `structured_output`

### Fixed
- A Claude result without `structured_output` (absent or `null`: the model answered in plain text, e.g. it declined, or the CLI ran without the schema) decoded as a zero value with a nil error. `claude.Structured`, `ParseStructured`, `RunStructured` and `SendStructured`, and through them `aclio.RunStructured` and `SendStructured` on Claude, now return an error wrapping `claude.ErrNoStructuredOutput`, as Claude Code documents such a result as a failed structured run even with subtype `success`. The parsed result comes back beside the error, and on `aclio` the `Result` (session id, cost); `Structured` leaves `dst` untouched. An empty object (`{}`) still decodes
- `aclio.SendStructured` after `Send` on a Claude session never gave the schema to the `claude` process `Send` had started without one, so the turn had no `structured_output`. When the first `SendStructured` fixes the schema while such a process runs, the process is now closed (stdin closed, so the CLI saves the session's totals; if it had to be signalled instead, nothing was saved and the next process restores the older totals) and the turn resumes the conversation in a new one started with `--json-schema`, as the README and `StartSession` doc promised. Its totals are seeded with the closed process's, so each turn's cost stays its own, and a process started after a later death restores those. The schema then applies to every later turn, `Send`'s included (as it already did on Codex)
- A failed Claude session turn lost its cost: `aclio.Send` and `SendStructured` now return the turn's `Result` beside the error when the CLI reported a result (a failed or interrupted turn, or one without `structured_output`), as on Codex, and `claude.SendStructured` its parsed result. `aclio.Send` on Claude no longer goes through structured decoding (it uses `claude.SendResult`)
- Tests: `TestStructuredOutputMissing` (absent, `null` and empty `structured_output`), `TestSessionNoStructuredOutput`, and root-package `TestSendStructuredAfterSendClaude` (with a fake `claude` that answers with `structured_output` only when started with `--json-schema` and saves its totals on a normal exit), `TestRunStructuredClaudeNoStructuredOutput` and `TestSendStructuredClaudeNoStructuredOutput`; `TestRunResumeTotalsNeedResume`'s fake result now has a `structured_output`

## [0.22.1] - 2026-12-19

### Fixed
- `codex.RunOpts.ResumeSessionID` (and so `aclio.Request.ResumeID` on Codex, and a Codex session's thread id) went into `codex exec resume <id>` unchecked, so a value starting with `-` was parsed as a flag: `--last` resumed the newest session instead of the one asked for, and a global flag such as `--dangerously-bypass-approvals-and-sandbox` was applied, Codex then taking the stdin `-` as the id, finding no such thread and silently starting a new, unsandboxed one. The id (Codex takes a thread id or a thread name there, and both still work) must now not start with a dash or contain a control character, either being `invalid resume session id: "<id>"` before the CLI starts, from `codex.Run` and `RunStructured`, and `aclio.Run`, `RunStructured`, `Send` and `SendStructured`. A well-formed id Codex doesn't know still starts a new thread, as before
- Tests: `TestBuildArgsResumeID` (refuses `--last`, `-x`, `-`, the bypass flag and control characters; accepts a real thread id and names such as `fix login`), and root-package `TestCodexBadResumeID` with a fake `codex`, checking `Run` and a session's `Send` fail without starting it

## [0.22.0] - 2026-12-19

### Fixed
- Claude structured output is now decoded straight from the CLI's JSON as printed, no longer from a map re-encoded into JSON. `claude.Structured`, `ParseStructured`, `RunStructured` and `SendStructured` (and so `aclio.RunStructured` and `SendStructured` on Claude) do this; a `json.RawMessage` target gets the bytes as the CLI printed them, no longer re-sorted and rewritten. A result without `structured_output` still decodes as the zero value without error. The CLI itself emits numbers as doubles, so integers above 2^53 are already rounded in its output: use string fields for such values

### Added
- `claude.RunResult.StructuredOutputRaw`, `structured_output` as the CLI printed it, filled in by `ParseResult`. `StructuredOutput` stays a `map[string]any`, unchanged
- Tests: `int64` `2^53+1` and `math.MaxInt64` and `uint64` `math.MaxUint64` through `ParseStructured` and `Structured`, a `json.RawMessage` target keeping the CLI's bytes, a missing or `null` `structured_output`, and `SendStructured` against a fake `claude` printing `2^53+1`

## [0.21.3] - 2026-12-19

### Fixed
- Concurrent Codex runs with the same `Name` and `TempDir` could read each other's output schema: the `--output-schema` file was `{stamp}-{name}-schema.json` with a millisecond-precise stamp, so a run starting in the same millisecond overwrote it before `codex` read it, and Codex silently answered in another run's shape. `codex.Run` (and so `RunStructured`, and `aclio.RunStructured` and `SendStructured` on Codex) now creates the file exclusively with `os.CreateTemp`, as `{stamp}-{name}-{random}-schema.json` (mode 0600), so no other call, in this process or another, can overwrite it
- Debug dumps of same-name calls started in the same millisecond overwrote each other, on Claude and Codex, contrary to `RunOpts.TempDir`'s doc: `cliexec.DebugStamp`, the stamp all of a call's dumps share, is now the millisecond time followed by the process id and a process-wide counter, `20261219-120000.000-4242-000001`, unique per call. The time still comes first, so `ls` lists the dumps chronologically
- Codex's output dump used the raw `RunOpts.Name` in its filename instead of the normalised one, so a name with a `/` or a space lost the dump or named it unlike the call's other dumps; it is now `{stamp}-{name}-output.txt` with the name normalised like the rest
- Tests: `TestRunConcurrentSameNameSchemas`, 20 parallel same-name Codex runs into one `TempDir` with a fake `codex` that echoes the schema file it was given, each reading back its own schema and leaving its own dumps; `TestDebugStampUnique`, `TestWriteSchemaFileSameStampDistinct`, `TestWriteSchemaFileEphemeralCleanup`, and `TestDebugStampFormat` and `TestWriteSchemaFileStampPrefixed` updated for the new names

## [0.21.2] - 2026-12-19

### Fixed
- A Claude session forking a conversation (`ResumeID` with `ClaudeOpts.ForkSession`) could write into the conversation it was asked to fork: when its claude process died before the fork's first result, the new process resumed `ResumeID` without `--fork-session` and the turn went into the caller's conversation, which `SessionID` then reported. This happened on the automatic retry and on the next `Send` after a first turn that failed without a result. The session now forks `ResumeID` again (`--resume <ResumeID> --fork-session`) on every new process until a turn has reported the fork's own id, and resumes that fork after it. A fork whose process died first is abandoned and the turn sent on a new fork
- Tests: with a fake `claude` recording each start's arguments, a forked session whose process dies on the first turn, dies after the first turn, and fails its first turn twice

## [0.21.1] - 2026-12-19

### Fixed
- `jsonschema` resolved embedded struct fields by declaration order, the last field declared with a JSON name winning, so a schema could describe another field than the one `encoding/json` decodes into, in both dialects and so for `RunStructured` and `SendStructured` on Claude and Codex. It now resolves them as `encoding/json` does: the shallowest field wins whatever the order (an outer `Note string ,omitempty` declared before an embedded `Note int` is an optional string, no longer a required integer), at the same depth a single tagged field wins over untagged ones, and any other tie leaves the name out of the schema, as `encoding/json` drops it. Each field is required, or nullable in the strict dialect, by its own tag. Types without such conflicts get the same schemas as before
- A struct embedding itself (`type Node struct{ *Node; X int }`, or two structs embedding each other through pointers) overflowed the stack; each embedded struct type is now walked once, as in `encoding/json`
- A field reached through an embedded pointer to an unexported struct type is left out (it still shadows deeper fields), as `json.Unmarshal` can't set it; an unexported embedded struct with a tag name (``inner `json:"in"` ``) is now its one property, as `encoding/json` encodes and decodes it; a tag name `encoding/json` rejects falls back to the Go field name; and `,string` on a slice, struct or other non-scalar, which `encoding/json` ignores, no longer turns the field into a string
- Tests: each embedded-field case in both dialects, its properties checked against what `json.Unmarshal` fills in (outer field before and after the embedded one, a same-depth conflict, tagged over untagged, shadowing through two levels, a named embedded struct, self-embedding, an embedded pointer to an unexported struct, a struct embedded twice), and a pin of today's schemas for a type without conflicts

## [0.21.0] - 2026-12-19

### Added
- `jsonschema.Dialect`, chosen at generation time: `DialectClaude`, today's output byte for byte and the default (`FromType`, `FromTypeJSON`, `FromReflectType` and `UnionOf` generate it), and `DialectOpenAIStrict`, the form OpenAI's strict structured outputs, and so `codex exec --output-schema`, require. `FromTypeFor`, `FromTypeJSONFor`, `FromReflectTypeFor` and `UnionOfFor` take the dialect. In the strict dialect every property of every object is in `required` (present even when empty) and every object has `additionalProperties: false`; an optional field (`omitempty`, or a pointer) is nullable instead: a scalar's `type` gains `"null"`, an object or array becomes `anyOf [<schema>, {"type": "null"}]` with its `description` beside the `anyOf`, and an `enum` gains `null`. What strict mode can't express is an error naming the Go field and type: a map, an "anything" schema (interface fields, `json.RawMessage`, types with a custom `MarshalJSON`), a root that isn't an object, and, as before, recursive types and non-string map keys. `UnionOfFor(DialectOpenAIStrict, …)` is an `anyOf` of one closed object per variant, each requiring only its own fields, to be nested in a property since OpenAI refuses a root `anyOf`
- `aclio.SchemaDialect(p)`: `DialectClaude` for Claude, `DialectOpenAIStrict` for Codex, for callers building their own schemas
- `jsonschema.CheckStrict(schema)`, a read-only check of a schema against the strict rules (object root, `required` listing every property and `additionalProperties: false` on every object, no `{}`, no `allOf`, `not`, `if`/`then`/`else`, `dependentRequired`/`dependentSchemas`), reporting the first violation with its JSON path, e.g. `Codex (OpenAI strict) needs every property in required at $.properties.data (missing: answer)`. It isn't run for you: an explicit schema is still sent as given

### Fixed
- Codex structured runs (`aclio.RunStructured`, `aclio.SendStructured`, `codex.RunStructured`) failed whenever the type had an optional field: the generated schema was Claude's dialect, which leaves an `omitempty` field out of `required`, and OpenAI refused it with a 400 `invalid_json_schema` before the model ran. With `Request.JSONSchema` (`RunOpts.OutputSchema`) empty, they now generate in the provider's dialect: `DialectOpenAIStrict` for Codex, `DialectClaude`, unchanged, for Claude (`claude.RunStructured` too). Codex writes `null` for an optional field, which decodes as the zero value, as an omitted field does: callers can't tell the two apart, as before. A type the strict dialect can't express is now an error before the CLI starts on Codex. An explicit schema is sent exactly as given, for both providers
- The README and package doc said `FromTypeJSON`'s output fits `--output-schema`; it fits Claude's `--json-schema`, and `FromTypeJSONFor(DialectOpenAIStrict, …)` Codex's
- Tests: the strict dialect against a pinned schema (required, `omitempty`, pointer, nested, slice, enum and `time.Time` fields) and its errors, the Claude dialect and `UnionOf` pinned byte for byte, `UnionOfFor` strict, `CheckStrict`, `null`s decoding as absent, and root-package tests with a fake `codex` and `claude` checking the schema each CLI receives, generated or explicit

## [0.20.1] - 2026-12-19

### Fixed
- A failed Codex run returned a bare `exit status 1`. `codex.Run` (and `RunStructured`, and `aclio.Run`, `RunStructured`, `Send` and `SendStructured` on Codex) now returns `codex: exit status 1: <reason>`, the reason being the stream's `turn.failed` message, else its last `error` event's that isn't a `Reconnecting...` retry notice, else the last lines of the CLI's stderr (e.g. `Error: Not logged in. …`), Codex's own `<timestamp> ERROR codex_…` log lines used only when there is nothing else. A message that is an API error body is unwrapped to `<code> (<status>): <message>` (e.g. `invalid_json_schema (400): Invalid schema …`), and the reason is truncated to 1000 characters. The exit error stays wrapped, so `errors.As` finds the `*exec.ExitError` and `errors.Is(err, ErrInterrupted)` still holds. Stderr still goes to `RunOpts.Stderr` (or `os.Stderr`) as before, now through a writer that keeps its last lines
- A failed Codex run kept nothing it had reported: `codex.Run` and `RunStructured` now return the `RunResult` with the error, filled in as far as the run got (thread id, and the usage and cost of the responses that ran, from the session file, with a `[usage]` line when there was a thread); it is nil only for an error before the CLI is spawned (an invalid model, say). `aclio.Run`, `RunStructured`, `Send` and `SendStructured` return the `Result` (`SessionID`, usage, `CostUSD`) beside the error, as `RunStructured` does on a parse error now too, and a Codex session takes up a failed turn's thread for its next turn, as a Claude session does
- `TestStreamFailure`, `TestUnwrapAPIError`, `TestStderrTail`, `TestRunError`, `TestRunFailureKeepsReasonAndResult`, `TestRunFailureNotLoggedIn`, `TestRunStructuredFailureKeepsResult`, and root-package `TestRunStructuredCodexFailure` and `TestSendCodexFailure`, with fake `codex` CLIs that exit 1

## [0.20.0] - 2026-12-19

### Changed
- `aclio.Request.Env` reaches a Codex request's (or session's) shared stdio MCP servers, as it does on Claude, where a stdio server inherits the CLI's environment: each of its keys is added to the server's `EnvVars` (`env_vars`), so Codex copies the value from its own environment, which holds `Request.Env`, and only the name goes on the command line. A key the server's `Env` sets to a literal value keeps it, as on Claude; the names are sorted and deduplicated with those from `KEY: "${KEY}"` entries, and a key without a name or not valid UTF-8 is left out. HTTP servers get none (they have no process environment), and `CodexOpts.MCPServers` is used exactly as given. The host's own variables still need `KEY: "${KEY}"` on Codex
- `TestCodexMCPServersRequestEnv`, and a root-package `TestRunMCPServers` with a fake `codex` that records its arguments

## [0.19.0] - 2026-12-19

### Added
- MCP servers on Codex runs: `codex.RunOpts.MCPServers`, a map from server name to the new `codex.MCPServer` (`Command`, `Args`, `Env`, `EnvVars` for a stdio server; `URL`, `Headers`, `EnvHTTPHeaders`, `BearerTokenEnvVar` for a streamable HTTP one; `EnabledTools`, nil meaning all; `StartupTimeoutSec`, `ToolTimeoutSec`). `codex exec` has no MCP flag, so they are passed as `-c mcp_servers.<name>.<key>=<TOML>` overrides, values written as TOML, each server's tools approved up front with `default_tools_approval_mode="approve"`, and the run given `-c approval_policy="never"`: `codex exec` can't ask, and cancels an MCP call needing approval otherwise. They are never logged (the `[start]` line gains `mcp_servers=` with their names only) nor written to the debug dumps. Server names may hold letters, digits, `_` and `-`, starting with a letter or digit; a server needs exactly one of `Command` and `URL`, and args or env with a URL, headers with a command, a negative timeout or a value that isn't valid UTF-8 are an error before the CLI is spawned
- `codex.RunOpts.IgnoreUserConfig` maps to `--ignore-user-config`: Codex doesn't load `$CODEX_HOME/config.toml` (the login still comes from `CODEX_HOME`)
- `aclio.Request.MCPServers` and `StrictMCPConfig` work for Codex requests and sessions, which refused them. The shared servers map to Codex's with every tool enabled; an `sse` server, or another type than stdio and `http`, is an error, Codex having stdio and streamable HTTP only. Codex expands no `${VAR}`, so an `Env` entry `KEY: "${KEY}"` becomes `EnvVars` `KEY`, a header `"${VAR}"` `EnvHTTPHeaders`, an `Authorization` header `"Bearer ${VAR}"` `BearerTokenEnvVar`, and any other `${` is an error rather than sent literally. Strict (nil meaning strict whenever there are servers) is `--ignore-user-config`, Codex's only way to keep the user's own servers out. `Request.CodexOpts.MCPServers`, when set, replaces the shared servers (to narrow tools or set timeouts), and `CodexOpts.IgnoreUserConfig` turns the flag on too
- Known limits, in the README: `-c` is marked deprecated in Codex, with no dedicated MCP flag; `--ignore-user-config` skips the user's whole `config.toml` (default model, reasoning effort, profiles, ...) but not a project's `.codex/config.toml` nor the system config; `approval_policy="never"` covers the whole run whenever there is a server; the servers' configuration, `Env` and `Headers` included, is on the command line, visible in the process list; the server process runs outside the sandbox

## [0.18.0] - 2026-12-19

### Added
- A Codex run's cost: `codex.RunResult.CostUSD`, and so `aclio.Result.CostUSD` for Codex runs (and session turns), which was always 0. Codex reports tokens, never dollars, so after the run `codex.Run` (and `RunStructured`) reads the thread's session file, `$CODEX_HOME/sessions/YYYY/MM/DD/rollout-…-<thread id>.jsonl`, and prices each model response of its last turn at LiteLLM's prices for that response's model (the source `ccusage` uses for Codex): fresh input, cache reads, cache writes and output each at their own price, and at the `above_272k_tokens` prices for a response with more than 272,000 input tokens; a missing cache price falls back to the input price. `CODEX_HOME` comes from `RunOpts.Env` if set there, else the process's (empty is unset, as for Codex), else `~/.codex`; a relative one is the run's directory's
- `codex.RunResult.Model` (the last response's model) and `Unpriced` (the run's models LiteLLM has no price for, which add nothing to the cost; a response naming no model is priced as `RunOpts.Model` when that is set)
- `codex.Usage.CacheWriteInputTokens`, Codex's `cache_write_input_tokens`, which was dropped; `aclio.Result.CacheCreationTokens` is it for Codex runs
- `codex.Price`, `PriceOf`, `Cost`, `TierThreshold`, `SessionsDir`, `SessionFile` (with `ErrNoSessionFile`), `LastTurn`, `Response`, `Priced` and `PriceResponses`, each step on its own. The prices are a snapshot of LiteLLM's OpenAI chat and responses models embedded as `codex/prices.json`; `go generate ./codex` refreshes it
- The `[codex] [usage]` line gains `cache_write=` and `cost_usd=`, then `model=` and `unpriced=` when there are any

### Changed
- A Codex run's `Usage` (and `aclio.Result`'s token counts) is the run's own, summed from its session file: on `codex exec resume`, and so on every Codex `aclio` session turn after the first, `turn.completed` reports the thread's running total, so a resumed run counted every earlier turn again. Without a session file (an `--ephemeral` run) the usage stays the stream's and the cost is 0
- `aclio.Result.InputTokens` for a Codex run leaves out the cached and cache-write tokens Codex counts in its `input_tokens`, as Claude's does, so sums across providers compare; it was Codex's `input_tokens` as is. `codex.Usage.InputTokens` stays as Codex reports it

### Fixed
- A resumed Codex run with `RunOpts.Sandbox` (`aclio.Request.CodexOpts.Sandbox`) set failed with exit status 2, since `codex exec resume` has no `--sandbox` flag: a resume now passes the sandbox as `-c sandbox_mode="<mode>"`. This broke the second turn of every Codex `aclio` session with a sandbox

## [0.17.1] - 2026-12-13

### Fixed
- A resumed one-shot run's own cost is its own again, not the session's running total: `claude.SplitTotals` splits the cost and the token counts each on their own. The CLI reports a resumed run's `total_cost_usd` as the session's running total, but its usage as the run's own (fewer output tokens than the run before, at a higher total cost), and one token count below the prior's made all the figures the run's own, the cost included: each round of a resumed session (e.g. the orchestrator's QA agent, five rounds of one session) then cost the whole session so far, and a caller summing the runs counted the first round five times (one QA run recorded at $5.34 cost $1.66). Now the cost at or above the prior's is a running total, the run's own the difference (below it, the CLI didn't restore the spend and it is the run's own), while the tokens are running totals only when every count is at or above the prior's, else the run's own, as before
- `TestSplitTotalsRunningCostOwnTokens`, from the QA agent's two rounds; `TestSplitTotalsSplitBelowPrior` expects the cost's difference

## [0.17.0] - 2026-12-12

### Added
- MCP servers for a run: `claude.RunOpts.MCPServers` (and `aclio.Request.MCPServers`), a map from server name to `claude.MCPServer` (aliased as `aclio.MCPServer`: `Command`, `Args`, `Env` for a stdio server; `Type`, `URL`, `Headers` for a remote one, as in Claude Code's `mcpServers` JSON), so the agent can call a caller's own tools as `mcp__<server>__<tool>` when `AllowedTools` lets it. They are written to a temporary file in the OS temp dir with mode 0600, passed as `--mcp-config` and removed when the run ends; a session (`claude.Start`, `aclio.StartSession`) writes one for each process it starts and removes it when the process exits or the session is closed. They are never logged (the `[start]` line gains `mcp_servers=` with their names only) nor written to the debug dumps. Server names may hold letters, digits, `_` and `-`, without `__` or a trailing `_`; a remote server needs `Type` with its `URL`, a stdio one `Command`; anything else is an error before the CLI is spawned. The CLI expands `${VAR}` in the values, so secrets can stay in `Env` rather than the file
- `claude.RunOpts.StrictMCPConfig` (and `aclio.Request.StrictMCPConfig`) maps to `--strict-mcp-config`, so the CLI loads only the given servers, none of the user's or the project's; nil means strict whenever `MCPServers` is set
- Both are Claude only for now: an `aclio` Codex request setting either fails rather than running without them

### Fixed
- `AllowedTools` and `DisallowedTools` accept MCP rules for servers named with `-` (`mcp__brave-search__search`) and the `*` wildcard (`mcp__server__*`, `mcp__server__get_*`), which the shape check rejected

## [0.16.0] - 2026-12-12

### Added
- Cache writes by lifetime in the typed totals: `claude.Totals` (and so `aclio.Totals`) has `CacheCreation1hTokens` and `CacheCreation5mTokens`, the 1-hour and 5-minute split of `CacheCreationTokens` from the CLI's `usage.cache_creation`. `SplitTotals` splits them like the other figures, and they join its check for a reported figure below the given one; a session adds them up turn by turn. A `ResumeTotals` with cache writes but no split (saved before this version) leaves the run's own split as the session's whole one, a best effort; a prior saved from a CLI older than 2.1.152, which reported cache writes as 0 when the API gave them only in the split, can make the own split exceed the own cache writes
- `aclio.Result.CacheCreationTokens`, `CacheCreation1hTokens` and `CacheCreation5mTokens`: a Claude run's (or session turn's) own prompt-cache writes and their 1-hour and 5-minute split, from `OwnTotals`; 1-hour writes cost more. Zero for Codex

### Changed
- The `[cache]` line's `1h=` and `5m=` are the run's or turn's own, like `cache_write`, which they add up to; they were the CLI's raw split, the session's running totals on a resumed run. When the session's totals differ, `session_1h=` and `session_5m=` follow `session_cache_write=`. `claude.Usage.CacheCreation` stays as the CLI prints it

## [0.15.0] - 2026-12-12

### Added
- Run figures for resumed Claude sessions: since Claude Code 2.1.277, a run resuming (or forking) a session reports the session's running cost and token counts, the earlier runs included, so `aclio.Result.CostUSD`, the token counts and the `[cache]` line counted each earlier run again on every resume. Pass the resumed session's totals so far as `Request.ResumeTotals` (also `claude.RunOpts.ResumeTotals`), taken from the previous result's new `Result.SessionTotals` (`claude.RunResult.SessionTotals`), and `aclio.Run` / `aclio.RunStructured` / `claude.RunStructured` report the run's own figures (`claude.RunResult.OwnTotals`), with the session's totals for the next resume. New type `claude.Totals` (aliased as `aclio.Totals`) and function `claude.SplitTotals`, which works the figures out after `claude.Run` and `claude.ParseResult`. If any reported figure is below the given one (an older CLI, or a process that died before saving its totals), none were restored and the reported figures count as the run's own, never as a negative difference; a best effort. Ignored without a resume id, and by Codex. Without them, a resumed run's figures are still the session's running totals, as the CLI reports them
- Sessions take them too: `claude.Start` seeds the session's totals from `RunOpts.ResumeTotals`, and `aclio.StartSession` from `Request.ResumeTotals`, so the first turn after a resume costs its own share, not the session's whole earlier spend. When an `aclio` session's process dies, the new one gets the same totals, since the CLI saves a session's totals only when it exits normally

### Changed
- The `[cache]` line shows the run's or turn's own figures, followed by `session_in=… session_out=… session_cache_read=… session_cache_write=… session_cost_usd=…` when the session's totals differ from them (a resume with `ResumeTotals`, a session's later turns)
- `claude.RunResult.TurnCostUSD` is now set for a `Run`'s result too (by `ParseResult`, `ParseStructured` and `RunStructured`), as the run's own cost; it was zero, and its doc comment wrongly said `TotalCostUSD` was already the one call's cost. `TotalCostUSD` and `Usage` stay as the CLI reports them

## [0.14.1] - 2026-12-05

### Changed
- Log lines keep far more: a tool call's input (a Bash command, a path, a Grep or Glob pattern, another tool's raw JSON; Codex's commands) up to 2000 characters, was 150 or 200, so a reader sees what ran; text, thinking, denied tool results and Codex errors up to 1000, was 200. Truncation counts characters, never splitting one, where it cut bytes

## [0.14.0] - 2026-12-05

### Added
- Per-call environment: `Request.Env` (also `claude.RunOpts.Env` / `codex.RunOpts.Env`) holds `KEY=VALUE` entries added to that call's CLI process environment, over the host's; an entry wins over the host's value for the same key. Concurrent calls can now each carry their own API key (e.g. `ANTHROPIC_API_KEY`) without changing the process environment and serializing on it. With Claude sessions, it applies to every process the session starts. Like `LogWriter`, it is a shared field, so it always comes from the `Request`. It is excluded from the settings debug dump. With no entries, the CLI inherits the host's environment as before

## [0.13.0] - 2026-11-21

### Added
- Multi-turn sessions, whatever the provider: `aclio.StartSession(req)`, `aclio.Send`, `aclio.SendStructured[T]`, `aclio.Interrupt`, `aclio.SessionID` and `aclio.CloseSession`, with `aclio.ErrSessionEnded`. The `Request` configures every turn (its `Prompt` must be empty); `ResumeID` picks up an existing conversation. `Result.CostUSD` and the token counts are each turn's own, so they add up across turns. With Claude, the session is one long-lived `claude` process, so later turns skip the process start and transcript reload a resumed `Run` pays; the structured output schema is fixed for the session (`Request.JSONSchema`, or the one the first `SendStructured` generates), and if the process dies, the next turn resumes the conversation in a new one, sending a turn the death cut short once more. With Codex, every turn is a `Run` resuming the previous thread, and `Interrupt` isn't supported
- `claude.Start(dir, opts)`, `claude.Send`, `claude.SendStructured[T]`, `claude.Interrupt`, `claude.SessionID` and `claude.Close`: one long-lived claude CLI process driven over stream-json (`--input-format stream-json`). Each turn is logged and dumped like one `Run`, with its own `[start]` and `[cache]` lines and debug files. `claude.ErrSessionBusy` refuses a concurrent `Send`; `claude.ErrSessionEnded` reports the process is gone. On ctrl+c during `Send`, the CLI is asked to stop the turn and the session stays usable; it is killed if it doesn't stop within the grace window or on a second ctrl+c. Control requests from the CLI are refused, since sessions register no hooks or permission callbacks
- `claude.RunResult.TerminalReason` (how the turn ended, e.g. `completed` or `aborted_*`), `Errors` (the CLI's raw error detail on a failed result) and `TurnCostUSD` (a session turn's own cost; the CLI's `TotalCostUSD` is the session's running total there, and the `[cache]` line's `cost_usd` is the turn's)

## [0.12.0] - 2026-11-14

### Added
- Event handlers: every line aclio-go logs for a run now passes through an optional handler that returns the lines to write instead, so a consumer can rewrite lines (prefix included), drop them, or hold them back and write them later. Set one process-wide with `aclio.SetEventHandlerFactory`, or per call with `Request.EventHandlerFactory` (also `claude.RunOpts.EventHandlerFactory` / `codex.RunOpts.EventHandlerFactory`). Both take a factory, called once at the start of each run, so each run's handler keeps its own state and needs no locking. Like `LogWriter`, a per-call factory replaces the process-wide one, `Request.EventHandlerFactory` always comes from the `Request`, and a run keeps the factory it started with. The field is excluded from the settings debug dump. With no handler set, logging is unchanged
- `stream` package with the handler types: `Handler`, `HandlerFactory`, `Event` and `Kind`. A run's events arrive in order: `KindStart` (the `[start]` line), one `KindStream` per parsed CLI stream line (only when `Stream` is set), `KindUsage` (the `[cache]` / `[usage]` line, when logged), and always exactly one `KindEnd`, last, even when the run fails. Each `Event` carries the lines aclio-go would write (`Lines`, prefix included), `Provider`, `Name` and `Prefix`, and for stream events `Type`, `Subtype` (for codex `item.*` events, the item's type), `Raw` and `Data`. What a run returns (result, session id, usage) is recorded before the handler sees a line, so a handler can't change it. Aliased from the root package as `aclio.Event`, `aclio.EventHandler` and `aclio.EventHandlerFactory`
- `stream/claudeevent` package (previously internal): typed claude stream events (`AssistantEvent`, `UserEvent`, and the system events `InitEvent`, `PermissionDeniedEvent`, `TaskStartedEvent`, `TaskNotificationEvent`, `ThinkingTokensEvent` and `UnknownEvent`) with `ParseAssistant`, `ParseUser` and `ParseSystem`. For claude stream lines, `stream.Event.Data` holds the line already decoded into these types
- `stream.Provider`, a string-based enum with `stream.ProviderClaude` and `stream.ProviderCodex`

### Changed
- `aclio.Provider` is now an alias of `stream.Provider`, and `aclio.Claude` / `aclio.Codex` are the same values as `stream.ProviderClaude` / `stream.ProviderCodex`, so they compare directly with `Event.Provider`. Existing code is unaffected; only reflection now reports the type as `stream.Provider`

## [0.11.3] - 2026-11-14

### Changed
- Claude stream `user` events are now parsed into typed events internally, so `assistant`, `user` and `system` events are all typed. No public API changes, and log output is unchanged

## [0.11.2] - 2026-11-14

### Changed
- Claude stream `assistant` events are now parsed into typed events internally, alongside the `system` events typed in 0.11.1. No public API changes, and log output is unchanged

## [0.11.1] - 2026-11-14

### Changed
- Claude stream `system` events are now parsed into typed events internally (`init`, `permission_denied`, `task_started`, `task_notification` and `thinking_tokens`). Any other subtype is still accepted, with the whole line kept. No public API changes, and log output is unchanged except for one edge case: an `init` line whose fields don't match the expected shape is now logged raw instead of as the `[system] init` marker, so nothing in it is lost

## [0.11.0] - 2026-11-12

### Added
- Per-call stderr for the CLI: `aclio.Request.Stderr`, `claude.RunOpts.Stderr` and `codex.RunOpts.Stderr` send the `claude` / `codex` process's own stderr (its warnings and errors, separate from this library's `[claude]` / `[codex]` log lines) to their own `io.Writer`. nil keeps `os.Stderr`, so nothing changes unless you set it. Like `LogWriter`, `Request.Stderr` always comes from the `Request`; the `Stderr` inside `Request.ClaudeOpts` / `Request.CodexOpts` is ignored. The field is excluded from the settings debug dump

## [0.10.0] - 2026-11-12

### Added
- Per-call log writers: `aclio.Request.LogWriter`, `claude.RunOpts.LogWriter` and `codex.RunOpts.LogWriter` send one call's `[claude]` / `[codex]` log lines to their own `io.Writer`, so concurrent calls no longer have to share a sink. nil keeps the process-wide sink. Like the other shared fields, `Request.LogWriter` always comes from the `Request`; the `LogWriter` inside `Request.ClaudeOpts` / `Request.CodexOpts` is ignored. The field is excluded from the settings debug dump

### Changed
- `aclio.SetLogWriter` is now safe to call while runs are in flight: the process-wide sink is held atomically, and a run keeps the sink it started with. `SetLogWriter(nil)` restores `os.Stderr` (previously the next log line would panic)

### Fixed
- Data race between `aclio.SetLogWriter` and log lines written by in-flight runs

## [0.9.0] - 2026-11-04

### Added
- `claudeinstall` package — opt-in installer for the Claude Code CLI using Anthropic's official native installer (`https://claude.ai/install.sh` with `bash` on macOS/Linux/WSL, `install.ps1` with PowerShell on Windows). `claudeinstall.Ensure(opts)` returns the path of an existing `claude` binary (on `PATH` or in the installer's default `~/.local/bin`) and installs only if none is found; `claudeinstall.Install(opts)` always runs the installer and returns the installed binary's path. `Opts.Version` picks the target (`stable`, `latest`, or a pinned `x.y.z`; blank means latest, validated before any download), `Opts.Output` receives the installer's output (nil defaults to `os.Stderr`)
- `codexinstall` package — the same API for the Codex CLI using OpenAI's official standalone installer (`https://chatgpt.com/codex/install.sh` with `sh`, `install.ps1` on Windows), run with `CODEX_NON_INTERACTIVE=1` so its prompts can't block. `Opts.Version` accepts `latest` or a pinned `x.y.z` (alpha/beta suffixes allowed) and is passed via `CODEX_RELEASE`; the default install directory honors `CODEX_INSTALL_DIR`, else `~/.local/bin` (unix) / `%LOCALAPPDATA%\Programs\OpenAI\Codex\bin` (Windows)
- When `Ensure` or `Install` finds the binary in the installer's default directory, that directory is moved to the front of the current process's `PATH`, so `claude.Run` / `codex.Run` (and `aclio.Run`) find a freshly installed CLI without a new shell. After `Install`, the fresh copy takes precedence over any other copy already on `PATH`
- Neither package is imported by any other package in this module: nothing is downloaded or installed unless a consumer imports one and calls `Ensure` or `Install`

## [0.8.0] - 2026-10-24

### Changed
- Minimum Go version raised to 1.26 (`go` directive bumped from 1.25.0 to 1.26.0); consumers must build with Go 1.26 or newer
- Bumped `golang.org/x/sys` to v0.49.0 and `golang.org/x/term` to v0.47.0 (and the indirect `golang.org/x/text` to v0.43.0)

## [0.7.0] - 2026-08-29

### Changed
- When `RunOpts.Name` is set, every log line for that run is now led by `[claude] [<name>]` / `[codex] [<name>]` instead of the bare `[claude]` / `[codex]` — the start, streaming-event, and completion (`[cache]` / `[usage]`) lines alike — so a named run's output can be filtered by name (e.g. a workflow step) even when several runs interleave on the same `LogWriter`. Runs with a blank `Name` are unchanged (bare `[claude]` / `[codex]`)

## [0.6.0] - 2026-08-29

### Changed
- Bumped `github.com/santhosh-tekuri/jsonschema/v6` to v6.0.3 (and the indirect `golang.org/x/text` to v0.41.0)

## [0.5.0] - 2026-08-28

### Added
- `claude.RunOpts.ForkSession` — maps to `--fork-session`, continuing a resumed conversation under a new session id so the original session is left untouched; carried through the agnostic layer via `Request.ClaudeOpts`. Valid only alongside `ResumeSessionID` (there is no session to fork otherwise) — `buildArgs` rejects it with an error when set without a resume id

## [0.4.1] - 2026-07-28

### Fixed
- Stream mode read stdout through a 10MB-capped `bufio.Scanner`, so one huge stream-json event (e.g. a claude tool_result echoing a lockfile-sized file) aborted an otherwise healthy run with "token too long"; lines are now read through an unbounded reader, and everything after a huge line still streams normally

## [0.4.0] - 2026-07-28

### Added
- `claude.RunOpts.DisallowedTools` — repeated `--disallowedTools` flags with the same shape validation as `AllowedTools`, carried through the agnostic layer via `Request.ClaudeOpts`. The CLI evaluates deny rules before allow rules, and an exact-match rule (no wildcard) matches only that literal command — so denying `Bash(git fetch)` blocks the bare command while an allow rule `Bash(git fetch:*)` still permits argument-carrying invocations

## [0.3.0] - 2026-07-27

### Added
- `[claude] [start]` / `[codex] [start]` log line announcing each spawn — `op=... model=... prompt_chars=...` — pairing with the `[claude] [cache]` / `[codex] [usage]` completion line via the shared op name; the prompt size is an early tell for runaway payload growth. Emitted after arg validation (a start line means a process actually launched), through the shared `LogWriter` like every other line

## [0.2.0] - 2026-07-27

### Added
- Failed `claude`/`codex` calls now dump their error to `{stamp}-{name}-error.txt` (arg-validation and run failures alike), so a call that produced no output still leaves a trace

### Changed
- Debug dumps (`RunOpts.TempDir`) are now timestamp-prefixed — `{stamp}-{name}-{kind}` with one millisecond-precise stamp per call — so repeated calls with the same name never overwrite each other and `ls` lists them chronologically; the codex `--output-schema` file follows the same naming
- The debug/TempDir directory is created lazily on first write instead of dumps being silently dropped when it doesn't exist
- The prompt is blanked in the dumped `settings.json` — it's already saved separately as `{stamp}-{name}-prompt.md`
- `RunOpts.Name` is normalised for dump filenames instead of used raw — lowercased, anything outside `[a-z0-9_-]` mapped to `-`, empty names become `unnamed`; codex's schema-file `sanitize` is folded into this shared rule

## [0.1.3] - 2026-07-25

### Changed
- `codex` package doc now packs the feature list into its first sentence — live JSONL event-stream parsing with opt-in `[codex]` event/usage logging, schema-backed structured output, session resume, detached-session ctrl+c guard — so pkg.go.dev's synopsis (first sentence only) shows the full picture, aligning it with the `claude` package's doc

## [0.1.2] - 2026-07-25

### Fixed
- `internal/cliexec` tests failed to build on Linux: `syscall.Getsid` is only defined on darwin in the stdlib, so the session-detachment test now uses `golang.org/x/sys/unix.Getsid` (available on all unix platforms); `golang.org/x/sys` is promoted to a direct dependency
- Flaky `TestGuardKillsProcessGroup` on Linux: the group-liveness probe ran before PID 1 reaped the SIGKILLed grandchild (a zombie still counts as a group member), so the probe now polls until the group is gone or a deadline passes

## [0.1.1] - 2026-07-25

### Added
- MIT `LICENSE` file (copyright AgenticCLIOrchestra), so the module is recognized as redistributable and pkg.go.dev can display documentation

## [0.1.0] - 2026-07-08

### Added
- Root `aclio` package — a provider-agnostic front door: a `Provider` enum (`Claude`, `Codex`), a shared `Request`/`Result`, and `Run` / `RunStructured[T]` that route to the selected CLI. Provider-only knobs ride along via `Request.ClaudeOpts` / `Request.CodexOpts`; `SetLogWriter` controls logging for all providers
- `claude` package — a controller for the Claude Code CLI (`claude -p`):
  - `Run` with single-shot (`json`) and streaming (`stream-json`) output modes, session resume (`--resume`), turn limits, system prompt files, and shape-validated model IDs and allowed tools
  - `RunStructured[T]` — all-in-one structured output: generates a JSON schema from `T`'s json tags (unless one is supplied), passes it via `--json-schema`, and decodes `structured_output` back into `T`
  - `ParseStructured[T]`, `ParseResult`, and `Structured` for decoding CLI result blobs, including usage and per-TTL-tier cache metrics
  - Greppable, uniformly `[claude]`-prefixed logging of stream events under a documented taxonomy (`[thinking]` / `[text]` / `[tool] [<Name>]` / `[tool] [denied]` / `[system]` / `[<type>]`), every line trimmed and truncated to keep the stream scannable, plus a per-run `[claude] [cache]` metrics line; unknown system/event subtypes are passed through rather than dropped
  - Optional per-call debug dumps of settings, prompt, and output via `RunOpts.TempDir`
- `codex` package — a controller for the Codex CLI (`codex exec`): parses the JSONL event stream into a `RunResult` (thread id, token usage), supports schema-constrained structured output via `--output-schema` (`RunStructured[T]` / `ParseStructured[T]`), sandbox mode, session resume, and `[codex]`-prefixed event/usage logging
- `prompt` package — parameter substitution for prompt templates with dual rendering: `Render` / `RenderStrict` substitute `{lower_snake_case}` placeholders and produce a compact-JSON rendering for the model and an indented-JSON rendering for debug dumps in one pass. `Text` / `JSON` params; fail-fast render-time errors on dead params, unmarshalable JSON, and zero-value params; leftover-placeholder reporting; values are never re-scanned (injection-proof). Runner-agnostic, stdlib only
- `internal/cliexec` — the shared driver machinery: detached (own-session) process spawning so the CLI can't grab the caller's terminal; an interrupt guard that, on SIGINT/SIGTERM, reaps the detached child's whole tree (polite SIGINT, then SIGKILL after a grace window a second ctrl+c cuts short) and makes the in-flight call return an interrupted sentinel rather than exiting the host process — the embedder decides whether to exit; stdout capture and line-streaming; a configurable `LogWriter`; and best-effort debug dumps. The sentinel is exported as `aclio.ErrInterrupted` / `claude.ErrInterrupted` / `codex.ErrInterrupted` (all the same value; branch with `errors.Is`)
- `jsonschema` package:
  - `FromType` / `FromTypeJSON` / `FromReflectType` — JSON Schema generation from Go types following `encoding/json` tag semantics, with `description:"..."` and `enum:"a,b,c"` struct tags, closed objects (`additionalProperties: false`), and required lists derived from `omitempty`
  - `UnionOf` — merges several payload structs into one flat, all-optional object schema for `{type, data}` discriminated unions, unioning enums and concatenating descriptions
  - `Validate` / `ValidateValue` — JSON Schema (draft 2020-12) validation of raw JSON documents or arbitrary Go values
- `terminal` package — raw-mode `ReadLine` with claude-code-like ergonomics: enter sends, shift+enter inserts a newline (kitty keyboard protocol and xterm modifyOtherKeys), bracketed paste inserted verbatim, ctrl+c returns `ErrInterrupted` instead of killing the process, plain buffered fallback for non-TTY stdin
- CI: PR checks (Go build + test, changelog and version validation) and a post-merge release pipeline (git tag, GitHub release with the version's changelog entry, Go proxy trigger)

[0.28.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.27.0...v0.28.0
[0.27.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.26.0...v0.27.0
[0.26.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.25.0...v0.26.0
[0.25.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.24.5...v0.25.0
[0.24.5]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.24.4...v0.24.5
[0.24.4]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.24.3...v0.24.4
[0.24.3]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.24.2...v0.24.3
[0.24.2]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.24.1...v0.24.2
[0.24.1]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.24.0...v0.24.1
[0.24.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.23.1...v0.24.0
[0.23.1]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.23.0...v0.23.1
[0.23.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.22.1...v0.23.0
[0.22.1]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.22.0...v0.22.1
[0.22.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.21.3...v0.22.0
[0.21.3]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.21.2...v0.21.3
[0.21.2]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.21.1...v0.21.2
[0.21.1]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.21.0...v0.21.1
[0.21.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.20.1...v0.21.0
[0.20.1]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.20.0...v0.20.1
[0.20.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.19.0...v0.20.0
[0.19.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.18.0...v0.19.0
[0.18.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.17.1...v0.18.0
[0.17.1]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.17.0...v0.17.1
[0.17.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.16.0...v0.17.0
[0.16.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.15.0...v0.16.0
[0.15.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.14.1...v0.15.0
[0.14.1]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.14.0...v0.14.1
[0.14.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.13.0...v0.14.0
[0.13.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.12.0...v0.13.0
[0.12.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.11.3...v0.12.0
[0.11.3]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.11.2...v0.11.3
[0.11.2]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.11.1...v0.11.2
[0.11.1]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.11.0...v0.11.1
[0.11.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.10.0...v0.11.0
[0.10.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.4.1...v0.5.0
[0.4.1]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.1.3...v0.2.0
[0.1.3]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.1.2...v0.1.3
[0.1.2]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/AgenticCLIOrchestra/aclio-go/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/AgenticCLIOrchestra/aclio-go/releases/tag/v0.1.0
