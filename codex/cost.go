package codex

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Codex reports tokens, never dollars, so a run is priced here: each model
// response the run made, as Codex's session file (rollout) records it, at
// LiteLLM's prices for its model, the source ccusage uses for Codex.

//go:generate go run gen_prices.go

// pricesJSON is a snapshot of LiteLLM's model_prices_and_context_window.json,
// filtered by gen_prices.go to the OpenAI chat and responses models and the
// keys Price reads.
//
//go:embed prices.json
var pricesJSON []byte

// TierThreshold is the input size, in tokens, above which a response is
// priced at a model's AboveTier prices (LiteLLM's *_above_272k_tokens).
const TierThreshold = 272_000

// Price is one model's per-token prices in USD, as LiteLLM lists them. A zero
// AboveTier price means LiteLLM has none, and the base price applies.
type Price struct {
	Input               float64 `json:"input_cost_per_token"`
	CacheRead           float64 `json:"cache_read_input_token_cost"`
	CacheWrite          float64 `json:"cache_creation_input_token_cost"`
	Output              float64 `json:"output_cost_per_token"`
	InputAboveTier      float64 `json:"input_cost_per_token_above_272k_tokens"`
	CacheReadAboveTier  float64 `json:"cache_read_input_token_cost_above_272k_tokens"`
	CacheWriteAboveTier float64 `json:"cache_creation_input_token_cost_above_272k_tokens"`
	OutputAboveTier     float64 `json:"output_cost_per_token_above_272k_tokens"`
}

// prices is the embedded snapshot, decoded once.
var prices = sync.OnceValue(func() map[string]Price {
	var m map[string]Price
	if err := json.Unmarshal(pricesJSON, &m); err != nil {
		panic("codex: embedded prices.json: " + err.Error())
	}
	return m
})

// PriceOf returns model's prices from the embedded LiteLLM snapshot, with an
// "openai/" prefix stripped; false when LiteLLM has no price for it.
func PriceOf(model string) (Price, bool) {
	p, ok := prices()[strings.TrimPrefix(model, "openai/")]
	return p, ok
}

// Cost is the USD cost of one model response's usage at price. Codex's
// InputTokens includes the cached and cache-write tokens, and OutputTokens the
// reasoning ones, so the fresh input is what is left of InputTokens after the
// cache, and reasoning isn't added again. A response with more than
// TierThreshold input tokens is priced at the AboveTier prices where LiteLLM
// has them; a missing cache-read or cache-write price falls back to the input
// price.
func Cost(price Price, usage Usage) float64 {
	input, cacheRead, cacheWrite, output := price.Input, price.CacheRead, price.CacheWrite, price.Output
	if usage.InputTokens > TierThreshold {
		input = orElse(price.InputAboveTier, input)
		cacheRead = orElse(price.CacheReadAboveTier, cacheRead)
		cacheWrite = orElse(price.CacheWriteAboveTier, cacheWrite)
		output = orElse(price.OutputAboveTier, output)
	}
	cacheRead = orElse(cacheRead, input)
	cacheWrite = orElse(cacheWrite, input)

	fresh := max(usage.InputTokens-usage.CachedInputTokens-usage.CacheWriteInputTokens, 0)
	return float64(fresh)*input +
		float64(usage.CachedInputTokens)*cacheRead +
		float64(usage.CacheWriteInputTokens)*cacheWrite +
		float64(usage.OutputTokens)*output
}

// orElse is v, or fallback when v is zero.
func orElse(v, fallback float64) float64 {
	if v == 0 {
		return fallback
	}
	return v
}

// ErrNoSessionFile is returned by SessionFile when no session file (rollout)
// of the thread is found, e.g. for an --ephemeral run.
var ErrNoSessionFile = errors.New("codex: no session file for the thread")

// SessionsDir is the directory Codex writes its session files to for a run
// with env layered over the process's environment (see RunOpts.Env):
// $CODEX_HOME/sessions, with Codex's default of ~/.codex when CODEX_HOME is
// unset or empty. A relative CODEX_HOME is returned as is; Codex resolves it
// against the directory the run is in.
func SessionsDir(env []string) (string, error) {
	home := os.Getenv("CODEX_HOME")
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "CODEX_HOME="); ok {
			home = v // the last entry wins, as for the CLI
		}
	}
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		home = filepath.Join(userHome, ".codex")
	}
	return filepath.Join(home, "sessions"), nil
}

