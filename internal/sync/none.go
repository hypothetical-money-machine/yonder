package sync

import "github.com/hypothetical-money-machine/yonder/internal/protocol"

// noneSync is the Phase-0 sync: no source movement at all. The harness runs in
// the job directory itself and nothing is pushed, so the terminal's sync field
// stays null (spec 00 §4.3).
type noneSync struct{}

func init() { Register(noneSync{}) }

func (noneSync) Kind() string { return "none" }

func (noneSync) Prepare(_ protocol.JobSpec, jobDir string) (string, error) {
	return jobDir, nil
}

func (noneSync) PushResults(protocol.JobSpec, string) (*protocol.SyncResult, error) {
	return nil, nil
}
