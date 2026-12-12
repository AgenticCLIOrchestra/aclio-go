package claude

import (
	"math"
	"testing"
)

// The results of three runs on one session, the first new and the next two
// resuming it, each reporting the session's running totals: the cost, output
// and cache read figures are Claude Code 2.1.346's, the others made up.
var resumedRuns = []string{
	`{"type":"result","session_id":"S","total_cost_usd":0.00264,"usage":{"input_tokens":10,"output_tokens":569,"cache_read_input_tokens":18957,"cache_creation_input_tokens":2000}}`,
	`{"type":"result","session_id":"S","total_cost_usd":0.00511,"usage":{"input_tokens":20,"output_tokens":573,"cache_read_input_tokens":37914,"cache_creation_input_tokens":2600}}`,
	`{"type":"result","session_id":"S","total_cost_usd":0.00543,"usage":{"input_tokens":30,"output_tokens":577,"cache_read_input_tokens":68260,"cache_creation_input_tokens":2700}}`,
}

func sameTotals(a, b Totals) bool {
	cost := math.Abs(a.CostUSD-b.CostUSD) < 1e-9
	a.CostUSD, b.CostUSD = 0, 0
	return cost && a == b
}

// Passing each result's SessionTotals to the next resume gives each run its
// own figures, which add up to the session's.
func TestSplitTotalsChainsResumes(t *testing.T) {
	want := []Totals{
		{CostUSD: 0.00264, InputTokens: 10, OutputTokens: 569, CacheReadTokens: 18957, CacheCreationTokens: 2000},
		{CostUSD: 0.00247, InputTokens: 10, OutputTokens: 4, CacheReadTokens: 18957, CacheCreationTokens: 600},
		{CostUSD: 0.00032, InputTokens: 10, OutputTokens: 4, CacheReadTokens: 30346, CacheCreationTokens: 100},
	}
	var prior *Totals
	var sum Totals
	for i, out := range resumedRuns {
		r, err := ParseResult(out)
		if err != nil {
			t.Fatal(err)
		}
		own, session := SplitTotals(r, prior)
		if !sameTotals(own, want[i]) {
			t.Errorf("run %d: own = %+v, want %+v", i+1, own, want[i])
		}
		if !sameTotals(session, reportedTotals(r)) {
			t.Errorf("run %d: session = %+v, want the reported %+v", i+1, session, reportedTotals(r))
		}
		sum.CostUSD += own.CostUSD
		sum.OutputTokens += own.OutputTokens
		prior = &session
	}
	if math.Abs(sum.CostUSD-0.00543) > 1e-9 || sum.OutputTokens != 577 {
		t.Errorf("own figures add up to %+v, want the session's", sum)
	}
}

// Without prior totals, both are the figures the CLI reports, as ParseResult
// already sets them.
func TestSplitTotalsWithoutPrior(t *testing.T) {
	r, err := ParseResult(resumedRuns[2])
	if err != nil {
		t.Fatal(err)
	}
	own, session := SplitTotals(r, nil)
	if own != reportedTotals(r) || session != own {
		t.Errorf("own = %+v, session = %+v", own, session)
	}
	if r.OwnTotals != own || r.SessionTotals != session || r.TurnCostUSD != r.TotalCostUSD {
		t.Errorf("ParseResult: %+v", r)
	}
}

// Any reported figure below the prior one (an older CLI starting resumed totals
// at zero, or a process that died before saving them) makes all reported figures the run's own, never
// a negative difference.
func TestSplitTotalsBelowPrior(t *testing.T) {
	r, err := ParseResult(`{"type":"result","total_cost_usd":0.001,"usage":{"input_tokens":5,"output_tokens":4,"cache_read_input_tokens":100}}`)
	if err != nil {
		t.Fatal(err)
	}
	prior := &Totals{CostUSD: 0.005, InputTokens: 2, OutputTokens: 500, CacheReadTokens: 50}
	own, session := SplitTotals(r, prior)
	wantOwn := Totals{CostUSD: 0.001, InputTokens: 5, OutputTokens: 4, CacheReadTokens: 100}
	wantSession := Totals{CostUSD: 0.006, InputTokens: 7, OutputTokens: 504, CacheReadTokens: 150}
	if !sameTotals(own, wantOwn) || !sameTotals(session, wantSession) {
		t.Errorf("own = %+v, session = %+v; want %+v, %+v", own, session, wantOwn, wantSession)
	}
}
