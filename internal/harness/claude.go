package harness

import (
	"encoding/json"
	"os/exec"

	"github.com/hypothetical-money-machine/yonder/internal/protocol"
)

// claudeHarness drives the `claude` CLI in headless print mode. It is the
// baseline harness: claude already speaks the Claude stream-json the protocol
// converged on (spec 00 §4.1), so Normalize is pure passthrough and the only
// real work is building the invocation and recognizing the native `result`
// event as the terminal.
//
// Invocation mirrors the proven claude-dispatch runner:
//
//	prompt.md | claude -p --output-format stream-json --verbose \
//	    --model <m> --permission-mode <pm> [--effort <e>] [extra_args...]
//
// The prompt is delivered on stdin by the runner (spec 00 §3.1).
type claudeHarness struct{}

func init() { Register(claudeHarness{}) }

func (claudeHarness) Kind() string { return "claude" }

// defaultPermissionMode matches claude-dispatch: a dispatched job that cannot
// edit is useless, so an unset mode defaults to acceptEdits rather than the
// interactive default.
const defaultPermissionMode = "acceptEdits"

func (claudeHarness) Command(spec protocol.JobSpec, workdir, jobDir string) (argv, env []string, err error) {
	bin, err := exec.LookPath("claude")
	if err != nil {
		return nil, nil, err
	}
	argv = []string{bin, "-p", "--output-format", "stream-json", "--verbose"}
	if spec.Harness.Model != nil && *spec.Harness.Model != "" {
		argv = append(argv, "--model", *spec.Harness.Model)
	}
	pm := defaultPermissionMode
	if spec.Harness.PermissionMode != nil && *spec.Harness.PermissionMode != "" {
		pm = *spec.Harness.PermissionMode
	}
	argv = append(argv, "--permission-mode", pm)
	if spec.Harness.Effort != "" {
		argv = append(argv, "--effort", spec.Harness.Effort)
	}
	argv = append(argv, spec.Harness.ExtraArgs...)
	return argv, nil, nil // nil env → inherit the runner's environment
}

func (claudeHarness) Normalize(raw []byte) [][]byte { return [][]byte{raw} }

// DetectTerminal recognizes claude's stream-json `result` event as the native
// terminal. The result's is_error flag (and subtype) is the mechanical verdict;
// the runner still records the real process exit code (spec 00 §4.3).
func (claudeHarness) DetectTerminal(event []byte) (string, bool) {
	var r struct {
		Type    string `json:"type"`
		IsError bool   `json:"is_error"`
	}
	if json.Unmarshal(event, &r) != nil || r.Type != "result" {
		return "", false
	}
	if r.IsError {
		return protocol.StatusFailure, true
	}
	return protocol.StatusSuccess, true
}
