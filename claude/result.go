package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/agenticcliorchestra/aclio-go/internal/cliexec"
)

// ErrNoStructuredOutput is returned (wrapped, with the result's subtype and
// text) by Structured, ParseStructured, RunStructured and SendStructured when
// the CLI's result has no structured_output, absent or null: the model
// answered in plain text (e.g. it declined), or the CLI ran without the
// schema. Claude Code documents such a result as a failed structured run,
// even with subtype "success".
var ErrNoStructuredOutput = errors.New("claude result has no structured_output")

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
	// float64 as encoding/json makes them. The CLI itself emits numbers as
	// doubles, so an integer above 2^53 is already rounded in its output: put
	// such values in string fields in the schema. StructuredOutputRaw has the
	// JSON as printed.
	StructuredOutput map[string]any `json:"structured_output"`
	// StructuredOutputRaw is structured_output exactly as the CLI printed
	// it, filled in by ParseResult: empty when the result has no
	// structured_output key, the literal `null` when the CLI printed null.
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
	type plain RunResult
	// One decode: the outer structured_output shadows the embedded map field,
	// so it is captured raw and decoded into the map from there.
	aux := struct {
		*plain
		StructuredOutput json.RawMessage `json:"structured_output"`
	}{plain: (*plain)(&result)}
	if err := json.Unmarshal([]byte(s), &aux); err != nil {
		return nil, err
	}
	if len(aux.StructuredOutput) > 0 {
		if err := json.Unmarshal(aux.StructuredOutput, &result.StructuredOutput); err != nil {
			return nil, err
		}
	}
	result.StructuredOutputRaw = aux.StructuredOutput
	return withTotals(&result, nil), nil
}

// Structured decodes the structured_output of a claude CLI result blob into
// dst. A result without structured_output (absent or null) is an error
// wrapping ErrNoStructuredOutput, dst left untouched.
func Structured(cliOutput string, dst any) error {
	parsed, err := ParseResult(cliOutput)
	if err != nil {
		return fmt.Errorf("parsing claude output: %w", err)
	}
	return decodeStructured(parsed, dst)
}

// decodeStructured decodes r's structured_output into dst straight from the
// CLI's JSON as printed, or, when r has none (absent or null), returns an
// error wrapping ErrNoStructuredOutput with r's subtype and text (truncated)
// for context.
func decodeStructured(r *RunResult, dst any) error {
	raw := r.StructuredOutputRaw
	if len(raw) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		detail := r.Subtype
		if text := strings.TrimSpace(r.Result); text != "" {
			if detail != "" {
				detail += ": "
			}
			detail += cliexec.Truncate(text, cliexec.MaxText)
		}
		if detail == "" {
			return ErrNoStructuredOutput
		}
		return fmt.Errorf("%w (%s)", ErrNoStructuredOutput, detail)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("unmarshalling structured output: %w", err)
	}
	return nil
}
