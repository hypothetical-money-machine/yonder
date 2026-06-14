package runner

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/hypothetical-money-machine/yonder/internal/harness"
	"github.com/hypothetical-money-machine/yonder/internal/protocol"
)

// drive runs the harness process, tees its normalized stdout into events.jsonl
// as passthrough, and resolves a terminal status. This is the Phase-0 watchdog:
// it makes "silence is never success" true even here — a harness that emits no
// native terminal and never exits is killed and resolved as timeout, never left
// hanging. (Spec 02 §4's full watchdog adds per-harness heartbeat tuning; the
// control flow is the same.)
//
// Resolution order: a native terminal (if the harness emits one) wins; else the
// status is synthesized from the process exit code (0 → success, non-zero →
// failure); else, on idle, → timeout.
func drive(h harness.Harness, spec protocol.JobSpec, workdir, jobDir string, idle time.Duration) protocol.Terminal {
	hk := spec.Harness.Kind
	mk := func(status string, exit int) protocol.Terminal {
		return protocol.NewTerminal(spec.JobID, hk, status, exit)
	}

	argv, env, err := h.Command(spec, workdir, jobDir)
	if err != nil {
		return mk(protocol.StatusFailure, -1).WithDetail("harness.command: " + err.Error())
	}

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Args = argv
	cmd.Env = env
	cmd.Dir = workdir
	cmd.Stdin = promptReader(jobDir)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return mk(protocol.StatusFailure, -1).WithDetail("harness.stdout: " + err.Error())
	}
	if logf, lerr := os.OpenFile(protocol.RunnerLogPath(jobDir), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); lerr == nil {
		cmd.Stderr = logf
		defer logf.Close()
	}

	if err := cmd.Start(); err != nil {
		return mk(protocol.StatusFailure, -1).WithDetail("harness.start: " + err.Error())
	}

	activity := make(chan struct{}, 1)
	scannerDone := make(chan struct{})
	var nativeStatus string

	go func() {
		defer close(scannerDone)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
		for sc.Scan() {
			raw := bytes.TrimRight(sc.Bytes(), "\r\n")
			if len(raw) == 0 {
				continue
			}
			for _, ev := range h.Normalize(raw) {
				_ = protocol.AppendRawEvent(jobDir, ev)
				if st, ok := h.DetectTerminal(ev); ok {
					nativeStatus = st
				}
			}
			select {
			case activity <- struct{}{}:
			default:
			}
		}
	}()

	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()

	timer := time.NewTimer(idle)
	defer timer.Stop()
	for {
		select {
		case <-scannerDone:
			// stdout closed → process is exiting; collect its code.
			err := <-waitErr
			if nativeStatus != "" {
				return finalizeNative(mk, nativeStatus, err)
			}
			return finalizeExit(mk, err)
		case <-activity:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(idle)
		case <-timer.C:
			_ = cmd.Process.Kill()
			<-waitErr
			return mk(protocol.StatusTimeout, -1).
				WithDetail(fmt.Sprintf("no harness output within %s; killed", idle))
		}
	}
}

// finalizeExit synthesizes a terminal from the process exit code when the
// harness emitted no native terminal.
func finalizeExit(mk func(string, int) protocol.Terminal, waitErr error) protocol.Terminal {
	code := exitCode(waitErr)
	if code == 0 {
		return mk(protocol.StatusSuccess, 0)
	}
	return mk(protocol.StatusFailure, code).
		WithDetail(fmt.Sprintf("harness exited %d", code))
}

// finalizeNative honors a harness's native terminal status but still records the
// real exit code.
func finalizeNative(mk func(string, int) protocol.Terminal, status string, waitErr error) protocol.Terminal {
	t := mk(status, exitCode(waitErr))
	if status != protocol.StatusSuccess {
		t = t.WithDetail("native harness terminal: " + status)
	}
	return t
}

func exitCode(waitErr error) int {
	if waitErr == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(waitErr, &ee) {
		return ee.ExitCode()
	}
	return -1
}

func promptReader(jobDir string) *bytes.Reader {
	b, err := os.ReadFile(protocol.PromptPath(jobDir))
	if err != nil {
		return bytes.NewReader(nil)
	}
	return bytes.NewReader(b)
}
