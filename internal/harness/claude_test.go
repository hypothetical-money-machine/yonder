package harness

import (
	"slices"
	"testing"

	"github.com/hypothetical-money-machine/yonder/internal/protocol"
)

func ptr(s string) *string { return &s }

func TestClaudeDetectTerminal(t *testing.T) {
	h := claudeHarness{}
	cases := []struct {
		name       string
		event      string
		wantStatus string
		wantOK     bool
	}{
		{"success", `{"type":"result","subtype":"success","is_error":false}`, protocol.StatusSuccess, true},
		{"error", `{"type":"result","subtype":"error_during_execution","is_error":true}`, protocol.StatusFailure, true},
		{"assistant is not terminal", `{"type":"assistant","message":{}}`, "", false},
		{"garbage", `not json`, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st, ok := h.DetectTerminal([]byte(c.event))
			if st != c.wantStatus || ok != c.wantOK {
				t.Errorf("DetectTerminal(%s) = %q,%v want %q,%v", c.event, st, ok, c.wantStatus, c.wantOK)
			}
		})
	}
}

func TestClaudeCommand(t *testing.T) {
	// claude must be installed for LookPath; skip cleanly if not.
	h := claudeHarness{}
	spec := protocol.JobSpec{
		Harness: protocol.HarnessSpec{
			Kind:      "claude",
			Model:     ptr("haiku"),
			Effort:    "low",
			ExtraArgs: []string{"--dangerously-skip-permissions"},
		},
	}
	argv, env, err := h.Command(spec, "/work", "/job")
	if err != nil {
		t.Skipf("claude not on PATH: %v", err)
	}
	if env != nil {
		t.Errorf("expected inherited env (nil), got %v", env)
	}
	// The invocation must carry the headless stream-json contract.
	for _, want := range [][]string{
		{"-p"}, {"--output-format", "stream-json"}, {"--verbose"},
		{"--model", "haiku"}, {"--permission-mode", "acceptEdits"}, {"--effort", "low"},
	} {
		if !containsSeq(argv, want) {
			t.Errorf("argv %v missing %v", argv, want)
		}
	}
	// extra_args are passed through verbatim.
	if !slices.Contains(argv, "--dangerously-skip-permissions") {
		t.Errorf("extra_args not passed through: %v", argv)
	}
}

func TestClaudePermissionModeOverride(t *testing.T) {
	h := claudeHarness{}
	spec := protocol.JobSpec{Harness: protocol.HarnessSpec{Kind: "claude", PermissionMode: ptr("bypassPermissions")}}
	argv, _, err := h.Command(spec, "/work", "/job")
	if err != nil {
		t.Skipf("claude not on PATH: %v", err)
	}
	if !containsSeq(argv, []string{"--permission-mode", "bypassPermissions"}) {
		t.Errorf("permission_mode override not honored: %v", argv)
	}
}

// containsSeq reports whether sub appears as a contiguous subsequence of s.
func containsSeq(s, sub []string) bool {
	if len(sub) == 0 {
		return true
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if slices.Equal(s[i:i+len(sub)], sub) {
			return true
		}
	}
	return false
}
