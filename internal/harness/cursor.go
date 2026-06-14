package harness

import (
	"os/exec"

	"github.com/hypothetical-money-machine/yonder/internal/protocol"
)

// cursorHarness drives the `cursor-agent` CLI headless. It is the multi-harness
// proof and the demo that reaches composer-2.5 — a model Claude Code itself
// cannot route to (spec 05). cursor-agent speaks the same Claude-flavored
// stream-json as claude (verified), so this is a near-identity adapter:
// passthrough Normalize, shared result-event terminal detection.
//
// Invocation:
//
//	prompt.md | cursor-agent -p --output-format stream-json --trust \
//	    --model <m> [--force] [extra_args...]
//
// The prompt is delivered on stdin by the runner (cursor-agent -p reads stdin,
// like claude). --trust is mandatory in headless mode: without it cursor-agent
// refuses to touch the workspace and exits before running.
type cursorHarness struct{}

func init() { Register(cursorHarness{}) }

func (cursorHarness) Kind() string { return "cursor-agent" }

func (cursorHarness) Command(spec protocol.JobSpec, workdir, jobDir string) (argv, env []string, err error) {
	bin, err := exec.LookPath("cursor-agent")
	if err != nil {
		return nil, nil, err
	}
	argv = []string{bin, "-p", "--output-format", "stream-json", "--trust"}
	if spec.Harness.Model != nil && *spec.Harness.Model != "" {
		argv = append(argv, "--model", *spec.Harness.Model)
	}
	// cursor-agent -p already has write+shell access; it has no --permission-mode.
	// Map the protocol's bypassPermissions to --force (run everything, no
	// command approvals) so a dispatched job never blocks on a denial. Any other
	// mode keeps the default; extra_args can override.
	if spec.Harness.PermissionMode != nil && *spec.Harness.PermissionMode == "bypassPermissions" {
		argv = append(argv, "--force")
	}
	argv = append(argv, spec.Harness.ExtraArgs...)
	return argv, nil, nil // nil env → inherit the runner's environment
}

func (cursorHarness) Normalize(raw []byte) [][]byte { return [][]byte{raw} }

func (cursorHarness) DetectTerminal(event []byte) (string, bool) { return resultTerminal(event) }
