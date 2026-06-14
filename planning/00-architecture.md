# 00 — Implementation Architecture: one Go binary, four adapter seams

> How the specs become code. This doc fixes the **shape** of the build — the
> single-binary subcommand model, the Go package layout, and how the four adapter
> interfaces (Remote / Harness / Sync, plus the plugin surface) compose — so the
> phased roadmap (`planning/01-roadmap.md`) has something concrete to stage onto.
>
> Decisions it implements: single static Go binary (control plane **and** runner),
> CC-plugin-native, SSH-tail monitors primary / channels optional, Mode 2
> documented-only. Name: **Yonder**.

---

## 1. One binary, several hats

`yonder` is a single statically-linked Go binary. It is **both** the control-plane
CLI on your laptop **and** the runner that lands on every remote — the same bytes,
selected by subcommand. This is the whole reason Go won the language vote: a
throwaway cloud VM or a minimal container gets *one scp/COPY* and has the complete
runtime, no interpreter, no module install (spec 01 §3, spec 06 §8).

```
yonder submit  <prompt> --remote R --harness H [...]   # control plane: build spec, Push (sync), PutJob, StartRunner
yonder watch   <job-id>                                # control plane: TailEvents → render → stop on YONDER-DONE
yonder wait    <job-id>                                # control plane: block to terminal; exit 0 iff success
yonder status  <job-id> | yonder jobs | yonder pull <job-id>
yonder remotes [add|ls|check]                          # control plane: the remote registry (spec 01 §5)

yonder run     --job <dir>                             # THE RUNNER (detached on the remote): claim→meta→prepare→drive→push→terminal
yonder mcp                                             # thin MCP server (stdio) exposing the fast verbs (spec 04 §2)
yonder doctor  --remote R                              # preflight: reachability, binary version, harness+auth probe
```

The split mirrors spec 00 §5's lifecycle exactly: everything above the line is the
orchestrator; `yonder run` is the detached runner that owns the one invariant
(write exactly one `terminal`, on every path). `yonder mcp` is a *thin* re-export
of the control-plane verbs over MCP — it shells the same internal functions, it is
not a second implementation.

---

## 2. Package layout

```
yonder/
├── cmd/yonder/                 # main(): subcommand dispatch only, no logic
├── internal/
│   ├── protocol/               # spec 00 — THE FROZEN CORE. No deps on adapters.
│   │   ├── spec.go             #   JobSpec, Harness/Sync spec structs, protocol version gate
│   │   ├── event.go            #   meta + terminal records, NDJSON read/write, legacy aliases
│   │   └── sentinel.go         #   YONDER-DONE rendering + match (spec 00 §4.4)
│   ├── remote/                 # spec 01 — Remote interface + one file per kind
│   │   ├── remote.go           #   interface, Placement, Detached, registry
│   │   ├── ssh.go  local.go  container.go  cloud.go
│   │   └── provision/          #   cloud Provisioner sub-iface (fly, ec2, gce) — Phase 3
│   ├── harness/                # spec 02 — Harness interface + one file per CLI
│   │   ├── harness.go          #   interface, Terminal, ModelBinding, registry
│   │   ├── claude.go  cursor.go  codex.go  gemini.go  amp.go  opencode.go  cline.go  goose.go  aider.go
│   │   └── watchdog.go         #   the heartbeat/timeout synthesis (spec 02 §4) — harness-agnostic
│   ├── sync/                   # spec 03 — Sync interface + one file per kind
│   │   ├── sync.go             #   Sender/Receiver split, registry
│   │   └── gitbranch.go  gitworktree.go  rsync.go  archive.go  none.go
│   ├── runner/                 # `yonder run`: orchestrates claim→meta→prepare→drive→push→terminal
│   │   └── runner.go           #   the ONLY place the invariant lives; wraps everything in a terminal-on-defer
│   ├── control/                # `submit/watch/wait/status/jobs/pull`: orchestrator-side flows
│   ├── mcp/                    # `yonder mcp`: thin Go-MCP-SDK server over control/
│   ├── secret/                 # spec 06 — fromSecret resolution, GIT_CONFIG_COUNT injection, no-disk/no-log
│   └── config/                 # remotes.toml + defaults (config.json compatible w/ existing system)
├── plugin/                     # the shipped CC plugin (spec 04) — packaged into releases
│   ├── .claude-plugin/{plugin.json, marketplace.json}
│   ├── skills/dispatch/SKILL.md
│   ├── .mcp.json               #   → `yonder mcp`
│   ├── monitors/monitors.json  #   → `yonder watch` (the universal transport)
│   └── agents/dispatch-runner.md
└── runners-legacy/             # the existing pwsh runner, kept until Go runner reaches parity on winbox
```

The dependency rule is one-directional and strict: **`protocol/` imports nothing
from the adapters; every adapter imports `protocol/`; `runner/` and `control/`
import the adapter registries.** This is what keeps the frozen ABI frozen — the
spine can't accidentally take a dependency on a harness quirk.

