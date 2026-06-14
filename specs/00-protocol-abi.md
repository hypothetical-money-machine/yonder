# 00 — Protocol & ABI: the Yonder spine

> The stable core. Everything in specs 01–06 is an adapter *around* this. If this
> document is right and frozen, remotes, harnesses, sync transports, and UIs can
> all change without breaking compatibility. Derived from the existing
> `claude-dispatch` contract (research/00 §"The contract") and generalized.
>
> **Status:** normative for v1. Versioned: this is **Yonder Protocol v1**.

---

## 0. The one invariant

> **A job is finished if and only if its `terminal` record exists. Silence is
> never success.**

Not elapsed time, not a quiet stream, not the SSH pipe closing, not the harness
process exiting — only the presence of exactly one `terminal` record in the job's
event log marks completion. Every reliability property in Yonder derives from
this single rule. An adapter that cannot guarantee it (because a harness emits no
native terminal event, or hangs after its final message) **must** synthesize the
record from process-exit + a heartbeat timeout (spec 02 §4). The record is
mandatory on **every** exit path, including crash, kill, and provisioning
failure.

This is the part of the system that must never regress. The rest is mechanism.

---

## 1. Vocabulary

| Term | Meaning |
|------|---------|
| **Job** | One dispatched unit of work: a self-contained prompt + spec, run by one harness on one remote, producing one event log. |
| **Job id** | `<yyyy-MM-dd-HHmmss>-<slug>`, slug `^[a-z0-9][a-z0-9-]*$`. Globally unique, single-use, URL/path/branch-safe. |
| **Remote** | A place a job runs: SSH host, local subprocess, container, or cloud VM (spec 01). |
| **Harness** | The agent CLI that runs the job: `claude`, `cursor-agent`, `codex`, … (spec 02). |
| **Event log** | `events.jsonl` — the append-only, tailable NDJSON stream the orchestrator reads. |
| **Terminal record** | The single `{"type":"terminal", …}` line that ends every event log. The completion signal. |
| **Orchestrator** | The Claude Code session (or any client) that submits and monitors. Your laptop is the control plane. |
| **Runner** | The detached process on the remote that prepares the workspace, drives the harness, and writes the terminal record. |

Compatibility note: the existing system names the log `job.jsonl` and the record
`dispatch-terminal`. Yonder v1 renames to `events.jsonl` / `type:"terminal"`. A
reader **must** accept the legacy names as aliases (spec 04 §6) so the current
`claude-dispatch` boxes keep working during migration.

---

## 2. Job directory layout (the on-remote ABI)

