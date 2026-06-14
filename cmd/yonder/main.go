// Command yonder is the single Yonder binary: control plane on your laptop and
// runner on every remote, selected by subcommand (architecture §1). Phase 0
// wires the runner and the two client verbs needed to prove the invariant in
// isolation; remotes, harnesses, and sync transports land in later phases.
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/hypothetical-money-machine/yonder/internal/harness"
	"github.com/hypothetical-money-machine/yonder/internal/protocol"
	"github.com/hypothetical-money-machine/yonder/internal/runner"
)

func main() {
	// The hidden null-harness mode must be handled before normal dispatch: in
	// this mode the binary IS the agent process the runner exec'd.
	if harness.IsNullInvocation(os.Args) {
		harness.RunNullProcess(os.Args)
		return
	}

	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "run":
		cmdRun(os.Args[2:])
	case "wait":
		cmdWait(os.Args[2:])
	case "watch":
		cmdWatch(os.Args[2:])
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "yonder: unknown subcommand %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

// cmdRun is the detached runner. It always returns 0 after writing the terminal
// record — the job's outcome lives in that record, not the process exit (a
// non-zero here would mean the record itself could not be written).
func cmdRun(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	job := fs.String("job", "", "path to the job directory")
	idle := fs.Duration("idle-timeout", runner.DefaultIdleTimeout, "watchdog idle bound")
	_ = fs.Parse(args)
	if *job == "" {
		fmt.Fprintln(os.Stderr, "yonder run: --job is required")
		os.Exit(2)
	}
	if err := runner.Run(*job, runner.Config{IdleTimeout: *idle}); err != nil {
		fmt.Fprintf(os.Stderr, "yonder run: could not write terminal record: %v\n", err)
		os.Exit(1)
	}
}

// cmdWait blocks until the terminal record appears, then exits 0 iff the status
// is success (spec 00 §6). It resolves only on the record — never on silence.
func cmdWait(args []string) {
	fs := flag.NewFlagSet("wait", flag.ExitOnError)
	job := fs.String("job", "", "path to the job directory")
	poll := fs.Duration("poll", 200*time.Millisecond, "poll interval")
	deadline := fs.Duration("deadline", 0, "client-side give-up (0 = wait forever)")
	_ = fs.Parse(args)
	if *job == "" {
		fmt.Fprintln(os.Stderr, "yonder wait: --job is required")
		os.Exit(2)
	}
	var until time.Time
	if *deadline > 0 {
		until = time.Now().Add(*deadline)
	}
	for {
		if t, _ := protocol.ReadTerminal(*job); t != nil {
			fmt.Println(protocol.RenderSentinel(*t))
			if t.Status == protocol.StatusSuccess {
				os.Exit(0)
			}
			os.Exit(1)
		}
		if !until.IsZero() && time.Now().After(until) {
			// A client deadline is reported as such, never as success.
			fmt.Fprintln(os.Stderr, "yonder wait: deadline reached with no terminal record")
			os.Exit(2)
		}
		time.Sleep(*poll)
	}
}

// cmdWatch tails the event log and stops on the terminal record (spec 00 §6) —
// the only thing that ends a watch. Phase 0 polls the file; Phase 1 tails it
// over the remote transport.
func cmdWatch(args []string) {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	job := fs.String("job", "", "path to the job directory")
	poll := fs.Duration("poll", 200*time.Millisecond, "poll interval")
	_ = fs.Parse(args)
	if *job == "" {
		fmt.Fprintln(os.Stderr, "yonder watch: --job is required")
		os.Exit(2)
	}
	seen := 0
	for {
		lines, _ := readLines(protocol.EventsPath(*job))
		for ; seen < len(lines); seen++ {
			fmt.Println(lines[seen])
		}
		if t, _ := protocol.ReadTerminal(*job); t != nil {
			fmt.Println(protocol.RenderSentinel(*t))
			if t.Status == protocol.StatusSuccess {
				os.Exit(0)
			}
			os.Exit(1)
		}
		time.Sleep(*poll)
	}
}

func readLines(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []string
	start := 0
	for i := 0; i < len(b); i++ {
		if b[i] == '\n' {
			out = append(out, string(b[start:i]))
			start = i + 1
		}
	}
	return out, nil
}

func usage() {
	fmt.Fprint(os.Stderr, `yonder — dispatch coding agents to machines you own

usage:
  yonder run    --job <dir> [--idle-timeout d]   the detached runner (writes the terminal record)
  yonder wait   --job <dir> [--deadline d]       block until terminal; exit 0 iff success
  yonder watch  --job <dir>                       stream events, stop on the terminal record

(Phase 0: local job directories with the null harness + none sync. Remotes,
real harnesses, and git sync arrive in later phases.)
`)
}
