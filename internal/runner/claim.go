package runner

import (
	"encoding/json"
	"os"
	"time"

	"github.com/hypothetical-money-machine/yonder/internal/protocol"
)

// claimOutcome is the result of trying to take a job's single-use claim.
type claimOutcome int

const (
	claimFresh        claimOutcome = iota // we created the lock; run normally
	claimAlreadyDone                      // a terminal already exists; nothing to do
	claimLostLive                         // another live runner owns it; write nothing
	claimDeadTakeover                     // prior runner died without a terminal; resolve as crashed
)

// claimInfo is the JSON payload written into claim.lock.
type claimInfo struct {
	PID       int    `json:"pid"`
	Host      string `json:"host"`
	StartedAt string `json:"started_at"`
	JobID     string `json:"job_id"`
}

// acquireClaim atomically claims a job by O_EXCL-creating claim.lock. If the
// lock already exists it distinguishes three cases: the job is already finished,
// a live runner owns it, or the owning runner died without writing a terminal
// (the case a supervising re-run must resolve as crashed — spec 00 §5,
// milestone 0). prevPID is the dead owner's pid on a takeover.
func acquireClaim(jobDir, jobID string) (outcome claimOutcome, prevPID int, err error) {
	path := protocol.ClaimPath(jobDir)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err == nil {
		host, _ := os.Hostname()
		info := claimInfo{PID: os.Getpid(), Host: host, StartedAt: time.Now().UTC().Format(time.RFC3339), JobID: jobID}
		b, _ := json.Marshal(info)
		_, werr := f.Write(b)
		cerr := f.Close()
		if werr != nil {
			return claimFresh, 0, werr
		}
		if cerr != nil {
			return claimFresh, 0, cerr
		}
		return claimFresh, 0, nil
	}
	if !os.IsExist(err) {
		return claimLostLive, 0, err
	}

	// The lock exists. Decide whether the owner is alive, dead, or done.
	if protocol.HasTerminal(jobDir) {
		return claimAlreadyDone, 0, nil
	}
	info, rerr := readClaim(path)
	if rerr != nil {
		// Unreadable lock with no terminal: treat conservatively as a live
		// owner so we never double-run. A human/doctor can clear it.
		return claimLostLive, 0, nil
	}
	host, _ := os.Hostname()
	if info.Host == host && !processAlive(info.PID) {
		return claimDeadTakeover, info.PID, nil
	}
	return claimLostLive, info.PID, nil
}

func readClaim(path string) (claimInfo, error) {
	var info claimInfo
	b, err := os.ReadFile(path)
	if err != nil {
		return info, err
	}
	return info, json.Unmarshal(b, &info)
}
