package protocol

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// Terminal status values (spec 00 §4.3). These five and their meanings are
// frozen for v1.
const (
	StatusSuccess  = "success"  // harness exited 0 AND result sync succeeded
	StatusFailure  = "failure"  // harness non-zero, or a required step failed
	StatusCrashed  = "crashed"  // the runner itself died; recovered by a supervisor
	StatusTimeout  = "timeout"  // the heartbeat watchdog fired (silence)
	StatusRejected = "rejected" // refused before running (bad spec / lost claim)
)

// Record type tags, with the legacy aliases a reader must accept (spec 00 §1).
const (
	TypeMeta           = "meta"
	TypeTerminal       = "terminal"
	legacyTypeTerminal = "dispatch-terminal"
)

// Meta is the first record in every accepted job's event log (spec 00 §4.2).
type Meta struct {
	Type      string  `json:"type"`
	Protocol  int     `json:"protocol"`
	JobID     string  `json:"job_id"`
	Harness   string  `json:"harness"`
	Model     *string `json:"model,omitempty"`
	Remote    string  `json:"remote"`
	StartedAt string  `json:"started_at"`
}

// Terminal is the single last record in every event log — the completion
// signal the whole protocol rests on (spec 00 §4.3).
type Terminal struct {
	Type       string      `json:"type"`
	Protocol   int         `json:"protocol"`
	JobID      string      `json:"job_id"`
	Status     string      `json:"status"`
	ExitCode   int         `json:"exit_code"`
	Harness    string      `json:"harness"`
	Sync       *SyncResult `json:"sync"`
	Detail     *string     `json:"detail"`
	FinishedAt string      `json:"finished_at"`
}

// SyncResult reports the outcome of pushing results back (null when sync.kind
// is none).
type SyncResult struct {
	Pushed     bool   `json:"pushed"`
	DirtyFiles int    `json:"dirty_files"`
	Head       string `json:"head"`
}

// NewMeta builds the meta record for an accepted job.
func NewMeta(spec JobSpec, remote string) Meta {
	return Meta{
		Type:      TypeMeta,
		Protocol:  Version,
		JobID:     spec.JobID,
		Harness:   spec.Harness.Kind,
		Model:     spec.Harness.Model,
		Remote:    remote,
		StartedAt: nowUTC(),
	}
}

// NewTerminal builds a terminal record, stamping finished_at and forcing the
// type/protocol fields so callers cannot construct a malformed one.
func NewTerminal(jobID, harness, status string, exitCode int) Terminal {
	return Terminal{
		Type:       TypeTerminal,
		Protocol:   Version,
		JobID:      jobID,
		Status:     status,
		ExitCode:   exitCode,
		Harness:    harness,
		FinishedAt: nowUTC(),
	}
}

// WithDetail attaches a human-readable reason (used on every non-success).
func (t Terminal) WithDetail(detail string) Terminal {
	t.Detail = &detail
	return t
}

// WriteMeta appends the meta record. It must be called exactly once, before the
// harness starts, for every accepted job.
func WriteMeta(jobDir string, m Meta) error {
	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return appendLine(EventsPath(jobDir), line, false)
}

// AppendRawEvent appends one passthrough event line verbatim (spec 00 §4.1),
// normalizing only the trailing newline.
func AppendRawEvent(jobDir string, raw []byte) error {
	return appendLine(EventsPath(jobDir), bytes.TrimRight(raw, "\r\n"), false)
}

// WriteTerminal appends the terminal record and fsyncs it. This is the one
// write the invariant depends on, so it opens the file fresh and durably flushes
// — it does not rely on any handle held elsewhere. The runner guarantees it is
// called exactly once (a single deferred call); callers must not call it twice.
func WriteTerminal(jobDir string, t Terminal) error {
	if t.FinishedAt == "" {
		t.FinishedAt = nowUTC()
	}
	t.Type = TypeTerminal
	t.Protocol = Version
	line, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return appendLine(EventsPath(jobDir), line, true)
}

// HasTerminal reports whether a terminal record already exists in the job's
// event log (accepting the legacy file name and record type). Used by the claim
// supervisor to avoid double-resolving a job.
func HasTerminal(jobDir string) bool {
	t, _ := ReadTerminal(jobDir)
	return t != nil
}

// ReadTerminal returns the last terminal record in the job's event log, or nil
// if none exists. It accepts events.jsonl or the legacy job.jsonl, and the
// "terminal" or legacy "dispatch-terminal" type tag (spec 00 §1).
func ReadTerminal(jobDir string) (*Terminal, error) {
	path, err := eventsFileFor(jobDir)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var found *Terminal
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var probe struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &probe) != nil {
			continue
		}
		if probe.Type != TypeTerminal && probe.Type != legacyTypeTerminal {
			continue
		}
		var t Terminal
		if err := json.Unmarshal(line, &t); err != nil {
			return nil, fmt.Errorf("malformed terminal record: %w", err)
		}
		t.Type = TypeTerminal
		cp := t
		found = &cp
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return found, nil
}

// eventsFileFor returns the event-log path, preferring events.jsonl but falling
// back to the legacy job.jsonl if only that exists.
func eventsFileFor(jobDir string) (string, error) {
	primary := EventsPath(jobDir)
	if _, err := os.Stat(primary); err == nil {
		return primary, nil
	}
	legacy := jobDir + string(os.PathSeparator) + LegacyEventsFile
	if _, err := os.Stat(legacy); err == nil {
		return legacy, nil
	}
	return primary, nil // primary path; caller treats not-exist as "no terminal"
}

func appendLine(path string, line []byte, sync bool) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return err
	}
	if sync {
		return f.Sync()
	}
	return nil
}

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }
