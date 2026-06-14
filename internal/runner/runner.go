// Package runner implements `yonder run`: the detached process on the remote
// that owns the one invariant — write exactly one terminal record, on every
// path (spec 00 §0, §5). It is the only place in the codebase that invariant
// lives; the package layout (it imports the adapter registries, nothing imports
// it back into protocol) keeps that responsibility localized.
package runner

import (
	"errors"
	"path/filepath"
	"strconv"
	"time"

	"github.com/hypothetical-money-machine/yonder/internal/harness"
	"github.com/hypothetical-money-machine/yonder/internal/protocol"
	ysync "github.com/hypothetical-money-machine/yonder/internal/sync"
)

// DefaultIdleTimeout bounds a silent harness before the watchdog resolves it as
// timeout. Phase 1 will make this per-harness (spec 02 §4).
const DefaultIdleTimeout = 2 * time.Minute

// rejectedExit is the runner-defined exit code recorded on a pre-harness
// rejection (bad spec / lost claim path that still writes a record).
const rejectedExit = 64

// Config tunes a run. The zero value is valid (defaults applied).
type Config struct {
	// IdleTimeout overrides DefaultIdleTimeout; tests use a short value.
	IdleTimeout time.Duration
}

// Run executes the job in jobDir and guarantees the terminal record. It returns
// an error only for unexpected I/O problems while writing the record itself;
// every job *outcome* (success, failure, crashed, timeout, rejected) is reported
// through the terminal record, not the return value.
//
// Control flow mirrors spec 00 §5 exactly:
//
//	claim ─► (own it) ─► meta ─► prepare ─► drive ─► push ─► terminal
//	  │
//	  └─ lost race ─► write nothing, return
//
// The claim is taken *before* the deferred terminal is armed, so a lost race
// writes nothing at all (the live owner will write the one true terminal). Once
// we own the job, a deferred WriteTerminal fires on every return — including a
// panic — defaulting to crashed and overwritten only by a real outcome.
func Run(jobDir string, cfg Config) error {
	idle := cfg.IdleTimeout
	if idle <= 0 {
		idle = DefaultIdleTimeout
	}
	jobID := filepath.Base(jobDir) // best-effort id until the spec is loaded

	outcome, prevPID, err := acquireClaim(jobDir, jobID)
	if err != nil {
		return err
	}
	switch outcome {
	case claimAlreadyDone, claimLostLive:
		// Another runner owns or already finished this job: write nothing.
		return nil
	case claimDeadTakeover:
		// A previous runner died without resolving the job. Supervise it to a
		// crashed terminal — never re-run a single-use job (spec 00 §5).
		return protocol.WriteTerminal(jobDir, deadTakeoverTerminal(jobDir, jobID, prevPID))
	case claimFresh:
		// fall through — we own a fresh job.
	}

	// From here we own the job: guarantee a terminal on every exit path.
	term := protocol.NewTerminal(jobID, "", protocol.StatusCrashed, -1).
		WithDetail("runner exited before resolving the job")
	var writeErr error
	defer func() {
		if werr := protocol.WriteTerminal(jobDir, term); werr != nil && writeErr == nil {
			writeErr = werr
		}
	}()

	spec, specErr := protocol.LoadSpec(jobDir)
	if specErr != nil {
		term = rejected(jobID, specErr)
		return writeErr
	}
	jobID = spec.JobID
	if vErr := protocol.Validate(spec); vErr != nil {
		term = rejected(jobID, vErr)
		return writeErr
	}

	h := harness.For(spec.Harness.Kind)
	if h == nil {
		term = rejected(jobID, errors.New("unknown harness.kind "+spec.Harness.Kind))
		return writeErr
	}
	recv := ysync.For(spec.Sync.Kind)
	if recv == nil {
		term = rejected(jobID, errors.New("unknown sync.kind "+spec.Sync.Kind))
		return writeErr
	}

	// The job is accepted: it becomes observably live with the meta record.
	if mErr := protocol.WriteMeta(jobDir, protocol.NewMeta(spec, spec.Remote)); mErr != nil {
		term = protocol.NewTerminal(jobID, spec.Harness.Kind, protocol.StatusCrashed, -1).
			WithDetail("write meta: " + mErr.Error())
		return writeErr
	}

	workdir, pErr := recv.Prepare(spec, jobDir)
	if pErr != nil {
		term = protocol.NewTerminal(jobID, spec.Harness.Kind, protocol.StatusFailure, -1).
			WithDetail("sync.prepare: " + pErr.Error())
		return writeErr
	}

	term = drive(h, spec, workdir, jobDir, idle)

	if term.Status == protocol.StatusSuccess && spec.Sync.PushResults {
		res, sErr := recv.PushResults(spec, workdir)
		if sErr != nil {
			term = protocol.NewTerminal(jobID, spec.Harness.Kind, protocol.StatusFailure, term.ExitCode).
				WithDetail("sync.push: " + sErr.Error())
			return writeErr
		}
		term.Sync = res
	}
	return writeErr
}

func rejected(jobID string, cause error) protocol.Terminal {
	return protocol.NewTerminal(jobID, "", protocol.StatusRejected, rejectedExit).
		WithDetail(cause.Error())
}

func deadTakeoverTerminal(jobDir, jobID string, prevPID int) protocol.Terminal {
	// Prefer the spec's harness/job_id for the record if the spec is readable.
	harnessKind := ""
	if spec, err := protocol.LoadSpec(jobDir); err == nil {
		jobID = spec.JobID
		harnessKind = spec.Harness.Kind
	}
	return protocol.NewTerminal(jobID, harnessKind, protocol.StatusCrashed, -1).
		WithDetail("previous runner died without a terminal (pid " + strconv.Itoa(prevPID) + ")")
}
