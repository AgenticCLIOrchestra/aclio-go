package claude

import (
	"encoding/json"
	"fmt"
)

// RunResult mirrors the claude CLI's result blob (--output-format json, or
// the final stream-json event).
type RunResult struct {
	Type          string  `json:"type"`
	Subtype       string  `json:"subtype"`
	IsError       bool    `json:"is_error"`
	DurationMs    int     `json:"duration_ms"`
	DurationApiMs int     `json:"duration_api_ms"`
	NumTurns      int     `json:"num_turns"`
	Result        string  `json:"result"`
	StopReason    *string `json:"stop_reason"`
	SessionID     string  `json:"session_id"`
	TotalCostUSD  float64 `json:"total_cost_usd"`
	// StructuredOutput is structured_output decoded into a map, its numbers
	// float64 as encoding/json makes them, so an integer above 2^53 is
	// rounded. Decode StructuredOutputRaw (or use Structured or
	// ParseStructured, which do) to keep it exact.
	StructuredOutput map[string]any `json:"structured_output"`
	// StructuredOutputRaw is structured_output exactly as the CLI printed
	// it, filled in by ParseResult; empty when the result has none.
	StructuredOutputRaw json.RawMessage `json:"-"`
	Usage               Usage           `json:"usage"`
	UUID                string          `json:"uuid"`
	// TerminalReason says how the turn ended, e.g. "completed", or an
	// "aborted_*" value when it was interrupted.
	TerminalReason string `json:"terminal_reason"`
	// Errors is the CLI's own error detail on a failed result, kept raw.
	Errors json.RawMessage `json:"errors,omitempty"`
	// TurnCostUSD is the cost of this run or turn alone: OwnTotals.CostUSD.
	// From Send and SendStructured, it is TotalCostUSD (the session's running
	// total) less the session's cost before the turn. From a Run, it is
	// TotalCostUSD less the cost in RunOpts.ResumeTotals when those are given
	// (RunStructured applies them; after Run and ParseResult, SplitTotals
	// does), otherwise TotalCostUSD, which for a resumed or forked Run is the
	// session's running total.
	TurnCostUSD float64 `json:"-"`
	// OwnTotals is this run's or turn's own cost and token counts; see
	// TurnCostUSD for how they are worked out, and Totals for why they differ
	// from TotalCostUSD and Usage, which are kept as the CLI reports them.
	OwnTotals Totals `json:"-"`
	// SessionTotals is the session's running totals as of this result, the
	// earlier runs included: pass it as RunOpts.ResumeTotals when resuming
	// the session.
	SessionTotals Totals `json:"-"`
}

// Usage mirrors the relevant fields from the CLI's `usage` block in the
// `result` event. The CLI populates `cache_creation` with the per-TTL-tier
// split so we can see whether the prompt prefix landed in the 1h or 5m tier.
// Like TotalCostUSD, it is kept exactly as the CLI prints it: for a resumed
// or forked Run, the session's running totals, CacheCreation included (see
// Totals); for a session turn, the turn's own. OwnTotals and SessionTotals
// carry the figures split into the run's own and the session's.
type Usage struct {
	InputTokens              int           `json:"input_tokens"`
	OutputTokens             int           `json:"output_tokens"`
	CacheReadInputTokens     int           `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int           `json:"cache_creation_input_tokens"`
	CacheCreation            CacheCreation `json:"cache_creation"`
}

type CacheCreation struct {
	Ephemeral1hInputTokens int `json:"ephemeral_1h_input_tokens"`
	Ephemeral5mInputTokens int `json:"ephemeral_5m_input_tokens"`
}

// ParseResult decodes a claude CLI result blob. Its OwnTotals and
// SessionTotals are both the figures the CLI reports, as for a Run without
// ResumeTotals; SplitTotals works them out given those.
func ParseResult(s string) (*RunResult, error) {
	var result RunResult
	if err := json.Unmarshal([]byte(s), &result); err != nil {
		return nil, err
	}
	var raw struct {
		StructuredOutput json.RawMessage `json:"structured_output"`
	}
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return nil, err
	}
	result.StructuredOutputRaw = raw.StructuredOutput
	return withTotals(&result, nil), nil
}

// Structured decodes the structured_output of a claude CLI result blob into
// dst, straight from the CLI's JSON, so numbers keep their full precision. A
// result without structured_output decodes as null, as before: a struct dst
// is left as it is.
func Structured(cliOutput string, dst any) error {
	parsed, err := ParseResult(cliOutput)
	if err != nil {
		return fmt.Errorf("parsing claude output: %w", err)
	}
	return decodeStructured(parsed, dst)
}

// decodeStructured decodes r's raw structured_output into dst, a missing one
// as null.
func decodeStructured(r *RunResult, dst any) error {
	raw := r.StructuredOutputRaw
	if len(raw) == 0 {
		raw = json.RawMessage("null")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("unmarshalling structured output: %w", err)
	}
	return nil
}
