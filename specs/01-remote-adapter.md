# 01 — Remote Adapter: where a job runs

> The adapter that abstracts *place*. Spec 00 froze the spine — a job directory,
> a detached runner, a tailable `events.jsonl` ending in exactly one `terminal`
> record. This spec defines the **Remote**: the thing that gets the runner binary
> onto a machine, starts it **detached**, and lets the orchestrator tail what it
> writes. Everything here is mechanism *around* the spine; none of it may redefine
> the spine's vocabulary.
>
> **Status:** normative for v1. Remote kinds are an **open/additive** enum
> (spec 00 §7): new kinds ship without a `protocol` bump.

---

## 0. What a Remote owes the spine

A Remote is correct iff it can uphold three obligations, in order:

1. **Land the inputs.** Get `spec.json` + `prompt.md` into a job directory on the
   target (path is remote-specific; contents are fixed — spec 00 §2).
2. **Detach the runner.** Start the `yonder` binary as a runner that **outlives
   the submit channel** (spec 00 §5). The submit call returns when the runner is
   *claimed and detached*, not when the job finishes. This is the load-bearing
   property; §4 is the whole point of this document.
3. **Expose the outputs.** Let the orchestrator tail `events.jsonl` and fetch the
   job directory back. Completion is still **only** the `terminal` record —
   "silence is never success" is a Remote obligation too: a Remote may not report
   a job done because its transport closed.

A Remote does **not** know about harnesses or sync transports. It moves bytes and
processes; spec 02 (harness) and spec 03 (sync) run *inside* the runner once it is
detached. This separation is what keeps the matrix from exploding (§6).

---

## 1. The four axes

The teardown (research/00 §"Generalization seams") identified that a "remote" is
not one thing but a point in a 4-dimensional space. A Remote KIND is a named,
tested *combination* of these axes; the axes are the vocabulary for reasoning
about a new one.

| Axis | Question it answers | Values seen in v1 |
|------|---------------------|-------------------|
| **transport** | How do bytes + a start-signal reach the target? | `ssh`, `local-fs`, `docker-cp/exec`, `wsl`, `cloud-api+ssh` |
| **shell** | What interprets the runner's launch command? | `pwsh`, `posix-sh`, `cmd` — only matters for the *launch*; the binary is shell-agnostic once running |
| **os** | What detachment + path conventions apply? | `windows`, `linux`, `darwin` |
| **exec-env** | What process/filesystem namespace does the harness run in? | `host`, `container`, `vm`, `wsl-distro` |

