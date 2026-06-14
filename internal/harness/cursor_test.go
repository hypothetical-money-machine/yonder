package harness

import (
	"slices"
	"testing"

	"github.com/hypothetical-money-machine/yonder/internal/protocol"
)

func TestCursorCommand(t *testing.T) {
	h := cursorHarness{}
	spec := protocol.JobSpec{Harness: protocol.HarnessSpec{
		Kind:  "cursor-agent",
		Model: ptr("composer-2.5"),
	}}
	argv, env, err := h.Command(spec, "/work", "/job")
	if err != nil {
		t.Skipf("cursor-agent not on PATH: %v", err)
	}
	if env != nil {
		t.Errorf("expected inherited env (nil), got %v", env)
	}
	for _, want := range [][]string{
		{"-p"}, {"--output-format", "stream-json"}, {"--trust"}, {"--model", "composer-2.5"},
	} {
		if !containsSeq(argv, want) {
			t.Errorf("argv %v missing %v", argv, want)
		}
	}
	// Without bypassPermissions, no --force.
	if slices.Contains(argv, "--force") {
		t.Errorf("unexpected --force without bypassPermissions: %v", argv)
	}
}

func TestCursorBypassMapsToForce(t *testing.T) {
	h := cursorHarness{}
	spec := protocol.JobSpec{Harness: protocol.HarnessSpec{
		Kind:           "cursor-agent",
		PermissionMode: ptr("bypassPermissions"),
	}}
	argv, _, err := h.Command(spec, "/work", "/job")
	if err != nil {
		t.Skipf("cursor-agent not on PATH: %v", err)
	}
	if !slices.Contains(argv, "--force") {
		t.Errorf("bypassPermissions should map to --force: %v", argv)
	}
}

func TestCursorDetectTerminalSharedShape(t *testing.T) {
	h := cursorHarness{}
	// Real cursor-agent result event (captured from a live run).
	ev := `{"type":"result","subtype":"success","is_error":false,"result":"ok","duration_ms":4617}`
	if st, ok := h.DetectTerminal([]byte(ev)); !ok || st != protocol.StatusSuccess {
		t.Errorf("cursor result not detected: %q,%v", st, ok)
	}
	if _, ok := h.DetectTerminal([]byte(`{"type":"assistant"}`)); ok {
		t.Error("assistant event detected as terminal")
	}
}
