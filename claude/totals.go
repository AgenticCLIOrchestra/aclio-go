package claude

// Totals is a set of cost and token figures: a run's (or a session turn's)
// own, or a session's running totals.
//
// Since Claude Code 2.1.277 the CLI saves a session's totals when it exits
// and restores them when a later call resumes or forks the session, so a
// resumed (or forked) Run's total_cost_usd and usage are the session's
// running totals, the earlier runs included. A one-shot Run can't know what
// the session had cost before; pass the previous result's SessionTotals as
// RunOpts.ResumeTotals and the result's OwnTotals are the run's alone.
type Totals struct {
	CostUSD             float64
	InputTokens         int
	OutputTokens        int
	CacheReadTokens     int
	CacheCreationTokens int
}

// reportedTotals is the figures r reports, as the CLI printed them.
func reportedTotals(r *RunResult) Totals {
	return Totals{
		CostUSD:             r.TotalCostUSD,
		InputTokens:         r.Usage.InputTokens,
		OutputTokens:        r.Usage.OutputTokens,
		CacheReadTokens:     r.Usage.CacheReadInputTokens,
		CacheCreationTokens: r.Usage.CacheCreationInputTokens,
	}
}

// SplitTotals splits the figures of a one-shot Run's result r into the run's
// own and the session's running totals, given prior, the session's totals as
// of its last run (RunOpts.ResumeTotals; nil when unknown or not resuming).
//
// With prior nil, both are the figures r reports: a new session's are the
// run's own, a resumed or forked one's are the session's running totals.
// Otherwise, if every reported figure is at least prior's, the CLI restored
// the session's totals: each own figure is the reported one less prior's, and
// the session totals are the reported ones. If any reported figure is below
// prior's, the CLI is taken not to have restored them (a CLI older than
// 2.1.277, which starts a resumed session's totals at zero, or a previous
// process that died before saving its totals): the reported figures are the
// run's own and the session totals are prior's plus them. This is a best
// effort: an older CLI's run that reports every figure at or above prior's
// can't be told apart from a restored one.
func SplitTotals(r *RunResult, prior *Totals) (own, session Totals) {
	reported := reportedTotals(r)
	if prior == nil {
		return reported, reported
	}
	if reported.CostUSD < prior.CostUSD ||
		reported.InputTokens < prior.InputTokens ||
		reported.OutputTokens < prior.OutputTokens ||
		reported.CacheReadTokens < prior.CacheReadTokens ||
		reported.CacheCreationTokens < prior.CacheCreationTokens {
		return reported, Totals{
			CostUSD:             prior.CostUSD + reported.CostUSD,
			InputTokens:         prior.InputTokens + reported.InputTokens,
			OutputTokens:        prior.OutputTokens + reported.OutputTokens,
			CacheReadTokens:     prior.CacheReadTokens + reported.CacheReadTokens,
			CacheCreationTokens: prior.CacheCreationTokens + reported.CacheCreationTokens,
		}
	}
	return Totals{
		CostUSD:             reported.CostUSD - prior.CostUSD,
		InputTokens:         reported.InputTokens - prior.InputTokens,
		OutputTokens:        reported.OutputTokens - prior.OutputTokens,
		CacheReadTokens:     reported.CacheReadTokens - prior.CacheReadTokens,
		CacheCreationTokens: reported.CacheCreationTokens - prior.CacheCreationTokens,
	}, reported
}

// splitTurnTotals splits the figures of a session turn's result r, given
// prior, the session's totals before the turn. In stream-json input mode the
// CLI's usage covers only the turn, while total_cost_usd is the session's
// running total (including any spend restored on resume), so only the cost
// is a difference; the session's token totals add the turn's up.
func splitTurnTotals(r *RunResult, prior Totals) (own, session Totals) {
	own = reportedTotals(r)
	own.CostUSD, session.CostUSD = splitCost(r.TotalCostUSD, prior.CostUSD)
	session.InputTokens = prior.InputTokens + own.InputTokens
	session.OutputTokens = prior.OutputTokens + own.OutputTokens
	session.CacheReadTokens = prior.CacheReadTokens + own.CacheReadTokens
	session.CacheCreationTokens = prior.CacheCreationTokens + own.CacheCreationTokens
	return own, session
}

// splitCost splits a session turn's cost: reported is the CLI's running
// total, prior the session's cost before the turn. Below prior, the CLI is
// taken not to have restored the earlier spend, so reported is the turn's own.
func splitCost(reported, prior float64) (own, session float64) {
	if reported < prior {
		return reported, prior + reported
	}
	return reported - prior, reported
}

// withTotals returns r with OwnTotals, SessionTotals and TurnCostUSD set for
// a one-shot Run resuming from prior (nil when unknown or not resuming).
func withTotals(r *RunResult, prior *Totals) *RunResult {
	r.OwnTotals, r.SessionTotals = SplitTotals(r, prior)
	r.TurnCostUSD = r.OwnTotals.CostUSD
	return r
}