The axes are **orthogonal to the runner**: because the runner is a single static
Go binary (the locked decision), `shell` and `os` collapse to "how do I copy a
file and spawn a detached process here" — they do not change what runs, only how
it is launched. This is the dividend of choosing Go: the existing system needed a
PowerShell runner *and* would have needed a POSIX twin (research/00 §"Generalization
targets" #3); Yonder ships one artifact and the axes reduce to a launch recipe.

---

## 2. The `Remote` interface (Go)

Small and honest. A Remote is a launcher + a file channel, nothing more. The
orchestrator drives the lifecycle (spec 00 §5); the Remote only provides the four
verbs the lifecycle needs.

```go
// Remote abstracts "where a job runs." One implementation per KIND (§3).
// All methods take a Context; submit-side calls must respect its deadline so a
// dead remote fails fast (cf. existing system's BatchMode=yes — research/00).
type Remote interface {
    // Resolve checks the target is reachable and runner-capable, and returns the
    // resolved job-dir path + binary status. Cheap; run before PutJob. A failed
    // Resolve is a `rejected` job (spec 00 §4.3) — never a silent best-effort.
    Resolve(ctx context.Context, jobID string) (Placement, error)

    // PutJob writes spec.json + prompt.md into the remote job dir, and ensures the
    // yonder runner binary is present at Placement.BinPath (ship-or-cache, §3).
    // Idempotent; must NOT create claim.lock (that is the runner's single-use act).
    PutJob(ctx context.Context, p Placement, spec []byte, prompt []byte) error

    // StartRunner launches `yonder run --job <dir>` DETACHED (§4) and returns once
    // the process is spawned and reparented away from the submit channel. It does
    // NOT wait for claim, meta, or terminal. Returns the detach handle for logs.
    StartRunner(ctx context.Context, p Placement) (Detached, error)

    // TailEvents returns a reader over events.jsonl that yields appended lines as
    // they are written and stays open after the writer goes quiet. The CALLER
    // stops it on the terminal sentinel — never on EOF/quiet (spec 00 §6).
    TailEvents(ctx context.Context, p Placement) (io.ReadCloser, error)

    // Fetch copies job-dir outputs (events.jsonl, runner.log, and on `none` sync
    // any result artifacts) back to the orchestrator. Pull of git results is
    // spec 03's job, not the Remote's.
    Fetch(ctx context.Context, p Placement, dst string) error
}

// Placement is the resolved on-remote location for one job.
type Placement struct {
    JobDir   string   // e.g. C:\jobs\<id>\ | ~/.yonder/jobs/<id>/ | /work/jobs/<id>/
    BinPath  string   // resolved path to the yonder runner binary on the target
    OS       string   // "windows" | "linux" | "darwin"  (drives launch recipe, §4)
    Shell    string   // "pwsh" | "posix-sh" | "cmd"
}

// Detached is a handle to a launched-and-reparented runner. It is intentionally
// thin: you cannot wait() on it (it has left our tree). Liveness is observed only
// through events.jsonl, per the one invariant.
type Detached struct {
    PID      int      // best-effort, for diagnostics/`runner.log` only
    LaunchID string   // remote-native id (WMI handle, systemd unit, container exec id)
}
```

Note the deliberate absence of a `Stop()`/`Kill()` on the hot path: a detached
runner is reaped through its own `terminal` record (including `crashed`/`timeout`
synthesis, spec 02 §4), not by the Remote reaching back in. Cancellation is a
lifecycle concern layered above (spec 04), and on the cloud kind it is fused with
teardown (§3.4).

---

## 3. Remote kinds

Each kind answers three questions: **mechanism** (transport+exec-env), **how the
binary gets there**, and **how detachment works**. The third is the one that has
historically sunk these systems.

### 3.1 `ssh` — proven (the winbox generalization)

**Mechanism.** `transport=ssh`, `exec-env=host`. The Phase-1 backbone, lifted
verbatim from the existing system and generalized from one host to a registry
(§5). Targets may be `windows` or `posix`.

**Binary delivery.** `scp` the `yonder` binary to a cached path
(`C:\yonder\bin\yonder.exe` or `~/.yonder/bin/yonder`); on subsequent jobs,
compare a version stamp and re-`scp` only on mismatch. `PutJob` ships `spec.json`
+ `prompt.md` the same way the existing system does.

**Detachment (load-bearing).**
- **Windows target:** spawn the runner with **WMI `Win32_Process.Create`**, *not*
  `Start-Process`. Windows OpenSSH kills the session's process-tree (job object)
  on disconnect; WMI-created processes live outside it and survive (research/00
  §"hard-won details"). The PAT-injection / profile-less-git hardening
  (`GIT_CONFIG_COUNT/KEY/VALUE`, pinned `USERPROFILE`/`HOME`, registry-read PAT) is
  preserved but moves *inside* the runner binary — it is now Go env-wiring before
  `exec`, not a pwsh wrapper.
- **POSIX target:** `setsid yonder run …` (new session, reparented to init), or
  `systemd-run --user --scope` where available for cgroup-clean teardown; `nohup`
  is the fallback. Redirect runner stdio to `runner.log` so the SSH channel can
  close cleanly.

`StartRunner` returns once WMI/`setsid` reports the spawn; the SSH submit channel
then closes without touching the runner.

### 3.2 `local` — the harness is here

**Mechanism.** `transport=local-fs`, `exec-env=host`, on the **orchestrator's own
machine**. No SSH, no copy. A "remote" that is right here — the fastest path to a
multi-harness demo (run `claude`, `codex`, and `cursor-agent` side-by-side on one
laptop, three job dirs).

**Binary delivery.** None. `BinPath` is the already-running `yonder` executable
(`os.Executable()`); `PutJob` is a local file write into `~/.yonder/jobs/<id>/`.

**Detachment.** `setsid` + a new process group on darwin/linux so the runner is
not killed when the orchestrator's shell exits; on a Windows orchestrator,
`CREATE_NEW_PROCESS_GROUP | DETACHED_PROCESS`. The runner double-forks away and
writes `events.jsonl` to the local job dir, which `TailEvents` reads with a plain
file tail. Because there is no network, `local` is also the reference
implementation every other kind is diffed against.

### 3.3 `container` — disposable, so safe at full permissions

**Mechanism.** `exec-env=container`, transport is `docker exec` / `docker cp`
(or `wsl -d <distro>` for the WSL variant — same shape, different exec verb).
Targets a throwaway namespace, which is the *point*: because the container is
disposable, the harness can run at `bypassPermissions` (spec 00 §3) without
risking the host — the exact posture the existing build jobs need (research/00:
acceptEdits blocks toolchain binaries; headless = nobody to approve).

**Binary delivery.** Bind-mount the host's `yonder` binary read-only into the
container (`-v /path/yonder:/usr/local/bin/yonder:ro`), or `docker cp` it once
into a named volume. `PutJob` writes into a mounted job-dir volume so outputs
survive `Fetch` even if the container is removed.

**Detachment.** Run the exec **detached at the docker layer**:
`docker exec -d <ctr> yonder run --job /work/jobs/<id>`. The `-d` flag returns
immediately and the process is owned by the container's PID 1, fully decoupled
from the orchestrator's `docker` client invocation — no `setsid` needed, the
container boundary *is* the detachment. (For `wsl`, fall back to `setsid` inside
the distro since `wsl.exe` has no detached-exec flag.) `TailEvents` is
`docker exec <ctr> tail -F` against the job dir; `Fetch` is `docker cp`.

### 3.4 `cloud` — provision-on-submit, tear-down-after (Phase 3)

**Mechanism.** `transport=cloud-api+ssh`, `exec-env=vm`. The widest new surface
in v1: a Remote that **does not exist** until a job is submitted. Submit triggers
provision → run → tear-down. Backends: Fly Machines, EC2/Lightsail, Hetzner,
GCE — abstracted behind a `Provisioner` sub-interface so the `Remote` methods stay
unchanged.

```go
// Provisioner is the extra lifecycle the cloud kind layers UNDER the Remote
// interface. Resolve() provisions; a deferred teardown fires after terminal.
type Provisioner interface {
    Provision(ctx context.Context, jobID string, size Spec) (Placement, Teardown, error)
    // Teardown is registered at provision time and MUST run on every exit path
    // (success, failure, crashed, timeout, rejected) — leaking a VM is the
    // cloud-kind analogue of a false success. Cost-control is non-negotiable.
}
```

**Binary delivery.** Bake `yonder` into the machine image/AMI, or `scp` it over
the just-provisioned SSH endpoint (reuses §3.1's delivery once the box exists).

**Detachment.** Same as `ssh`/POSIX once provisioned — `setsid`/`systemd-run`.
The new risk is not detachment but **lifecycle**: the runner must survive long
enough to write `terminal`, *and* the box must be reaped after. Teardown is
bound to the terminal record, not to the submit channel: the orchestrator (or a
watchdog on the box) destroys the VM **after** `Fetch` pulls outputs. A
provision/boot failure is a `rejected` terminal synthesized client-side (the runner
never ran); a mid-run VM death is `crashed` or `timeout` via the heartbeat
watchdog (spec 02 §4). **Open surface:** cost caps, idle-kill, spot-reclaim
handling, and credential scoping all live here and are sketched, not frozen, in v1.

---

## 4. Detachment, normatively

The submit call **must** return after — and only after — the runner is *spawned
and reparented out of the submit channel's process tree*. It must **not** wait for
the claim, the `meta` line, or the terminal record. Per kind:

| Kind | OS | Detach mechanism | Detached when |
|------|----|------------------|---------------|
| `ssh` | windows | WMI `Win32_Process.Create` | WMI returns a PID |
| `ssh` | posix | `setsid` (`systemd-run --scope` preferred) | new session leader exists |
| `local` | darwin/linux | `setsid` + new process group | child reparented to init |
| `local` | windows | `DETACHED_PROCESS` + new group | spawn returns |
| `container` | (host) | `docker exec -d` (owned by ctr PID 1) | `docker` client returns |
| `wsl` | windows host | `setsid` inside distro | session leader exists |
| `cloud` | vm/posix | `setsid` / `systemd-run` post-provision | as `ssh`/posix |

The single rule under all rows: **after submit returns, the only way to observe
the job is through `events.jsonl`.** No Remote may offer a back-channel "is it
done?" that bypasses the terminal record — that would reintroduce exactly the
silence-equals-success bug the spine outlaws (spec 00 §0).

---

## 5. The remote registry

N remotes are configured **client-side** in `~/.yonder/remotes.toml` and resolved
by the `remote` key in `spec.json` (spec 00 §3). The registry is orchestrator-only
state; nothing about it lands on the target. Unknown keys are a `rejected` job, not
a guess (spec 00 §3 rules).

```toml
# ~/.yonder/remotes.toml — resolved by spec.json.remote (client-side only)

[remotes.winbox]            # the proven one: generalized single host → registry entry
kind        = "ssh"
os          = "windows"
host        = "10.211.55.5"
user        = "builder"
shell       = "pwsh"
job_root    = 'C:\jobs'
bin_path    = 'C:\yonder\bin\yonder.exe'
git_pat_env = "DISPATCH_GIT_PAT"   # machine-wide PAT for profile-less git (§3.1)

[remotes.linbuild]          # posix SSH host
kind     = "ssh"
os       = "linux"
host     = "build01.internal"
user     = "ci"
shell    = "posix-sh"
job_root = "~/.yonder/jobs"
detach   = "systemd-run"           # else "setsid"

[remotes.here]              # local subprocess — fastest multi-harness demo
kind     = "local"
job_root = "~/.yonder/jobs"
# no host/user/bin_path: BinPath = os.Executable()

[remotes.box]               # disposable container, safe at bypassPermissions
kind         = "container"
engine       = "docker"
image        = "yonder/devbox:2026.06"
job_root     = "/work/jobs"
mount_binary = true                # bind-mount host yonder:ro
permissions  = "bypassPermissions" # advisory default; spec.json still wins

[remotes.burst]             # Phase 3: provision-on-submit ephemeral VM
kind        = "cloud"
provider    = "fly"
region      = "iad"
size        = "performance-2x"
idle_kill   = "20m"                # cost-control; teardown bound to terminal (§3.4)
image       = "yonder/runner:2026.06"
```

A job picks its place with one word: `"remote": "burst"`. The orchestrator reads
the entry, selects the `Remote` implementation by `kind`, and the four axes (§1)
fall out of the entry's fields. Heterogeneity is free — the four entries above are
four different `(transport, shell, os, exec-env)` points behind one interface.

---

## 6. Readiness & phasing

| Kind | Mechanism (transport / exec-env) | Detach | v1 phase | Open risks |
|------|----------------------------------|--------|----------|------------|
| `ssh` (win) | ssh / host | WMI Create | **1 — proven** | binary version drift across boxes; PAT scoping |
| `ssh` (posix) | ssh / host | setsid/systemd-run | **1** | systemd-run availability; non-systemd hosts → nohup |
| `local` | local-fs / host | setsid / detached | **1 — trivial** | resource contention with orchestrator; no isolation |
| `container` | docker exec / container | `docker exec -d` | **2** | image provenance; mount perms; volume-fetch races |
| `wsl` | wsl / wsl-distro | setsid in distro | **2** | no detached-exec flag; distro path translation |
| `cloud` | cloud-api+ssh / vm | setsid post-provision | **3 — most new surface** | cost leak on teardown miss; boot-fail → rejected; spot reclaim; credential scope |

Phase gating is deliberate: Phases 1–2 reuse detachment mechanisms that already
exist or are one syscall away; Phase 3 (`cloud`) is the only kind that needs a
genuinely new subsystem (`Provisioner` + lifecycle + cost-control) and is
therefore sequenced last.

---

## 7. Why this shape (design rationale)

**Why one static Go binary as both CLI and runner.** The existing system's
hardest-to-port piece was the PowerShell-only runner (research/00 §"targets" #3):
generalizing meant either maintaining a pwsh runner *and* a POSIX twin, or shipping
one artifact everywhere. One static binary collapses the `shell` and `os` axes from
"what runs" to "how it's launched" — a throwaway cloud VM or a fresh container
needs only the binary plus a job directory, with zero runtime to provision. The
container and cloud kinds are cheap precisely because there is no Yonder *service*
to install; that cheapness is a direct consequence of the spine's "directory of
files, not a daemon" choice (spec 00 §8) meeting a dependency-free runner.

**Why the interface is four verbs and no `Stop`.** A Remote that could reach back
in and kill a runner would tempt clients to treat process-death as completion —
the precise anti-pattern the one invariant forbids. By making the only post-submit
observation channel `events.jsonl`, the interface *structurally* prevents
silence-equals-success: there is nowhere to ask "did it die?" except the terminal
record. Cancellation and teardown live one layer up (spec 04) and on `cloud` are
fused with reaping the VM, where the cost of a leak makes the discipline
self-enforcing.

**Why detachment is per-kind and load-bearing.** The existing system's two most
expensive bugs were both detachment failures (WMI vs. `Start-Process`; the
profile-less git crash — research/00 §"hard-won details"). Detachment is where the
runner crosses from "the orchestrator's child" to "an independent thing that owes
us a terminal record," and every kind crosses that line differently. Naming the
mechanism per row (§4) — and refusing to call submit "done" until the crossing is
confirmed — is how the spine's guarantee survives contact with five different
operating environments.

---

## 8. Cross-spec dependencies (what others must honor)

- **Spec 02 (harness)** must do `crashed`/`timeout` synthesis *inside the detached
  runner*, because §2's interface has no `Stop`/`Wait` — the Remote cannot reach in
  to reap a hung harness. The heartbeat watchdog is the only reaper.
- **Spec 03 (sync)** runs *inside* the runner after detachment; it must work in a
  profile-less / credential-thin environment (the §3.1 git-PAT injection is a sync
  concern surfaced by the Remote, not a Remote feature).
- **Spec 04 (clients)** owns cancellation/teardown and, for `cloud`, must bind VM
  destruction to the terminal record (§3.4), never to the submit channel or a
  timer — on pain of cost leaks.
- **Spec 06 (security)** must extend `ref`-pinning and id/repo-name validation to
  every new transport string-splice (WMI command, `docker exec` argv, cloud
  user-data), exactly as the existing system hardened the pwsh splice.
