package harness

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/hypothetical-money-machine/yonder/internal/protocol"
)

// nullHarness is the Phase-0 harness: it execs this same binary in a hidden
// __null mode that echoes the prompt as Claude-flavored passthrough events and
// then succeeds, fails, or hangs on demand. It exists to prove the runner's
// invariant in isolation — no real agent, no network, no model.
//
// It deliberately has no native terminal record, so it forces the runner's
// synthesis path (exit code + watchdog) — exactly the path every silent or
// hanging real harness will rely on.
type nullHarness struct{}

func init() { Register(nullHarness{}) }

func (nullHarness) Kind() string { return "null" }

// NullInvocationArg is the hidden subcommand that puts the binary into null-
// harness mode. cmd/yonder and test TestMains dispatch on it.
const NullInvocationArg = "__null"

func (nullHarness) Command(spec protocol.JobSpec, workdir, jobDir string) (argv, env []string, err error) {
	self, err := os.Executable()
	if err != nil {
		return nil, nil, fmt.Errorf("locate self: %w", err)
	}
	argv = append([]string{self, NullInvocationArg}, spec.Harness.ExtraArgs...)
	return argv, os.Environ(), nil
}

func (nullHarness) Normalize(raw []byte) [][]byte { return [][]byte{raw} }

func (nullHarness) DetectTerminal([]byte) (string, bool) { return "", false }

// IsNullInvocation reports whether the process was started in null-harness mode.
func IsNullInvocation(args []string) bool {
	return len(args) > 1 && args[1] == NullInvocationArg
}

// RunNullProcess implements the hidden __null mode. It reads the prompt from
// stdin, emits it as a couple of passthrough stream-json events, then exits per
// --mode: success (0), fail (3), or hang (block forever). It never returns on
// the hang path; otherwise it calls os.Exit.
func RunNullProcess(args []string) {
	fs := flag.NewFlagSet(NullInvocationArg, flag.ExitOnError)
	mode := fs.String("mode", "success", "success|fail|hang")
	_ = fs.Parse(args[2:])

	prompt, _ := io.ReadAll(bufio.NewReader(os.Stdin))
	emit(map[string]any{"type": "system", "subtype": "init", "harness": "null"})
	emit(map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"role":    "assistant",
			"content": []map[string]any{{"type": "text", "text": "null harness echo: " + string(prompt)}},
		},
	})

	switch *mode {
	case "fail":
		emit(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true})
		os.Exit(3)
	case "hang":
		// Block forever without tripping Go's deadlock detector (a bare
		// select{} would: all goroutines asleep → fatal exit 2). A pending
		// timer keeps the runtime from declaring deadlock, so the process
		// genuinely hangs and the runner's watchdog is what must catch it.
		for {
			time.Sleep(time.Hour)
		}
	default:
		emit(map[string]any{"type": "result", "subtype": "success", "is_error": false})
		os.Exit(0)
	}
}

func emit(v map[string]any) {
	b, _ := json.Marshal(v)
	os.Stdout.Write(append(b, '\n'))
}