// threadIDRegex is the shape of a thread id; anything else (glob or path
// characters) can't name a session file.
var threadIDRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

// rolloutNameRegex matches a session file's name,
// rollout-<YYYY-MM-DDTHH-MM-SS>-<thread id>.jsonl, or
// rollout-<…>-<thread id>_<rollout id>.jsonl for a reverted thread.
var rolloutNameRegex = regexp.MustCompile(`^rollout-\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}-([A-Za-z0-9-]+)(?:_[A-Za-z0-9-]+)?\.jsonl$`)

// SessionFile finds threadID's session file under dir (see SessionsDir), at
// dir/YYYY/MM/DD/rollout-<time>-<threadID>.jsonl. When several match (a
// reverted thread), the most recently modified is returned. It returns
// ErrNoSessionFile when none matches or threadID isn't a thread id. A
// compressed (.jsonl.zst) file doesn't count: Codex decompresses a session
// file before it appends to it, so a run's own is plain.
func SessionFile(dir, threadID string) (string, error) {
	if !threadIDRegex.MatchString(threadID) {
		return "", ErrNoSessionFile
	}
	matches, err := filepath.Glob(filepath.Join(dir, "*", "*", "*", "rollout-*-"+threadID+"*.jsonl"))
	if err != nil {
		return "", err
	}
	var best string
	var bestTime time.Time
	for _, m := range matches {
		sub := rolloutNameRegex.FindStringSubmatch(filepath.Base(m))
		if sub == nil || sub[1] != threadID {
			continue
		}
		info, err := os.Stat(m)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if best == "" || info.ModTime().After(bestTime) {
			best, bestTime = m, info.ModTime()
		}
	}
	if best == "" {
		return "", ErrNoSessionFile
	}
	return best, nil
}

// Response is one model response of a turn: its model (empty on older
// records that don't name one) and its own usage.
type Response struct {
	Model string `json:"model"`
	Usage Usage  `json:"usage"`
}

// rolloutLine is one line of a session file. Only the lines LastTurn reads
// are decoded: event_msg's task_started, and token_usage_record.
type rolloutLine struct {
	Type    string `json:"type"`
	Payload struct {
		Type       string `json:"type"`
		TurnID     string `json:"turn_id"`
		RootTurnID string `json:"root_turn_id"`
		Model      string `json:"model"`
		Usage      *Usage `json:"usage"`
	} `json:"payload"`
}

// maxRolloutLine is the largest session-file line LastTurn reads; lines hold
// whole tool outputs and context snapshots, so they can be large. A longer
// line is an error.
const maxRolloutLine = 256 << 20

