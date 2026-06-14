// Package sync is the Sync adapter seam (spec 03). The full spec splits an
// orchestrator-side Sender (Push/Pull) from a runner-side Receiver
// (Prepare/PushResults); Phase 0 needs only the Receiver the runner drives.
//
// Note: this package is named "sync" to match the architecture's package
// layout; importers that also need the standard library sync should alias it
// (e.g. ysync).
package sync

import "github.com/hypothetical-money-machine/yonder/internal/protocol"

// Receiver is the runner-side of a sync transport: it materializes the working
// tree before the harness runs and pushes results after.
type Receiver interface {
	// Kind is the spec.json sync.kind this adapter handles.
	Kind() string

	// Prepare materializes the working tree for the job and returns the
	// directory the harness should run in. A wrong or partial tree must be an
	// error, never a silent run on the wrong code.
	Prepare(spec protocol.JobSpec, jobDir string) (workdir string, err error)

	// PushResults pushes result commits back. It returns nil *SyncResult when
	// the transport has nothing to report (e.g. kind=none), so the terminal's
	// sync field stays null per spec 00 §4.3.
	PushResults(spec protocol.JobSpec, workdir string) (*protocol.SyncResult, error)
}

var registry = map[string]Receiver{}

// Register adds a sync adapter. Called from each adapter's init().
func Register(r Receiver) { registry[r.Kind()] = r }

// For returns the receiver for a kind, or nil if unknown (caller rejects).
func For(kind string) Receiver { return registry[kind] }
