package protocol

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTerminalRoundTrip(t *testing.T) {
	for _, status := range []string{StatusSuccess, StatusFailure, StatusCrashed, StatusTimeout, StatusRejected} {
		dir := t.TempDir()
		want := NewTerminal("2026-06-13-141103-job", "null", status, 7).WithDetail("because " + status)
		if err := WriteTerminal(dir, want); err != nil {
			t.Fatalf("WriteTerminal(%s): %v", status, err)
		}
		got, err := ReadTerminal(dir)
		if err != nil || got == nil {
			t.Fatalf("ReadTerminal(%s): %v / %v", status, got, err)
		}
		if got.Status != status || got.ExitCode != 7 || got.Type != TypeTerminal {
			t.Errorf("roundtrip %s: got %+v", status, got)
		}
		if got.Detail == nil || *got.Detail != "because "+status {
			t.Errorf("detail lost for %s: %+v", status, got.Detail)
		}
	}
}

func TestExactlyOneMetaFirstTerminalLast(t *testing.T) {
	dir := t.TempDir()
	spec := JobSpec{Protocol: Version, JobID: "2026-06-13-141103-job", Harness: HarnessSpec{Kind: "null"}, Sync: SyncSpec{Kind: "none"}}
	if err := WriteMeta(dir, NewMeta(spec, "local")); err != nil {
		t.Fatal(err)
	}
	_ = AppendRawEvent(dir, []byte(`{"type":"assistant"}`))
	_ = AppendRawEvent(dir, []byte(`{"type":"result"}`))
	if err := WriteTerminal(dir, NewTerminal(spec.JobID, "null", StatusSuccess, 0)); err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile(EventsPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range splitLines(b) {
		if l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) != 4 {
		t.Fatalf("want 4 event lines, got %d: %q", len(lines), lines)
	}
	if !hasPrefix(lines[0], `{"type":"meta"`) {
		t.Errorf("first line is not meta: %s", lines[0])
	}
	if !hasPrefix(lines[len(lines)-1], `{"type":"terminal"`) {
		t.Errorf("last line is not terminal: %s", lines[len(lines)-1])
	}
}

func TestLegacyTerminalAlias(t *testing.T) {
	dir := t.TempDir()
	// Only the legacy file name + legacy record type exist (the running winbox
	// pwsh runner shape). A v1 reader must still detect completion.
	legacy := `{"type":"dispatch-terminal","job_id":"x","status":"success","exit_code":0}`
	if err := os.WriteFile(filepath.Join(dir, LegacyEventsFile), []byte(legacy+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadTerminal(dir)
	if err != nil || got == nil {
		t.Fatalf("legacy ReadTerminal: %v / %v", got, err)
	}
	if got.Status != StatusSuccess || got.Type != TypeTerminal {
		t.Errorf("legacy alias not normalized: %+v", got)
	}
}

func TestSentinel(t *testing.T) {
	line := RenderSentinel(NewTerminal("2026-06-13-141103-job", "null", StatusSuccess, 0))
	if !hasPrefix(line, Sentinel) {
		t.Fatalf("sentinel prefix missing: %q", line)
	}
	if st, ok := MatchSentinel(line); !ok || st != StatusSuccess {
		t.Errorf("MatchSentinel(%q) = %q,%v", line, st, ok)
	}
	// Legacy monitors emit "DONE <status>"; v1 must accept it.
	if st, ok := MatchSentinel("DONE failure job-1"); !ok || st != StatusFailure {
		t.Errorf("legacy sentinel not matched: %q,%v", st, ok)
	}
	if _, ok := MatchSentinel(`{"type":"assistant"}`); ok {
		t.Error("ordinary event matched as sentinel")
	}
}

func TestProtocolVersionGate(t *testing.T) {
	dir := t.TempDir()
	writeSpec(t, dir, `{"protocol":2,"job_id":"2026-06-13-141103-job","harness":{"kind":"null"},"sync":{"kind":"none"}}`)
	_, err := LoadSpec(dir)
	if err == nil {
		t.Fatal("expected version-gate error")
	}
	if !isUnsupportedProtocol(err) {
		t.Errorf("want ErrUnsupportedProtocol, got %v", err)
	}
}

func TestValidateRefPin(t *testing.T) {
	base := JobSpec{Protocol: Version, JobID: "2026-06-13-141103-job", Harness: HarnessSpec{Kind: "claude"}}

	bad := base
	bad.Sync = SyncSpec{Kind: "git-branch", Ref: "main"}
	if err := Validate(bad); err == nil {
		t.Error("expected ref-pin rejection for ref=main")
	}

	ok := base
	ok.Sync = SyncSpec{Kind: "git-branch", Ref: "dispatch/2026-06-13-141103-job"}
	if err := Validate(ok); err != nil {
		t.Errorf("pinned ref rejected: %v", err)
	}

	noneOK := base
	noneOK.Sync = SyncSpec{Kind: "none"}
	if err := Validate(noneOK); err != nil {
		t.Errorf("none sync should not require a ref: %v", err)
	}
}

// --- small test helpers (no external deps) ---

func writeSpec(t *testing.T, dir, json string) {
	t.Helper()
	if err := os.WriteFile(SpecPath(dir), []byte(json), 0o644); err != nil {
		t.Fatal(err)
	}
}

func isUnsupportedProtocol(err error) bool {
	for err != nil {
		if err == ErrUnsupportedProtocol {
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func splitLines(b []byte) []string {
	var out []string
	start := 0
	for i := 0; i < len(b); i++ {
		if b[i] == '\n' {
			out = append(out, string(b[start:i]))
			start = i + 1
		}
	}
	if start < len(b) {
		out = append(out, string(b[start:]))
	}
	return out
}

func hasPrefix(s, p string) bool { return len(s) >= len(p) && s[:len(p)] == p }