// LastTurn reads the session file at path and returns the model responses of
// its last turn, the one a `codex exec` (or `codex exec resume`) run just
// made: the token_usage_records after the file's last task_started whose
// turn_id or root_turn_id is that turn's. Lines that aren't JSON, and records
// of another turn, are skipped.
func LastTurn(path string) ([]Response, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var turn string
	var responses []Response
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 1<<20), maxRolloutLine)
	for scanner.Scan() {
		line := scanner.Bytes()
		// Most lines are neither; skip them without decoding.
		if !bytes.Contains(line, []byte(`"task_started"`)) && !bytes.Contains(line, []byte(`"token_usage_record"`)) {
			continue
		}
		var l rolloutLine
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		switch {
		case l.Type == "event_msg" && l.Payload.Type == "task_started":
			turn = l.Payload.TurnID
			responses = nil
		case l.Type == "token_usage_record" && l.Payload.Usage != nil && turn != "" &&
			(l.Payload.TurnID == turn || l.Payload.RootTurnID == turn):
			responses = append(responses, Response{Model: l.Payload.Model, Usage: *l.Payload.Usage})
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return responses, nil
}

// Priced is a run's usage and cost, summed over its model responses.
type Priced struct {
	Usage   Usage
	CostUSD float64
	// Model is the last response's model.
	Model string
	// Unpriced lists, once each, the models LiteLLM has no price for (""
	// for a response that names none); their responses add nothing to
	// CostUSD.
	Unpriced []string
}

// PriceResponses sums responses' usage and prices each response at its
// model's LiteLLM price (see Cost).
func PriceResponses(responses []Response) Priced {
	var p Priced
	for _, r := range responses {
		p.Usage = addUsage(p.Usage, r.Usage)
		p.Model = r.Model
		price, ok := PriceOf(r.Model)
		if r.Model == "" || !ok {
			if !slices.Contains(p.Unpriced, r.Model) {
				p.Unpriced = append(p.Unpriced, r.Model)
			}
			continue
		}
		p.CostUSD += Cost(price, r.Usage)
	}
	return p
}

func addUsage(a, b Usage) Usage {
	return Usage{
		InputTokens:           a.InputTokens + b.InputTokens,
		CachedInputTokens:     a.CachedInputTokens + b.CachedInputTokens,
		CacheWriteInputTokens: a.CacheWriteInputTokens + b.CacheWriteInputTokens,
		OutputTokens:          a.OutputTokens + b.OutputTokens,
		ReasoningOutputTokens: a.ReasoningOutputTokens + b.ReasoningOutputTokens,
	}
}

// priorFile is a resumed thread's session file and its size before the run
// (see statPrior); the zero value is no file.
type priorFile struct {
	path string
	size int64
}

// statPrior records the path and size of the session file of the thread opts
// resumes, before the CLI starts, so a failed run's pricing can tell its own
// turn from the previous run's (see priceRun). It finds the session file and
// stats it, without reading it. It is the zero priorFile for a new thread, an
// --ephemeral run, or when the file can't be found.
func statPrior(absDir string, opts RunOpts) priorFile {
	if opts.Ephemeral || opts.ResumeSessionID == "" {
		return priorFile{}
	}
	path, err := sessionPath(absDir, opts, opts.ResumeSessionID)
	if err != nil {
		return priorFile{}
	}
	fi, err := os.Stat(path)
	if err != nil {
		return priorFile{}
	}
	return priorFile{path: path, size: fi.Size()}
}

// startedAfter reports whether the session file at path holds a task_started
// event after its first size bytes, that is, a turn begun since the file had
// that size. A file that can't be read, or is shorter than size, has none.
func startedAfter(path string, size int64) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if _, err := f.Seek(size, io.SeekStart); err != nil {
		return false
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 1<<20), maxRolloutLine)
	for scanner.Scan() {
		line := scanner.Bytes()
		if !bytes.Contains(line, []byte(`"task_started"`)) {
			continue
		}
		var l rolloutLine
		if json.Unmarshal(line, &l) == nil && l.Type == "event_msg" && l.Payload.Type == "task_started" {
			return true
		}
	}
	return false
}

// sessionPath finds threadID's session file in the sessions directory
// opts.Env names (see SessionsDir), a relative one taken from absDir.
func sessionPath(absDir string, opts RunOpts, threadID string) (string, error) {
	dir, err := SessionsDir(opts.Env)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(absDir, dir)
	}
	return SessionFile(dir, threadID)
}

// priceRun replaces result's usage, taken from the stream's turn.completed
// (a resumed thread's running total), with the run's own from its session
// file, and prices it. A response naming no model is priced as opts.Model
// when that is set. When the run is --ephemeral, or its session file or the
// file's last turn can't be found or read, result is left as it is: the
// stream's usage, and no cost. So it is when prior names the same file and
// the file holds no turn started after the size prior recorded: its last turn
// is then an earlier run's, not this one's.
func priceRun(absDir string, opts RunOpts, result *RunResult, prior priorFile) {
	if opts.Ephemeral || result == nil || result.ThreadID == "" {
		return
	}
	path, err := sessionPath(absDir, opts, result.ThreadID)
	if err != nil {
		return
	}
	responses, err := LastTurn(path)
	if err != nil || len(responses) == 0 {
		return
	}
	if prior.path == path && !startedAfter(path, prior.size) {
		return
	}
	for i := range responses {
		if responses[i].Model == "" {
			responses[i].Model = string(opts.Model)
		}
	}
	p := PriceResponses(responses)
	result.Usage = p.Usage
	result.CostUSD = p.CostUSD
	result.Model = p.Model
	result.Unpriced = p.Unpriced
}
