// Package harness is the Harness adapter seam (spec 02): native agent output
// normalized to the protocol's two owned records. Each harness is one file plus
// one Register call; the registry is the only extension point.
package harness

import "github.com/hypothetical-money-machine/yonder/internal/protocol"

// Harness adapts one agent CLI to the Yonder protocol. The full spec-02
// interface adds model/permission mapping; Phase 0 needs only the parts the
// runner exercises to prove the invariant.
type Harness interface {
	// Kind is the spec.json harness.kind this adapter handles.
	Kind() string

	// Command builds the argv and env to exec the harness in workdir for this
	// job. The prompt is delivered on stdin by the runner, not here.
	Command(spec protocol.JobSpec, workdir, jobDir string) (argv, env []string, err error)

	// Normalize converts one raw stdout line from the harness into zero or more
	// events.jsonl passthrough lines. A harness that already speaks Claude
	// stream-json returns the line unchanged.
	Normalize(raw []byte) [][]byte

	// DetectTerminal reports a native terminal status if this normalized event
	// encodes one. Harnesses without a native terminal return ("", false) and
	// the runner synthesizes the record from process exit + the watchdog.
	DetectTerminal(event []byte) (status string, ok bool)
}

var registry = map[string]Harness{}

// Register adds a harness adapter. Called from each adapter's init().
func Register(h Harness) { registry[h.Kind()] = h }

// For returns the harness for a kind, or nil if unknown (caller rejects).
func For(kind string) Harness { return registry[kind] }
