package aclio

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/agenticcliorchestra/aclio-go/claude"
	"github.com/agenticcliorchestra/aclio-go/jsonschema"
)

// ErrSessionEnded is returned (wrapped) by Send / SendStructured when the
// session was closed, or its CLI died and could not be brought back.
var ErrSessionEnded = claude.ErrSessionEnded

// Session is one conversation spanning many turns, whatever the provider:
// open it with StartSession, run turns with Send / SendStructured, and end it
// with CloseSession.
//
// With Claude, the session is one long-lived claude process spoken to over
// stream-json, so later turns skip the process start and transcript reload a
// resumed Run pays. Should that process die, the next turn starts a new one
// resuming the conversation (and a turn the death cut short is sent once
// more). A forked session forks the caller's conversation again on every new
// process until a turn has reported the fork's own id, so the caller's
// conversation itself is never resumed. With Codex, every turn is a Run
// resuming the previous turn's thread, so a session behaves exactly like
// chained Runs.
type Session struct {
	mu     sync.Mutex // held for a whole turn
	req    Request
	id     string // the conversation so far
	forked bool   // a turn has reported an id of our own: a fork's, once forked
	closed bool

	// saved is the totals a new claude process restores when it resumes the
	// conversation, which it seeds its own with: the CLI saves a session's
	// totals only when it exits normally, so these are req's ResumeTotals
	// until a process is closed on purpose (see SendStructured), then that
	// process's last totals. A process started after one died restores the
	// same totals as the dead one did.
	saved *Totals
	// last is the session's running totals as of the last Claude turn's
	// result, nil before one.
	last *Totals

	// live is the current claude process, nil before the first Claude turn
	// and after one died. Atomic so Interrupt can reach it mid-turn.
	live atomic.Pointer[claude.Session]
}

// StartSession checks req and returns a session for it. req configures every
// turn: Provider, Dir, Model, Name, Stream (implied for Claude), LogWriter,
// Stderr, Env, MCPServers and StrictMCPConfig, EventHandlerFactory and the
// provider extras; ResumeID picks up an existing conversation (and
// ClaudeOpts.ForkSession forks it), and ResumeTotals gives its totals so far
// (the last Result's SessionTotals), so that the first Claude turn's cost is
// its own. req.Prompt must be empty — send prompts with Send.
//
// Nothing is launched until the first turn. The structured output schema is
// fixed for the whole session: req.JSONSchema if set, otherwise the one the
// first SendStructured generates from its type. Once fixed, it applies to
// every later turn, Send's included.
func StartSession(req Request) (*Session, error) {
	if req.Prompt != "" {
		return nil, errors.New("aclio: StartSession takes no Prompt; send it with Send")
	}
	switch req.Provider {
	case Claude:
	case Codex:
		if err := checkCodex(req); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unknown provider %q", req.Provider)
	}
	return &Session{req: req, id: req.ResumeID, saved: resumeTotals(req)}, nil
}

// Send runs one turn and returns its Result. Result.CostUSD and the token
// counts are the turn's own, so they add up across turns. On ctrl+c the turn
// stops with an error wrapping ErrInterrupted; with Claude the session stays
// usable afterwards. A failed turn returns its Result (session or thread id,
// usage and cost of what ran) beside the error when the CLI reported one, as
// Run does for Codex.
func Send(s *Session, prompt string) (Result, error) {
	if s.req.Provider == Claude {
		return sendClaude(s, func(cs *claude.Session) (*claude.RunResult, error) {
			return claude.SendResult(cs, prompt)
		})
	}
	return sendCodex(s, prompt, Run)
}

