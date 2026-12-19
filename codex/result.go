package codex

// RunResult is the outcome of a `codex exec` invocation, assembled from the
// JSONL event stream and the thread's session file.
type RunResult struct {
	// ThreadID is Codex's session id (from thread.started); pass it back as
	// RunOpts.ResumeSessionID to continue the conversation.
	ThreadID string `json:"thread_id"`
	// FinalText is the agent's last message — the final answer, or the JSON
	// document when an output schema was supplied.
	FinalText string `json:"final_text"`
	// Usage is the run's own token usage, summed over its model responses
	// from the thread's session file (see LastTurn), so a resumed run's
	// isn't the thread's running total. Without a session file (an
	// --ephemeral run, or one Codex didn't write) it is turn.completed's, as
	// the stream reports it: the thread's running total on a resume.
	Usage Usage `json:"usage"`
	// CostUSD is the run's cost: each model response priced at LiteLLM's
	// prices for its model (see Cost). Codex reports no cost itself, so this
	// is zero without a session file, and leaves out the responses of the
	// models in Unpriced. Priority, flex and batch processing aren't
	// recorded, so runs are priced at standard rates; a run on a ChatGPT
	// login isn't billed per token, and this is what the same usage would
	// cost on an API key.
	CostUSD float64 `json:"cost_usd"`
	// Model is the model of the run's last response, from the session file;
	// empty without one.
	Model string `json:"model,omitempty"`
	// Unpriced lists the run's models LiteLLM has no price for ("" for a
	// response naming none); they add nothing to CostUSD.
	Unpriced []string `json:"unpriced,omitempty"`

	// The failure Codex reported in the stream, for the error a failed run
	// returns (see streamFailure): turn.failed's message, the last error
	// event's that isn't a retry notice.
	turnFailed, streamError string
	// turnStarted is whether the stream reached turn.started. Codex writes
	// the turn's task_started to the session file before it reports it, so
	// a failed resumed run that didn't reach it has no turn of its own there.
	turnStarted bool
}

// Usage mirrors the `usage` block on Codex's turn.completed event, and on its
// session file's token_usage_record lines. InputTokens includes
// CachedInputTokens and CacheWriteInputTokens; OutputTokens includes
// ReasoningOutputTokens.
type Usage struct {
	InputTokens           int `json:"input_tokens"`
	CachedInputTokens     int `json:"cached_input_tokens"`
	CacheWriteInputTokens int `json:"cache_write_input_tokens"`
	OutputTokens          int `json:"output_tokens"`
	ReasoningOutputTokens int `json:"reasoning_output_tokens"`
}
