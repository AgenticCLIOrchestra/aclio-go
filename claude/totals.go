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
// Otherwise each own figure is the reported one less prior's, and the session
// totals are the reported ones. A reported figure below prior's (a CLI older
// than 2.1.277, which starts a resumed session's totals at zero, or a
// previous process that died before saving its totals) is taken as the run's
// own, and the session total as prior's plus it, never as a negative
// difference.
func SplitTotals(r *RunResult, prior *Totals) (own, session Totals) {
	reported := reportedTotals(r)
	if prior == nil {
		return reported, reported
	}
	own.CostUSD, session.CostUSD = split(reported.CostUSD, prior.CostUSD)
	own.InputTokens, session.InputTokens = split(reported.InputTokens, prior.InputTokens)
	own.OutputTokens, session.OutputTokens = split(reported.OutputTokens, prior.OutputTokens)
	own.CacheReadTokens, session.CacheReadTokens = split(reported.CacheReadTokens, prior.CacheReadTokens)
	own.CacheCreationTokens, session.CacheCreationTokens = split(reported.CacheCreationTokens, prior.CacheCreationTokens)
	return own, session
}

// splitTurnTotals splits the figures of a session turn's result r, given
// prior, the session's totals before the turn. In stream-json input mode the
// CLI's usage covers only the turn, while total_cost_usd is the session's
// running total (including any spend restored on resume), so only the cost
// is a difference; the session's token totals add the turn's up.
func splitTurnTotals(r *RunResult, prior Totals) (own, session Totals) {
	own = reportedTotals(r)
	own.CostUSD, session.CostUSD = split(r.TotalCostUSD, prior.CostUSD)
	session.InputTokens = prior.InputTokens + own.InputTokens
	session.OutputTokens = prior.OutputTokens + own.OutputTokens
	session.CacheReadTokens = prior.CacheReadTokens + own.CacheReadTokens
	session.CacheCreationTokens = prior.CacheCreationTokens + own.CacheCreationTokens
	return own, session
}

// split is one figure of SplitTotals.
func split[N int | float64](reported, prior N) (own, session N) {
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
