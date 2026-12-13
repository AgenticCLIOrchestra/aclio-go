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
	// CacheCreation1hTokens and CacheCreation5mTokens split
	// CacheCreationTokens by cache lifetime, 1 hour and 5 minutes, from the
	// CLI's usage.cache_creation; 1-hour writes cost more.
	CacheCreation1hTokens int
	CacheCreation5mTokens int
}

// reportedTotals is the figures r reports, as the CLI printed them.
func reportedTotals(r *RunResult) Totals {
	return Totals{
		CostUSD:               r.TotalCostUSD,
		InputTokens:           r.Usage.InputTokens,
		OutputTokens:          r.Usage.OutputTokens,
		CacheReadTokens:       r.Usage.CacheReadInputTokens,
		CacheCreationTokens:   r.Usage.CacheCreationInputTokens,
		CacheCreation1hTokens: r.Usage.CacheCreation.Ephemeral1hInputTokens,
		CacheCreation5mTokens: r.Usage.CacheCreation.Ephemeral5mInputTokens,
	}
}

// SplitTotals splits the figures of a one-shot Run's result r into the run's
// own and the session's running totals, given prior, the session's totals as
// of its last run (RunOpts.ResumeTotals; nil when unknown or not resuming).
//
// With prior nil, both are the figures r reports: a new session's are the
// run's own, a resumed or forked one's are the session's running totals.
//
// Otherwise the cost and the token counts are split each on their own, since
// the CLI doesn't treat them alike: a resumed run's total_cost_usd is the
// session's running total (the earlier spend restored), while its usage may
// be the session's running totals (as Claude Code 2.1.346 reported them) or
// the run's alone (as later CLIs do: a QA agent's second round reports fewer
// output tokens than its first, at a higher total cost).
//   - The cost: at least prior's, it is the running total, and the run's own
//     is the difference; below prior's, the CLI didn't restore the earlier
//     spend (a CLI older than 2.1.277, or a process that died before saving
//     its totals), and the reported cost is the run's own.
//   - The tokens: if every reported count is at least prior's, they are the
//     running totals, and the run's own are the differences; if any is
//     below, they are the run's own, and the session's are prior's plus them.
//
// This is a best effort: a run whose own token counts all happen to be at or
// above the session's so far can't be told apart from running totals.
// Likewise, a prior with CacheCreationTokens but no 1h/5m split (saved before
// Totals had one) makes the run's own split the session's whole one: the own
// 1h and 5m figures add up to the own CacheCreationTokens only when prior's
// do. A prior saved from a CLI older than 2.1.152 breaks the sum the other
// way: that CLI reported cache_creation_input_tokens as 0 when the API gave
// cache writes only in the nested split, so the own split can exceed the own
// CacheCreationTokens.
func SplitTotals(r *RunResult, prior *Totals) (own, session Totals) {
	reported := reportedTotals(r)
	if prior == nil {
		return reported, reported
	}
	own.CostUSD, session.CostUSD = splitCost(reported.CostUSD, prior.CostUSD)
	runningTokens := reported.InputTokens >= prior.InputTokens &&
		reported.OutputTokens >= prior.OutputTokens &&
		reported.CacheReadTokens >= prior.CacheReadTokens &&
		reported.CacheCreationTokens >= prior.CacheCreationTokens &&
		reported.CacheCreation1hTokens >= prior.CacheCreation1hTokens &&
		reported.CacheCreation5mTokens >= prior.CacheCreation5mTokens
	if runningTokens {
		own.InputTokens = reported.InputTokens - prior.InputTokens
		own.OutputTokens = reported.OutputTokens - prior.OutputTokens
		own.CacheReadTokens = reported.CacheReadTokens - prior.CacheReadTokens
		own.CacheCreationTokens = reported.CacheCreationTokens - prior.CacheCreationTokens
		own.CacheCreation1hTokens = reported.CacheCreation1hTokens - prior.CacheCreation1hTokens
		own.CacheCreation5mTokens = reported.CacheCreation5mTokens - prior.CacheCreation5mTokens
		session.InputTokens = reported.InputTokens
		session.OutputTokens = reported.OutputTokens
		session.CacheReadTokens = reported.CacheReadTokens
		session.CacheCreationTokens = reported.CacheCreationTokens
		session.CacheCreation1hTokens = reported.CacheCreation1hTokens
		session.CacheCreation5mTokens = reported.CacheCreation5mTokens
		return own, session
	}
	own.InputTokens = reported.InputTokens
	own.OutputTokens = reported.OutputTokens
	own.CacheReadTokens = reported.CacheReadTokens
	own.CacheCreationTokens = reported.CacheCreationTokens
	own.CacheCreation1hTokens = reported.CacheCreation1hTokens
	own.CacheCreation5mTokens = reported.CacheCreation5mTokens
	session.InputTokens = prior.InputTokens + own.InputTokens
	session.OutputTokens = prior.OutputTokens + own.OutputTokens
	session.CacheReadTokens = prior.CacheReadTokens + own.CacheReadTokens
	session.CacheCreationTokens = prior.CacheCreationTokens + own.CacheCreationTokens
	session.CacheCreation1hTokens = prior.CacheCreation1hTokens + own.CacheCreation1hTokens
	session.CacheCreation5mTokens = prior.CacheCreation5mTokens + own.CacheCreation5mTokens
	return own, session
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
	session.CacheCreation1hTokens = prior.CacheCreation1hTokens + own.CacheCreation1hTokens
	session.CacheCreation5mTokens = prior.CacheCreation5mTokens + own.CacheCreation5mTokens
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
