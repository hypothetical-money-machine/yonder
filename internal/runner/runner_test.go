package runner

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hypothetical-money-machine/yonder/internal/harness"
	"github.com/hypothetical-money-machine/yonder/internal/protocol"
)

// TestMain lets this test binary double as the null-harness process the runner
// execs (the null harness runs os.Executable(), which is this binary under
// `go test`). This is the standard "exec helper process" pattern.
func TestMain(m *testing.M) {
	if harness.IsNullInvocation(os.Args) {
		harness.RunNullProcess(os.Args) // exits, or blocks on --mode=hang
		return
	}
	os.Exit(m.Run())
}

const validJobID = "2026-06-13-141103-null-job"

// stageNullJob writes a spec.json + prompt.md for a null-harness, none-sync job
// with the given null mode.
func stageNullJob(t *testing.T, mode string) string {
	t.Helper()
	dir := t.TempDir()
	spec := protocol.JobSpec{
		Protocol:  protocol.Version,
		JobID:     validJobID,
		Harness:   protocol.HarnessSpec{Kind: "null", ExtraArgs: []string{"--mode=" + mode}},
		Sync:      protocol.SyncSpec{Kind: "none"},
		Remote:    "local",
		CreatedAt: "2026-06-13T14:11:03Z",
	}
	b, _ := json.Marshal(spec)
	if err := os.WriteFile(protocol.SpecPath(dir), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(protocol.PromptPath(dir), []byte("do the thing"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func mustRun(t *testing.T, dir string, idle time.Duration) protocol.Terminal {
	t.Helper()
	if err := Run(dir, Config{IdleTimeout: idle}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return assertExactlyOneTerminal(t, dir)
}

func assertExactlyOneTerminal(t *testing.T, dir string) protocol.Terminal {
	t.Helper()
	b, err := os.ReadFile(protocol.EventsPath(dir))
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	count := strings.Count(string(b), `"type":"terminal"`)
	if count != 1 {
		t.Fatalf("want exactly one terminal record, got %d\n%s", count, b)
	}
	term, err := protocol.ReadTerminal(dir)
	if err != nil || term == nil {
		t.Fatalf("ReadTerminal: %v / %v", term, err)
	}
	return *term
}

func TestInvariantSuccess(t *testing.T) {
	dir := stageNullJob(t, "success")
	term := mustRun(t, dir, 5*time.Second)
	if term.Status != protocol.StatusSuccess || term.ExitCode != 0 {
		t.Errorf("got %+v", term)
	}
	// meta must be the first record.
	b, _ := os.ReadFile(protocol.EventsPath(dir))
	if !strings.HasPrefix(string(b), `{"type":"meta"`) {
		t.Errorf("meta is not the first record:\n%s", b)
	}
}

func TestInvariantFailure(t *testing.T) {
	dir := stageNullJob(t, "fail")
	term := mustRun(t, dir, 5*time.Second)
	if term.Status != protocol.StatusFailure || term.ExitCode != 3 {
		t.Errorf("got %+v", term)
	}
}

func TestInvariantTimeout(t *testing.T) {
	dir := stageNullJob(t, "hang")
	term := mustRun(t, dir, 200*time.Millisecond)
	if term.Status != protocol.StatusTimeout {
		t.Errorf("hung harness should time out, got %+v", term)
	}
}

func TestInvariantRejectedBadProtocol(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(protocol.SpecPath(dir), []byte(`{"protocol":99,"job_id":"`+validJobID+`","harness":{"kind":"null"},"sync":{"kind":"none"}}`), 0o644)
	term := mustRun(t, dir, time.Second)
	if term.Status != protocol.StatusRejected {
		t.Errorf("bad protocol should be rejected, got %+v", term)
	}
}

func TestInvariantRejectedUnknownHarness(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(protocol.SpecPath(dir), []byte(`{"protocol":1,"job_id":"`+validJobID+`","harness":{"kind":"does-not-exist"},"sync":{"kind":"none"}}`), 0o644)
	term := mustRun(t, dir, time.Second)
	if term.Status != protocol.StatusRejected {
		t.Errorf("unknown harness should be rejected, got %+v", term)
	}
}

// TestLostClaimWritesNothing: a live owner holds the claim, so a second runner
// must write nothing at all — the live owner will write the one true terminal.
func TestLostClaimWritesNothing(t *testing.T) {
	dir := stageNullJob(t, "success")
	writeClaim(t, dir, os.Getpid()) // this process is alive

	if err := Run(dir, Config{IdleTimeout: time.Second}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if t2, _ := protocol.ReadTerminal(dir); t2 != nil {
		t.Errorf("lost-claim run wrote a terminal: %+v", t2)
	}
	if _, err := os.Stat(protocol.EventsPath(dir)); !os.IsNotExist(err) {
		t.Errorf("lost-claim run created an event log (err=%v)", err)
	}
}

// TestCrashRecovery: a previous runner died (its pid is gone) without writing a
// terminal. A supervising re-run must resolve the job as crashed — milestone 0.
func TestCrashRecovery(t *testing.T) {
	dir := stageNullJob(t, "success")
	writeClaim(t, dir, deadPID(t)) // owner pid is reaped/gone

	term := mustRun(t, dir, time.Second)
	if term.Status != protocol.StatusCrashed {
		t.Errorf("dead-owner job should recover as crashed, got %+v", term)
	}
}

// TestCrashRecoveryE2E actually SIGKILLs a real `yonder run` mid-flight (so its
// deferred terminal never fires — SIGKILL is uncatchable), then proves a
// supervising re-run resolves it as crashed. This is milestone 0 end-to-end.
func TestCrashRecoveryE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary; skipped under -short")
	}
	root := moduleRoot(t)
	bin := filepath.Join(t.TempDir(), "yonder")
	build := exec.Command("go", "build", "-o", bin, "./cmd/yonder")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build yonder: %v\n%s", err, out)
	}

	dir := stageNullJob(t, "hang")
	cmd := exec.Command(bin, "run", "--job", dir, "--idle-timeout", "120s")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start runner: %v", err)
	}

	// Wait until the runner has claimed and gone live (meta written), so the
	// kill genuinely lands mid-run.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(protocol.ClaimPath(dir)); err == nil {
			if b, _ := os.ReadFile(protocol.EventsPath(dir)); strings.Contains(string(b), `"type":"meta"`) {
				break
			}
		}
		if time.Now().After(deadline) {
			cmd.Process.Kill()
			t.Fatal("runner never went live")
		}
		time.Sleep(20 * time.Millisecond)
	}

	if err := cmd.Process.Kill(); err != nil { // SIGKILL: no deferred terminal
		t.Fatalf("kill: %v", err)
	}
	_ = cmd.Wait()

	if term, _ := protocol.ReadTerminal(dir); term != nil {
		t.Fatalf("killed runner somehow wrote a terminal: %+v", term)
	}

	// The supervising re-run takes over the dead claim and resolves it.
	term := mustRun(t, dir, time.Second)
	if term.Status != protocol.StatusCrashed {
		t.Errorf("re-run should recover killed job as crashed, got %+v", term)
	}
}

// --- helpers ---

func writeClaim(t *testing.T, dir string, pid int) {
	t.Helper()
	host, _ := os.Hostname()
	info := claimInfo{PID: pid, Host: host, StartedAt: "2026-06-13T14:11:03Z", JobID: validJobID}
	b, _ := json.Marshal(info)
	if err := os.WriteFile(protocol.ClaimPath(dir), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// deadPID returns a pid that is guaranteed gone: start a short-lived child
// (this binary in null-success mode), let it exit, and reuse its reaped pid.
func deadPID(t *testing.T) int {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(self, harness.NullInvocationArg, "--mode=success")
	c.Stdin = strings.NewReader("")
	if err := c.Run(); err != nil {
		// null-success exits 0; a non-nil err here would be unexpected, but the
		// pid is dead either way, which is all we need.
		t.Logf("helper child exited with: %v", err)
	}
	return c.Process.Pid
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above test dir")
		}
		dir = parent
	}
}
