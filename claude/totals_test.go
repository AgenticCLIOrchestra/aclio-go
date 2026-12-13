package claude

import (
	"math"
	"testing"
)

// The results of three runs on one session, the first new and the next two
// resuming it, each reporting the session's running totals: the cost, output
// and cache read figures are Claude Code 2.1.346's, the others made up.
var resumedRuns = []string{
	`{"type":"result","session_id":"S","total_cost_usd":0.00264,"usage":{"input_tokens":10,"output_tokens":569,"cache_read_input_tokens":18957,"cache_creation_input_tokens":2000,"cache_creation":{"ephemeral_1h_input_tokens":1500,"ephemeral_5m_input_tokens":500}}}`,
	`{"type":"result","session_id":"S","total_cost_usd":0.00511,"usage":{"input_tokens":20,"output_tokens":573,"cache_read_input_tokens":37914,"cache_creation_input_tokens":2600,"cache_creation":{"ephemeral_1h_input_tokens":2000,"ephemeral_5m_input_tokens":600}}}`,
	`{"type":"result","session_id":"S","total_cost_usd":0.00543,"usage":{"input_tokens":30,"output_tokens":577,"cache_read_input_tokens":68260,"cache_creation_input_tokens":2700,"cache_creation":{"ephemeral_1h_input_tokens":2050,"ephemeral_5m_input_tokens":650}}}`,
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
		{CostUSD: 0.00264, InputTokens: 10, OutputTokens: 569, CacheReadTokens: 18957, CacheCreationTokens: 2000, CacheCreation1hTokens: 1500, CacheCreation5mTokens: 500},
		{CostUSD: 0.00247, InputTokens: 10, OutputTokens: 4, CacheReadTokens: 18957, CacheCreationTokens: 600, CacheCreation1hTokens: 500, CacheCreation5mTokens: 100},
		{CostUSD: 0.00032, InputTokens: 10, OutputTokens: 4, CacheReadTokens: 30346, CacheCreationTokens: 100, CacheCreation1hTokens: 50, CacheCreation5mTokens: 50},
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
		sum.CacheCreation1hTokens += own.CacheCreation1hTokens
		sum.CacheCreation5mTokens += own.CacheCreation5mTokens
		if own.CacheCreation1hTokens+own.CacheCreation5mTokens != own.CacheCreationTokens {
			t.Errorf("run %d: own 1h + 5m = %d, want cache writes %d", i+1, own.CacheCreation1hTokens+own.CacheCreation5mTokens, own.CacheCreationTokens)
		}
		prior = &session
	}
	if math.Abs(sum.CostUSD-0.00543) > 1e-9 || sum.OutputTokens != 577 ||
		sum.CacheCreation1hTokens != 2050 || sum.CacheCreation5mTokens != 650 {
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

// A reported cost below prior's (an older CLI starting resumed totals at
// zero, or a process that died before saving them) is the run's own, never a
// negative difference; so are token counts any of which is below prior's.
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

// A cache-write split below prior's counts like any other token figure: the
// reported tokens are the run's own. The cost, above prior's, is still the
// session's running total.
func TestSplitTotalsSplitBelowPrior(t *testing.T) {
	r, err := ParseResult(`{"type":"result","total_cost_usd":0.01,"usage":{"input_tokens":5,"output_tokens":4,"cache_creation_input_tokens":300,"cache_creation":{"ephemeral_1h_input_tokens":0,"ephemeral_5m_input_tokens":300}}}`)
	if err != nil {
		t.Fatal(err)
	}
	prior := &Totals{CostUSD: 0.005, InputTokens: 2, OutputTokens: 3, CacheCreationTokens: 200, CacheCreation1hTokens: 200}
	own, session := SplitTotals(r, prior)
	wantOwn := Totals{CostUSD: 0.005, InputTokens: 5, OutputTokens: 4, CacheCreationTokens: 300, CacheCreation5mTokens: 300}
	wantSession := Totals{CostUSD: 0.01, InputTokens: 7, OutputTokens: 7, CacheCreationTokens: 500, CacheCreation1hTokens: 200, CacheCreation5mTokens: 300}
	if !sameTotals(own, wantOwn) || !sameTotals(session, wantSession) {
		t.Errorf("own = %+v, session = %+v; want %+v, %+v", own, session, wantOwn, wantSession)
	}
}

// The CLI as the orchestrator's QA agent ran it on 12 December 2026
// (ACLIOAPP-10, rounds 1 and 2 of one session): the second round, resuming
// the first's session, reports the session's running cost but its own
// tokens (fewer output tokens than the first round's). Its own cost is the
// difference, $0.2695, which its tokens price at too; it used to be the
// running total, $0.8359, and a run of rounds added the totals up.
func TestSplitTotalsRunningCostOwnTokens(t *testing.T) {
	first, err := ParseResult(`{"type":"result","session_id":"S","total_cost_usd":0.5664,"usage":{"input_tokens":24,"output_tokens":8190,"cache_read_input_tokens":449890,"cache_creation_input_tokens":39070,"cache_creation":{"ephemeral_1h_input_tokens":39070,"ephemeral_5m_input_tokens":0}}}`)
	if err != nil {
		t.Fatal(err)
	}
	_, prior := SplitTotals(first, nil)
	second, err := ParseResult(`{"type":"result","session_id":"S","total_cost_usd":0.8359,"usage":{"input_tokens":16,"output_tokens":3950,"cache_read_input_tokens":455339,"cache_creation_input_tokens":12421,"cache_creation":{"ephemeral_1h_input_tokens":12421,"ephemeral_5m_input_tokens":0}}}`)
	if err != nil {
		t.Fatal(err)
	}
	own, session := SplitTotals(second, &prior)
	wantOwn := Totals{CostUSD: 0.2695, InputTokens: 16, OutputTokens: 3950, CacheReadTokens: 455339, CacheCreationTokens: 12421, CacheCreation1hTokens: 12421}
	wantSession := Totals{CostUSD: 0.8359, InputTokens: 40, OutputTokens: 12140, CacheReadTokens: 905229, CacheCreationTokens: 51491, CacheCreation1hTokens: 51491}
	if !sameTotals(own, wantOwn) || !sameTotals(session, wantSession) {
		t.Errorf("own = %+v, session = %+v; want %+v, %+v", own, session, wantOwn, wantSession)
	}
	if r := withTotals(second, &prior); math.Abs(r.TurnCostUSD-0.2695) > 1e-9 {
		t.Errorf("TurnCostUSD = %v, want the round's own 0.2695", r.TurnCostUSD)
	}
}
