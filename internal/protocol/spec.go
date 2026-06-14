// Package protocol is the frozen Yonder Protocol v1 core (spec 00).
//
// It imports nothing from the adapters. Every adapter imports it; it imports
// no adapter. This one-directional rule is what keeps the ABI frozen — the
// spine cannot accidentally take a dependency on a harness or remote quirk.
package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

// Version is the Yonder Protocol version this binary speaks. A job whose
// spec.json declares a different version is rejected, never best-efforted.
const Version = 1

// Job-directory file names (spec 00 §2). These are the on-remote ABI.
const (
	SpecFile      = "spec.json"
	PromptFile    = "prompt.md"
	EventsFile    = "events.jsonl"
	RunnerLogFile = "runner.log"
	ClaimFile     = "claim.lock"

	// LegacyEventsFile is the name the original claude-dispatch used; readers
	// must accept it as an alias (spec 00 §1).
	LegacyEventsFile = "job.jsonl"
)

// JobSpec is the declarative, complete description of one job (spec 00 §3).
type JobSpec struct {
	Protocol  int         `json:"protocol"`
	JobID     string      `json:"job_id"`
	Harness   HarnessSpec `json:"harness"`
	Sync      SyncSpec    `json:"sync"`
	Remote    string      `json:"remote"`
	CreatedAt string      `json:"created_at"`
}

// HarnessSpec selects the agent CLI and how it runs (spec 02).
type HarnessSpec struct {
	Kind           string   `json:"kind"`
	Model          *string  `json:"model,omitempty"`
	PermissionMode *string  `json:"permission_mode,omitempty"`
	Effort         string   `json:"effort,omitempty"`
	ExtraArgs      []string `json:"extra_args,omitempty"`
}

// SyncSpec selects how source reaches the remote (spec 03).
type SyncSpec struct {
	Kind        string `json:"kind"`
	RepoURL     string `json:"repo_url,omitempty"`
	RepoName    string `json:"repo_name,omitempty"`
	Ref         string `json:"ref,omitempty"`
	PushResults bool   `json:"push_results"`
}

// ErrUnsupportedProtocol is returned by LoadSpec when spec.protocol is a
// version this binary does not implement. The runner maps it to a rejected
// terminal (spec 00 §3).
var ErrUnsupportedProtocol = errors.New("unsupported protocol version")

var (
	jobIDRe    = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}-[0-9]{6}-[a-z0-9][a-z0-9-]*$`)
	repoNameRe = regexp.MustCompile(`^[A-Za-z0-9][\w.-]*$`)
)

// LoadSpec reads and version-gates spec.json. It returns ErrUnsupportedProtocol
// (wrapped) for a version mismatch so the caller can reject cleanly; a malformed
// file returns a plain error. It does not run full validation — call Validate.
func LoadSpec(jobDir string) (JobSpec, error) {
	var spec JobSpec
	raw, err := os.ReadFile(filepath.Join(jobDir, SpecFile))
	if err != nil {
		return spec, fmt.Errorf("read spec: %w", err)
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		return spec, fmt.Errorf("parse spec: %w", err)
	}
	if spec.Protocol != Version {
		return spec, fmt.Errorf("%w: %d (this binary speaks %d)", ErrUnsupportedProtocol, spec.Protocol, Version)
	}
	return spec, nil
}

// Validate enforces the spec 00 §3 hardening rules: a well-formed job id, a
// non-empty harness/sync kind, a single-segment repo name, and the load-bearing
// ref pin — a git sync's ref must be exactly dispatch/<job-id> so a malformed
// spec can never check out or push main/master (spec 06 §2).
func Validate(spec JobSpec) error {
	if !jobIDRe.MatchString(spec.JobID) {
		return fmt.Errorf("invalid job_id %q", spec.JobID)
	}
	if spec.Harness.Kind == "" {
		return errors.New("harness.kind is required")
	}
	if spec.Sync.Kind == "" {
		return errors.New("sync.kind is required")
	}
	switch spec.Sync.Kind {
	case "git-branch", "git-worktree":
		if spec.Sync.RepoName != "" && !repoNameRe.MatchString(spec.Sync.RepoName) {
			return fmt.Errorf("invalid sync.repo_name %q", spec.Sync.RepoName)
		}
		want := "dispatch/" + spec.JobID
		if spec.Sync.Ref != want {
			return fmt.Errorf("sync.ref %q is not pinned to %q", spec.Sync.Ref, want)
		}
	}
	return nil
}

// SpecPath, PromptPath, EventsPath, RunnerLogPath and ClaimPath resolve the
// fixed job-directory files.
func SpecPath(jobDir string) string      { return filepath.Join(jobDir, SpecFile) }
func PromptPath(jobDir string) string    { return filepath.Join(jobDir, PromptFile) }
func EventsPath(jobDir string) string    { return filepath.Join(jobDir, EventsFile) }
func RunnerLogPath(jobDir string) string { return filepath.Join(jobDir, RunnerLogFile) }
func ClaimPath(jobDir string) string     { return filepath.Join(jobDir, ClaimFile) }