A job is a directory. Its path is remote-specific (`C:\jobs\<id>\` on winbox,
`~/.yonder/jobs/<id>/` on posix, `/work/jobs/<id>/` in a container), but its
**contents** are fixed:

```
<job-dir>/
├── spec.json        # orchestrator-authored: what to run, where, how (§3)
├── prompt.md        # orchestrator-authored: the entire task, self-contained (§3.1)
├── events.jsonl     # runner-authored: the normalized event stream (§4)
├── runner.log       # runner-authored: wrapper diagnostics, NOT the protocol
└── claim.lock       # runner-authored: single-use claim marker (§5)
```

`spec.json` + `prompt.md` are the **inputs** (written before the runner starts).
`events.jsonl` + `runner.log` + `claim.lock` are **outputs**. Nothing else is
part of the ABI; adapters may write scratch files but readers must ignore them.

---

## 3. `spec.json` — the job spec

```jsonc
{
  "protocol": 1,                       // Yonder Protocol version (int). Required.
  "job_id": "2026-06-13-141103-build-installer",
  "harness": {                         // which agent + how (spec 02)
    "kind": "claude",                  // claude | cursor-agent | codex | gemini | amp | opencode | aider | …
    "model": "sonnet[1m]",             // harness-specific model id; null = harness default
    "permission_mode": "bypassPermissions",  // mapped per-harness; null = harness default
    "effort": "low",                   // optional, harness-specific; omitted if unsupported
    "extra_args": []                   // optional escape hatch, passed through verbatim
  },
  "sync": {                            // how source reaches the remote (spec 03)
    "kind": "git-branch",              // git-branch | git-worktree | rsync | archive | none
    "repo_url": "git@github.com:org/repo.git",
    "repo_name": "repo",               // single path segment; ^[A-Za-z0-9][\w.-]*$
    "ref": "dispatch/2026-06-13-141103-build-installer",  // pinned; never a bare branch name
    "push_results": true               // runner pushes result commits back on this ref
  },
  "remote": "winbox",                  // remote registry key (spec 01); resolved client-side
  "created_at": "2026-06-13T14:11:03Z"
}
```

Rules:
- **`protocol` gates everything.** A runner that doesn't recognize the version
  must refuse the job and write a `terminal` with `status:"failure"`,
  `detail:"unsupported protocol version N"` — never silently best-effort.
- **`harness.kind` and `sync.kind` are closed enums per version.** New kinds bump
  nothing (they're additive) but unknown kinds are a hard `failure`, not a guess.
- **`ref` is always fully-qualified and job-scoped.** A malformed spec must not be
  able to check out or push `main`/`master` (existing system pins `ref` to exactly
  `dispatch/<job-id>`; Yonder keeps that hardening — spec 06 §2).
- The spec is **declarative and complete**: a runner needs nothing but this file,
  `prompt.md`, and ambient credentials to execute. No out-of-band state.

### 3.1 `prompt.md`

The entire task, in Markdown, piped to the harness on stdin. **The remote has zero
conversation context** — the prompt must be fully self-contained. This is a
hard constraint inherited from the existing design and it is load-bearing: it's
what makes a job reproducible, replayable, and auditable. The orchestrator is
responsible for inlining everything the remote needs (file paths, acceptance
criteria, "commit your work when done").

---

## 4. `events.jsonl` — the normalized event stream

NDJSON, one JSON object per line, append-only, UTF-8, `\n`-terminated. The
orchestrator tails this file; it is the only output channel that matters.

### 4.1 Two layers: passthrough + normalized

Yonder deliberately does **not** invent a new event vocabulary for the agent's
work. The field converged on Claude Code's `stream-json` (research/03), so:

- **Passthrough layer.** Each harness's native stream-json events are written
  through **verbatim** when the harness already speaks Claude-flavored
  stream-json (`claude`, `cursor-agent`, `amp` — near-identity). Harnesses with a
  different native vocabulary (`codex`, `gemini`, `aider`) are normalized by their
  adapter into the same shape (spec 02). Readers that understand Claude
  stream-json get rich rendering for free.
- **Normalized layer.** Yonder owns exactly **two** record types it guarantees on
  top of any harness: `meta` (first line) and `terminal` (last line). These are
  the only records the protocol itself promises. Everything between them is
  harness-shaped passthrough.

A reader that understands *only* `meta` + `terminal` can still correctly submit,
detect completion, and report success/failure for **any** harness. Rich event
rendering is a progressive enhancement, not a requirement.

### 4.2 `meta` — the first record (required, exactly one)

Written by the runner before the harness starts, so the orchestrator learns the
job is live and what it's watching even if the harness never emits anything:

```json
{"type":"meta","protocol":1,"job_id":"…","harness":"cursor-agent",
 "model":"composer-2.5","remote":"winbox","started_at":"2026-06-13T14:11:05Z"}
```

### 4.3 `terminal` — the last record (required, exactly one)

```json
{"type":"terminal","protocol":1,"job_id":"…",
 "status":"success",          // success | failure | crashed | timeout | rejected
 "exit_code":0,               // harness process exit code, or runner code on pre-harness failure
 "harness":"cursor-agent",
 "sync":{"pushed":true,"dirty_files":0,"head":"a1b2c3d"},  // null if sync.kind=none
 "detail":null,               // human-readable reason on any non-success; null on success
 "finished_at":"2026-06-13T14:38:21Z"}
```

Status semantics (precise — these are contract, not vibes):

| status | meaning |
|--------|---------|
| `success` | harness exited 0 **and** result sync (push) succeeded. **Not** a claim the task's *goal* was met — the final harness `result`/`assistant` message is the human verdict. |
| `failure` | harness exited non-zero, or a required step (clone/checkout/push) failed. `exit_code` + `detail` say which. |
| `crashed` | the runner itself died unexpectedly (caught by a trap/finally that still emits the record). |
| `timeout` | the heartbeat watchdog fired — no harness output and no exit within the bound (spec 02 §4). The synthesized terminal for a hung harness. |
| `rejected` | the job was refused before running (unsupported `protocol`/`harness.kind`/`sync.kind`, failed validation, claim lost). |

The split between "session succeeded" and "task goal achieved" is intentional and
must be preserved: Yonder reports *mechanical* completion; the human/orchestrator
reads the agent's final message for the *semantic* verdict.

### 4.4 The terminal sentinel for monitors

When rendered to a line-oriented monitor (spec 04 §3), the terminal record maps
to a line beginning with the literal sentinel **`YONDER-DONE `** followed by the
status, so a zero-logic tail (e.g. the CC Monitor tool's stop-pattern) can detect
completion without parsing JSON. (Existing system uses `DONE `; Yonder uses the
namespaced sentinel to avoid collisions with harness output. Monitors accept both.)

---

## 5. Lifecycle & the single-use claim

```
submit ──► (sync push) ──► spec.json + prompt.md land on remote
                              │
                          start runner (detached, spec 01 §4)
                              │
              ┌── claim: atomically create claim.lock ──┐
              │   (lost the race? exit, write no events) │
              ▼                                          │
        write meta ──► prepare workspace (sync, spec 03) │
              │                                          │
        drive harness ──► passthrough events ────────────┤
              │                                          │
        push results (if sync.push_results) ─────────────┤
              │                                          │
        write terminal ◄── ALWAYS, every path ───────────┘
```

- **The claim is atomic and serializes double-starts.** The runner claims a job by
  atomically creating `claim.lock` (existing system: `New-Item` without `-Force`
  on the log itself; Yonder uses a dedicated lock file so the log can carry the
  `meta` line cleanly). Losing the claim race → exit immediately, write nothing.
- **Single-use.** A job id is consumed by its first successful claim. Re-running
  requires a new id. This is what makes ids safe to use as branch names and
  monitor keys.
- **Detachment is mandatory.** The runner must outlive the SSH/submit channel
  (existing system: WMI `Win32_Process.Create` on Windows; posix: `setsid` +
  `nohup` or a transient systemd-run/`disown`; spec 01 §4 per remote). The submit
  call returns once the runner is *claimed and detached*, not when the job
  finishes.

---

## 6. Exit & monitoring semantics for clients

Two client verbs, both derivable from the event log alone:

- **`wait`** — resolves exactly once, when the `terminal` record appears. Exit 0
  iff `status == "success"`. This is the background-task / notification idiom
  (spec 04 §3). It must **not** resolve on stream silence, pipe close, or timeout
  *of its own* — only on the record (or an explicit client-side deadline that is
  reported as such, never as success).
- **`watch`** — streams every event line, rendered, until the sentinel line, then
  stops the tail. Because `tail -F` goes silent (not EOF) after the terminal
  record, the watcher **must** actively stop on the sentinel; waiting for EOF
  hangs forever (the existing system's `stream_until_terminal` bug-and-fix —
  research/00 §"Streaming teardown"). Yonder keeps this as a protocol-level note:
  **the terminal record is the only thing that ends a watch.**

---

## 7. What v1 freezes vs. what stays open

**Frozen for v1 (breaking these bumps `protocol`):**
- The job-directory file set and roles (§2).
- `spec.json` required fields: `protocol`, `job_id`, `harness.kind`, `sync.kind`,
  `ref` semantics (§3).
- `events.jsonl` being NDJSON with exactly one `meta` first and one `terminal`
  last (§4.2–4.3).
- The five `terminal.status` values and their meanings (§4.3).
- The one invariant (§0).

**Open / additive (no version bump):**
- New `harness.kind` / `sync.kind` / `remote` kinds.
- New optional fields in `spec.json.harness.*` and `terminal.sync.*`.
- New passthrough event types between `meta` and `terminal`.
- The channel-push transport (spec 04 §4) — a *delivery* mechanism for the same
  records, not a new record shape.

---

## 8. Why this shape (design rationale, one paragraph each)

**Why a directory of files and not a queue/DB.** The existing system's biggest
strength is that its "protocol" is SSH + a tailable file — no daemon to run, port
to open, or service to keep alive on every remote. A job is inspectable with `ls`
and `cat`; recovery is "read the file." Yonder keeps this: the remote needs only a
filesystem and the ability to run a detached process. This is precisely what makes
the ephemeral-cloud and container remotes cheap (spec 01) — there's no Yonder
service to install, just a runner binary and a directory.

**Why passthrough + two owned records, not a full custom vocabulary.** Re-encoding
every harness into a bespoke schema would be endless adapter churn *and* would
throw away the rich rendering clients already have for Claude stream-json. By
owning only `meta` and `terminal` and passing the rest through, the protocol stays
tiny (a reader needs to understand two record types) while losing no fidelity for
the harnesses that already speak the lingua franca. The adapter's whole job
shrinks to: *guarantee exactly one `meta` and one `terminal`, normalize the
in-between if you must* (spec 02).

**Why "silence is never success."** Distributed completion detection is where
these systems rot: a dropped SSH pipe, a quiet model, a hung process all *look*
like "done." Anchoring completion to a single positive artifact — a record that is
only ever written deliberately, on every code path — converts every ambiguous
failure into an explicit `failure`/`crashed`/`timeout`, never a false success.
The cost is that every adapter must work to emit that record even when its harness
won't; that cost is the spec's central demand (spec 02 §4) and is non-negotiable.