---

## 3. How the four seams compose at runtime

The runner is a straight line through the four interfaces, wrapped so the terminal
record is unconditional:

```go
// internal/runner/runner.go — the heart. Pseudocode, but the control flow is exact.
func Run(jobDir string) {
    spec := protocol.LoadSpec(jobDir)             // protocol-version gate; reject on unknown (spec 00 §3)
    term := protocol.Terminal{Status: "crashed"}  // pessimistic default — overwritten only on a real outcome
    defer func() { protocol.WriteTerminal(jobDir, term) }()   // §0 invariant: fires on ANY return, incl. panic

    if !claim(jobDir) { return }                  // single-use; lost race → write nothing, exit (spec 00 §5)
    protocol.WriteMeta(jobDir, spec)              // first line — job is now observably live

    h := harness.For(spec.Harness.Kind)           // spec 02 registry
    s := sync.For(spec.Sync.Kind)                 // spec 03 registry
    cred := secret.Resolve(spec)                  // spec 06: into this process tree only, never to disk/log

    workdir, err := s.Prepare(spec)               // gate: wrong/partial tree → failure, never a run
    if err != nil { term = fail("sync.prepare", err); return }

    argv, env := h.Command(spec, workdir)
    term = watchdog.Drive(h, argv, env, cred, jobDir)  // spec 02 §4: runs harness, normalizes, OWNS terminal synthesis
    if term.Status == "success" && spec.Sync.PushResults {
        head, dirty, pushed, err := s.PushResults(workdir)
        term.Sync = protocol.SyncResult{head, dirty, pushed}
        if err != nil { term = fail("sync.push", err) }
    }
}
```

`watchdog.Drive` is where spec 02 §4 makes "silence is never success" true for
every harness: it tees the harness's stdout through `h.Normalize`, watches
`h.DetectTerminal`, and runs the heartbeat clock so a harness that emits no native
terminal (or hangs) still resolves to `success`/`failure`/`timeout` — never
silence. The Remote (spec 01) deliberately has **no** `Stop`/`Wait`: reaping is
the runner's job, observed only through `events.jsonl`. This is the single most
important structural decision and the package layout enforces it (the `remote`
package literally cannot reach into a running harness).

The orchestrator side is the mirror image — `control.Submit` calls
`sync.Push` → `remote.PutJob` → `remote.StartRunner` and returns as soon as the
runner is detached (spec 00 §5); `control.Watch` calls `remote.TailEvents` and
stops on the sentinel; `control.Wait` does the same but emits one completion.

---

## 4. Adapter registries = the extension points

Each seam is a small registry keyed by the spec enum, so adding a harness/remote/
sync kind is *one new file + one `Register` call*, never a core edit:

```go
func init() { harness.Register("cursor-agent", cursorAgent{}) }   // harness/cursor.go
func init() { remote.Register("container", containerRemote{}) }   // remote/container.go
func init() { sync.Register("git-worktree", gitWorktree{}) }      // sync/gitworktree.go
```

Unknown kind → `rejected` terminal (spec 00 §3), never a guess. This is also the
seam a future third-party plugin could extend (out of scope for v1, but the
registry shape keeps the door open).

---

## 5. Build, release, supply chain (spec 06 §8)

- **Reproducible static builds**, cross-compiled for darwin/linux/windows ×
  amd64/arm64 from one CI matrix (`CGO_ENABLED=0`). The runner that lands on a
  remote is byte-identical to a published, checksummed artifact.
- **Signed releases** (cosign/Sigstore) + SBOM; the binary's whole point is that a
  remote can trust the copy it received. Minimal dependency tree (Go MCP SDK,
  an SSH lib, cloud SDKs behind build tags so the core binary stays lean).
- **`yonder` self-update / version pinning**: `PutJob` checks the remote binary's
  version against the control plane's and ships-or-refuses on mismatch (spec 01
  §3), so a job never runs against a stale runner with a different ABI.
- **The plugin ships in the same release** so `/plugin install` and the binary are
  always version-matched; the marketplace manifest pins the binary checksum.

---

## 6. Migration from `claude-dispatch` (don't break winbox)

The existing system stays runnable throughout. Two compatibility guarantees carry
the migration (spec 00 §1, spec 04 §6):

1. The Go reader accepts the legacy `job.jsonl` / `dispatch-terminal` / `DONE `
   names as aliases, so the **current pwsh runner on winbox keeps working** while
   the Go runner is brought to parity.
2. `runners-legacy/` keeps the pwsh runner in-tree until `yonder run` passes the
   same winbox smoke test (cross-OS MSBuild job) the original passed. Only then is
   winbox repointed at the Go binary and the pwsh runner retired.

So Phase 1 (next doc) is not a rewrite-and-pray — it's "stand up the Go binary
beside the working system, prove parity on the one remote that already works, then
generalize."