// SendStructured runs one turn like Send and decodes its structured output
// into T. When neither the session's JSONSchema nor an earlier turn has fixed
// the schema, it is generated from T in the session provider's dialect
// (SchemaDialect), then fixed for the session. With Claude, whose process
// takes its schema when it starts, a process an earlier Send started without
// one is closed first, and this turn resumes the conversation in a new one
// started with the schema. A Claude turn whose result has no structured
// output (the model answered in plain text, say) is an error wrapping
// claude.ErrNoStructuredOutput, returned beside the turn's Result.
func SendStructured[T any](s *Session, prompt string) (T, Result, error) {
	var zero T

	s.mu.Lock()
	if s.req.JSONSchema == "" {
		schema, err := jsonschema.FromTypeJSONFor(SchemaDialect(s.req.Provider), zero)
		if err != nil {
			s.mu.Unlock()
			return zero, Result{}, fmt.Errorf("generating schema for %T: %w", zero, err)
		}
		s.req.JSONSchema = string(schema)
		if cs := s.live.Swap(nil); cs != nil {
			// The running claude process has no schema, and a running process
			// can't be given one: end it, normally, so that the CLI saves the
			// session's totals for the next process to restore.
			// Only a process that exited by itself saved them; one that had
			// to be signalled did not.
			if clean, _ := claude.CloseReport(cs); clean && s.last != nil {
				saved := *s.last
				s.saved = &saved
			}
		}
	}
	s.mu.Unlock()

	if s.req.Provider == Claude {
		var v T
		res, err := sendClaude(s, func(cs *claude.Session) (*claude.RunResult, error) {
			var parsed *claude.RunResult
			var err error
			v, parsed, err = claude.SendStructured[T](cs, prompt)
			return parsed, err
		})
		return v, res, err
	}
	var v T
	res, err := sendCodex(s, prompt, func(req Request) (Result, error) {
		var r Result
		var err error
		v, r, err = RunStructured[T](req)
		return r, err
	})
	return v, res, err
}

// sendClaude runs one Claude turn with send, first starting a claude process
// resuming the conversation if there is none, and retrying once on a fresh
// one if the old one turns out to have died. A failed turn's Result comes
// back beside the error when the CLI reported one.
func sendClaude(s *Session, send func(*claude.Session) (*claude.RunResult, error)) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Result{}, ErrSessionEnded
	}

	for attempt := 0; ; attempt++ {
		cs := s.live.Load()
		if cs == nil {
			opts := claudeOpts(s.req)
			opts.Prompt = ""
			opts.ResumeSessionID = s.id
			// The totals the new process restores: req.ResumeTotals, or those
			// of the last process closed on purpose (see Session.saved).
			opts.ResumeTotals = s.saved
			//
			// Fork the caller's conversation until a turn has reported the
			// fork's own id; only then does a new process resume the fork. A
			// fork whose process died before that is abandoned and the turn
			// sent on a new fork: resuming s.id without --fork-session would
			// write into the conversation the caller asked to leave alone.
			opts.ForkSession = opts.ForkSession && !s.forked && s.id != ""
			var err error
			if cs, err = claude.Start(s.req.Dir, opts); err != nil {
				return Result{}, err
			}
			s.live.Store(cs)
		}

		parsed, err := send(cs)
		// A forked process has no id until a result line reports the fork's.
		if id := claude.SessionID(cs); id != "" {
			s.id = id
			s.forked = true
		}
		if parsed != nil {
			last := parsed.SessionTotals
			s.last = &last
		}
		if errors.Is(err, claude.ErrSessionEnded) {
			_ = claude.Close(cs)
			s.live.Store(nil)
			if attempt == 0 && !errors.Is(err, ErrInterrupted) {
				continue // the process died: resume in a new one, once
			}
			return Result{}, err
		}
		if parsed == nil {
			return Result{}, err
		}
		return claudeResult(parsed), err
	}
}

// sendCodex runs one Codex turn as a Run resuming the previous turn's thread.
func sendCodex(s *Session, prompt string, run func(Request) (Result, error)) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Result{}, ErrSessionEnded
	}
	req := s.req
	req.Prompt = prompt
	req.ResumeID = s.id
	// A failed turn's Result has its thread too (see Run): the next turn
	// resumes it, as a Claude session does after a failed turn.
	res, err := run(req)
	if res.SessionID != "" {
		s.id = res.SessionID
	}
	return res, err
}

// Interrupt stops the turn in flight, as ctrl+c during Send does, without a
// signal; the interrupted Send returns an error wrapping ErrInterrupted.
// Safe to call from another goroutine while Send runs. With Codex, which can
// only stop a turn by ending its process, it returns an error.
func Interrupt(s *Session) error {
	if s.req.Provider != Claude {
		return errors.New("aclio: Interrupt is supported for Claude sessions only")
	}
	cs := s.live.Load()
	if cs == nil {
		return nil // no process, so no turn in flight
	}
	return claude.Interrupt(cs)
}

// SessionID is the conversation's id so far (Claude session id / Codex thread
// id), for Request.ResumeID: pass it to StartSession or Run to pick the
// conversation up later. It waits for a turn in flight.
func SessionID(s *Session) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id
}

// CloseSession ends the session, waiting for a turn in flight to finish
// first. Later Sends return ErrSessionEnded. Calling it again is harmless.
func CloseSession(s *Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	cs := s.live.Swap(nil)
	if cs == nil {
		return nil
	}
	return claude.Close(cs)
}
