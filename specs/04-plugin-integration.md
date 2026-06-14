# 04 — Plugin & Claude Code Integration: the native surface

> How Yonder presents itself to a Claude Code session. Spec 00 froze the wire
> (`spec.json` / `events.jsonl` / the `terminal` record). This document specifies
> the **client-side adapter**: the plugin layout, the MCP tool surface, the
> `/dispatch` skill, the monitor transport, and the optional channel upgrade.
> Everything here is a *delivery* mechanism for the spec-00 records; it adds no new
> record shape (spec 00 §7 "open/additive").
>
> **Status:** normative for v1. Primary source: research/01.

---

## 0. The one design constraint that shapes everything below

> **No verb that can run longer than a few seconds may block inside an MCP tool
> call.** The MCP per-server `timeout` is a hard wall-clock cap on a single tool
> call, and progress notifications do **not** extend it (research/01 §2).

A coding job runs for minutes to hours. Therefore the long-lived verbs — `watch`
and `wait` — must **never** be MCP tools. They ride a **monitor** (primary,
universal) or a **channel** (progressive enhancement). The fast verbs that return
immediately — `submit`, `status`, `result`, `pull`, `list_remotes`, `list_jobs` —
are MCP tools. This split is not stylistic; it is forced by the platform, and
violating it produces tool-call timeouts that look like job failures while the job
is still running. This is the client-side mirror of spec 00 §0: silence (here, a
timed-out tool call) is never success.

---

## 1. Packaging: one plugin

Yonder ships as a **single Claude Code plugin** distributed through a GitHub
marketplace. One install (`/plugin install yonder@yonder`) lands the skill, the
MCP server, the monitor, the optional subagent, and the manifests. The plugin is a
thin client shell; all logic lives in one static Go binary `yonder` on `PATH`
(`bin/yonder`), and the MCP server is that same binary under `yonder mcp`.

### 1.1 Concrete tree

```
yonder/                                  # the plugin == the marketplace repo root
├── .claude-plugin/
│   ├── plugin.json                      # manifest (only file allowed in here)
│   └── marketplace.json                 # marketplace listing
├── bin/
│   └── yonder                           # the single static Go binary (on PATH when enabled)
├── skills/
│   └── dispatch/
│       └── SKILL.md                     # the /dispatch verbs (submit + read verbs)
├── agents/
│   └── dispatch-runner.md               # OPTIONAL in-session orchestrator subagent
├── monitors/
│   └── monitors.json                    # PRIMARY transport: `yonder watch <job>` per job
└── .mcp.json                            # `yonder mcp` — fast tools + (gated) channel capability
```

> Layout rule (research/01 §1): **only** `plugin.json` and `marketplace.json` live
> in `.claude-plugin/`. `skills/`, `agents/`, `monitors/`, `.mcp.json`, `bin/` are
> all at the plugin **root**. Putting them under `.claude-plugin/` silently breaks
> discovery.

### 1.2 `.claude-plugin/plugin.json`

```jsonc
{
  "name": "yonder",
  "description": "Dispatch headless coding-agent jobs to N remotes; monitor via the terminal record.",
  "version": "1.0.0",
  "author": { "name": "Yonder", "email": "yonder@example.com" },
  "userConfig": {
    "REMOTES_FILE": {                    // path to the remote registry (spec 01)
      "description": "Path to remotes.jsonc (SSH hosts, cloud, containers).",
      "default": "${CLAUDE_PLUGIN_DATA}/remotes.jsonc",
      "sensitive": false
    },
    "DEFAULT_REMOTE": { "description": "Remote used when none is given.", "default": "" },
    "DEFAULT_HARNESS": { "description": "Harness used when none is given.", "default": "claude" }
  }
}
```

`${CLAUDE_PLUGIN_DATA}` is the persistent state dir that survives plugin updates
(research/01 §1) — Yonder caches the per-remote registry and a local job index
there. `${CLAUDE_PLUGIN_ROOT}` is the ephemeral install dir (used to resolve
`bin/yonder`). User config is exposed to the binary as `${user_config.KEY}` in
manifests and `CLAUDE_PLUGIN_OPTION_<KEY>` in the environment.

### 1.3 `.claude-plugin/marketplace.json`

```jsonc
{
  "name": "yonder",
  "owner": { "name": "Yonder", "email": "yonder@example.com" },
  "plugins": [
    {
      "name": "yonder",
      "source": "./",                    // plugin lives at repo root
      "description": "Dispatch headless coding-agent jobs to N remotes running N harnesses.",
      "category": "automation",
      "version": "1.0.0"
    }
  ]
}
```

Install path: `/plugin marketplace add <owner>/yonder` then
`/plugin install yonder@yonder`. Set `version` for stable releases (must bump on
change) or omit for commit-SHA pinning (research/01 §1).

---

## 2. The MCP tool surface

`.mcp.json` declares one stdio server, `yonder`, which is the binary under the
`mcp` subcommand. **Every tool here is fast and returns immediately** — it reads or
writes a file, kicks off a detached runner, or runs one `git`/`ssh` command. None
of them tail, poll, or wait.

### 2.1 `.mcp.json`

```jsonc
{
  "mcpServers": {
    "yonder": {
      "type": "stdio",
      "command": "${CLAUDE_PLUGIN_ROOT}/bin/yonder",
      "args": ["mcp"],
      "env": {
        "YONDER_REMOTES_FILE": "${user_config.REMOTES_FILE}",
        "YONDER_DEFAULT_REMOTE": "${user_config.DEFAULT_REMOTE}",
        "YONDER_DEFAULT_HARNESS": "${user_config.DEFAULT_HARNESS}"
      },
      "timeout": 30000                   // 30s HARD cap per tool call — all tools finish well under it
    }
  }
}
```

The MCP server is a thin Go layer over the same binary, built on the official Go
MCP SDK. Tool names surface as `mcp__plugin_yonder_yonder__<tool>` (research/01 §2).

### 2.2 Tools (name · args · return)

| Tool | Args | Returns | Blocks? |
|------|------|---------|---------|
| `submit` | `{prompt, remote?, harness?, model?, sync?, permission_mode?, effort?}` | `{job_id, remote, harness, ref, monitor_hint}` | No — pushes source, drops `spec.json`/`prompt.md`, starts the **detached** runner, returns once *claimed & detached* (spec 00 §5). |
| `status` | `{job_id}` | `{job_id, state, started_at, last_event_at, terminal?}` where `state ∈ running\|terminal\|unknown` | No — reads `meta` + last line of `events.jsonl`. |
| `result` | `{job_id}` | `{job_id, status, exit_code, sync, detail, final_message}` | No — reads the `terminal` record + the harness's final `result`/`assistant` message. |
| `pull` | `{job_id, into?}` | `{ref, head, files_changed, pulled}` | No — `git fetch` of `dispatch/<job_id>` (spec 00 §3). |
| `list_remotes` | `{}` | `{remotes: [{name, kind, harnesses, reachable?}]}` | No — reads the registry (spec 01). |
| `list_jobs` | `{remote?, state?, limit?}` | `{jobs: [{job_id, remote, harness, state, started_at}]}` | No — reads the local index + optional `ssh ls`. |

Notes that are contract, not convenience:

- **`submit` returns before the job finishes.** Its `monitor_hint` is the string a
  caller can hand to the monitor/channel (`job_id`). It is a programming error for
  `submit` to wait for completion (§0).
- **`status` and `result` resolve completion only from the `terminal` record**
  (spec 00 §0). `state:"running"` means *no terminal record yet* — it is **not** a
  claim of liveness and never a claim of success. `state:"unknown"` is returned
  when neither `meta` nor `events.jsonl` can be read (remote unreachable), and must
  never be reported as either running or done.
- **`result.status` carries the five spec-00 values verbatim**
  (`success|failure|crashed|timeout|rejected`); `final_message` is the *semantic*
  verdict, `status` is the *mechanical* one (spec 00 §4.3).

There is deliberately **no `watch` tool and no `wait` tool**. They cannot exist as
MCP tools without violating §0. They live in §3–§5.

---

## 3. The `/dispatch` skill

`skills/dispatch/SKILL.md` is the user-facing verb surface and, just as
importantly, the place the orchestrating session is **taught to monitor
correctly**. The skill never tails a log itself; it submits, then hands the job to
the monitor (§4) or channel (§5), and reads completion only from the terminal
record (via the `status`/`result` MCP tools).

```markdown
---
name: dispatch
description: >-
  Dispatch a headless coding-agent job to a remote and monitor it to completion.
  Submit a self-contained task; watch live via the Yonder monitor; resolve ONLY
  on the terminal record. Use for "run this on winbox", "dispatch to the GPU box",
  "fan this out across remotes".
argument-hint: "<task> [--remote <name>] [--harness <kind>] [--model <id>]"
allowed-tools:
  - mcp__plugin_yonder_yonder__submit
  - mcp__plugin_yonder_yonder__status
  - mcp__plugin_yonder_yonder__result
  - mcp__plugin_yonder_yonder__pull
  - mcp__plugin_yonder_yonder__list_remotes
  - mcp__plugin_yonder_yonder__list_jobs
  - Monitor
disable-model-invocation: true   # submit has side effects; the user controls timing
---

# Dispatch a job

## Verbs
- **submit** — call `submit`. The prompt MUST be fully self-contained: the remote
  has zero conversation context (spec 00 §3.1). Inline every file path, acceptance
  criterion, and "commit your work when done". Report the returned `job_id`.
- **watch** — after submit, start the Yonder **monitor** on the `job_id` (it runs
  `yonder watch <job_id>`). Render the lines it streams. See "Completion" below.
- **wait** — for a single completion with no live render, use the background-task
  idiom (§ below): one notification when the terminal record appears.
- **result** — call `result`. Report `status` (mechanical) AND `final_message`
  (the agent's semantic verdict). They are different things (spec 00 §4.3).
- **pull** — call `pull` to fetch `dispatch/<job_id>` into the working tree.

## Completion — the rule you must not break
A job is done IF AND ONLY IF its terminal record exists (spec 00 §0).
- A quiet monitor is NOT done. `tail -F` goes silent after the last line; silence
  is not completion. Do not conclude success because output stopped.
- The monitor emits a line beginning with the literal sentinel `YONDER-DONE `
  followed by the status. THAT line — and only that line — ends the watch.
- After the sentinel, call `result` to read the structured terminal record. Resolve
  success ONLY when `status == "success"`. Report `failure|crashed|timeout|
  rejected` as the failures they are, with `detail`.
- If the monitor stops WITHOUT a `YONDER-DONE ` line, the job is NOT done — the
  transport dropped. Re-attach the monitor or poll `status`; never report success.
```

The skill body stays under 500 lines (research/01 §3) and persists across turns,
so the completion rule is in front of the model for the life of the job.

---

## 4. Monitors — the primary, universal transport

The monitor is the **day-one path for everyone**. It requires no Anthropic auth, no
allowlist, no preview flag, and works on Bedrock/Vertex/Foundry and under model
routing. `monitors/monitors.json` declares one monitor that runs `yonder watch
<job>`, which SSH-tails the remote `events.jsonl`, renders each line, and — when it
reaches the `terminal` record — prints the **`YONDER-DONE `** sentinel line so the
CC Monitor tool's stop-pattern fires (spec 00 §4.4).

### 4.1 `monitors/monitors.json`

```jsonc
{
  "monitors": [
    {
      "name": "yonder-watch",
      "description": "Tail a Yonder job's events.jsonl over SSH; render lines; stop on the terminal record.",
      "command": "${CLAUDE_PLUGIN_ROOT}/bin/yonder",
      "args": ["watch", "${input}"],          // ${input} = the job_id the session hands in
      "stopPattern": "^YONDER-DONE ",         // the sentinel line ends the monitor
      "stopOnExit": true                       // process exit (clean teardown) also ends it
    }
  ]
}
```

### 4.2 What `yonder watch <job>` does (and why it can't just be `tail`)

```go
// yonder watch <job_id>  — pseudocode of the load-bearing teardown
func watch(job string) error {
    r := resolveRemote(job)                          // spec 01 registry
    // tail -F follows rotation and keeps the pipe open after the last write
    s := sshTailF(r, eventsPath(job))                // streams events.jsonl lines
    for line := range s.Lines() {
        rec := parseNDJSON(line)                      // tolerate non-JSON harness noise
        render(rec)                                   // pretty passthrough render (spec 00 §4.1)
        if rec.Type == "terminal" {                   // spec 00 §4.3 — the ONLY completion signal
            fmt.Printf("YONDER-DONE %s\n", rec.Status) // sentinel: stops the CC Monitor (spec 00 §4.4)
            return nil                                 // STOP the tail ourselves — do NOT wait for EOF
        }
    }
    // Reaching here = the pipe closed with no terminal record: transport drop, NOT success.
    return fmt.Errorf("watch ended without terminal record for %s", job)
}
```

The crucial bug-and-fix from spec 00 §6: `tail -F` does **not** EOF after the
terminal record — it goes silent. A watcher that waits for EOF hangs forever. The
watcher therefore **actively stops on the terminal record** and emits the sentinel.
A silent monitor is never treated as completion (spec 00 §0). If the SSH pipe drops
before the terminal record, `watch` exits non-zero and the session re-attaches or
falls back to polling `status` — it does not infer success.

> Availability caveat (research/01 §4): plugin monitors are off on
> Bedrock/Vertex/Foundry and when telemetry is disabled. When monitors are
> unavailable, the session degrades to **polling `status`** on an interval — still
> correct, just pull instead of push. The product is fully functional with neither
> monitor nor channel: `submit` + poll `status`/`result` always works.

---

## 5. Channels — progressive enhancement only

A channel **upgrades** the UX from poll to push: a job's live progress and its
terminal record are injected into the open session **unprompted**, and an approval
prompt can be relayed to the user's phone. Channels are **strictly optional**. The
product never depends on them. Yonder **feature-detects** the channel capability at
session start and **silently falls back to monitors** (§4) when it is unavailable.

### 5.1 Why optional, not load-bearing (the gates)

Channels are a research preview with hard limits (research/01 §4, §"Adversarial
verification" claim 5):

- Require **Anthropic auth** (claude.ai or Console API key); **not available on
  Bedrock / Vertex / Foundry**.
- Need admin `channelsEnabled` on Team/Enterprise.
- **Custom channels are allowlist-gated.** Until Yonder's channel is on Anthropic's
  curated allowlist, it only runs with
  `--dangerously-load-development-channels` or an org's `allowedChannelPlugins`.
- Opt in per session: `--channels plugin:yonder@yonder`.

These gates are exactly why monitors (§4), not channels, are the spine. If any user
flow assumed a channel, Yonder would be unusable for the majority who can't load
one. The viral wedge (§7) is the plugin + monitor working for *everyone* on install.

### 5.2 The channel server (same binary, gated capability)

The channel is the **same** `yonder mcp` server, additionally declaring the
experimental `claude/channel` capability and pushing `notifications/claude/channel`
events. It runs the same poller/tailer as `yonder watch`, but instead of printing
lines it emits channel notifications.

```go
// yonder mcp, with --channel: declares claude/channel and pushes events into the live session.
caps := mcp.Capabilities{
    Experimental: map[string]any{"claude/channel": map[string]any{}}, // makes it a channel
}
// On each job event: push it into the OPEN session, unprompted.
srv.Notify("notifications/claude/channel", map[string]any{
    "source": "yonder",
    "job_id": job,
    "kind":   rec.Type,                 // passthrough | "terminal"
    "body":   render(rec),              // arrives wrapped as <channel source="yonder" job_id="…">…</channel>
})
// Terminal record => the completion event the agent reacts to instantly:
if rec.Type == "terminal" {
    srv.Notify("notifications/claude/channel", map[string]any{
        "source": "yonder", "job_id": job, "kind": "terminal", "status": rec.Status,
        "body": fmt.Sprintf("YONDER-DONE %s — %s", rec.Status, rec.Detail),
    })
}
```

Mapping to spec 00: **absence of a channel event means still-running; the terminal
event is the single positive completion signal** — the same invariant as §0, now
pushed instead of polled. The channel never invents completion; it relays the
exact `terminal` record.

### 5.3 Permission relay (optional within optional)

When channels are available **and** Yonder gates inbound senders, it may declare
`claude/channel/permission` to relay a remote job's approval prompt to the user's
phone (yes/no verdict; the local dialog stays open; first answer wins —
research/01 §4). This is a leaf enhancement: declared only if the permission-relay
flow is configured, absent otherwise, and never required to complete a job.

### 5.4 Feature detection & fallback

```
session start
  ├─ channel capability negotiated AND auth is first-party Anthropic?
  │     └─ yes → push transport (live events + terminal pushed into session)
  └─ no (Bedrock/Vertex/Foundry, routing mode, not allowlisted, channelsEnabled off)
        └─ silently use the monitor (§4); if monitors off too → poll `status` (§4.2 caveat)
```

The fallback is **silent**: the user is never shown a channel error. Same verbs,
same completion rule, lower-latency delivery when the channel happens to be live.

---

## 6. `wait` → the background-task idiom

`wait` is the **single-completion, no-live-render** verb: resolve exactly once when
the terminal record appears, **exit 0 iff `status == "success"`** (spec 00 §6).
Like `watch`, it cannot be an MCP tool (§0). It is realized as a background task:

```jsonc
// The session runs this as a background Bash task (run_in_background: true),
// then is notified on exit — one completion event, no polling loop in-context.
{ "command": "${CLAUDE_PLUGIN_ROOT}/bin/yonder wait <job_id>" }
```

```go
// yonder wait <job_id> — blocks until the terminal record, then maps status to exit code.
func wait(job string) int {
    rec := blockUntilTerminalRecord(job)   // resolves ONLY on the terminal record (spec 00 §6)
    if rec == nil { return 2 }             // explicit client deadline / drop — reported as such, NOT success
    if rec.Status == "success" { return 0 }
    return 1                               // failure | crashed | timeout | rejected
}
```

`wait` must **not** resolve on stream silence, pipe close, or a timeout of its own;
an explicit client-side deadline returns a distinct non-zero code reported *as a
deadline*, never as success (spec 00 §6). Where channels are available, the same
single-completion semantics are delivered by the terminal channel event (§5.2);
where they aren't, this background task is the universal form.

---

## 7. Legacy compatibility

The existing `claude-dispatch` winbox jobs must keep working through migration. The
client adapter accepts the legacy names as **aliases** (spec 00 §1):

| Yonder v1 | Legacy alias accepted |
|-----------|-----------------------|
| `events.jsonl` | `job.jsonl` |
| `terminal` record `type` | `dispatch-terminal` |
| sentinel `YONDER-DONE ` | `DONE ` |

```go
// Reader-side aliasing — accept legacy, normalize to v1 internally.
func eventsPath(job string) string {
    if p := remoteFile(job, "events.jsonl"); exists(p) { return p }
    return remoteFile(job, "job.jsonl")                       // legacy
}
func isTerminal(rec Record) bool {
    return rec.Type == "terminal" || rec.Type == "dispatch-terminal"  // legacy
}
// monitors/monitors.json stopPattern matches BOTH sentinels:
//   "stopPattern": "^(YONDER-DONE|DONE) "
```

`yonder watch`, `status`, `result`, and `wait` all run through these aliases, so a
session can monitor a live legacy job and a v1 job identically. The aliasing is
read-side only: Yonder **writes** v1 names exclusively.

---

## 8. Why this shape (design rationale)

**Why plugin-native is the wedge.** A single plugin install drops the skill, the
MCP tools, and the monitor into the session at once — the most native shape Claude
Code offers, and the viral distribution path: `/plugin install yonder@yonder` and
the verbs are *there*, in the model's context, with the completion rule taught
in-skill. No competitor ships as a CC plugin; they ship CLIs you context-switch to.
By living inside the session, Yonder turns "dispatch a job to a remote" into a
first-class verb the orchestrating agent already knows how to drive and monitor
correctly. The plugin is the thinnest possible client over the frozen spine (spec
00): it adds delivery, not protocol.

**Why monitors primary, channels optional — the risk posture.** Channels are the
flashier primitive (real push, phone relay), but they are a research preview
behind Anthropic auth, an allowlist, an admin flag, and a dev-flag, and they
vanish on Bedrock/Vertex/Foundry and under model routing. If any required flow
leaned on a channel, Yonder would be dead on arrival for the majority of users who
cannot load one. So the **universal** transport is the SSH-tail monitor: zero
infra, no auth, works on every provider, and it carries the exact same spec-00
records. Channels are pure upside layered on top, feature-detected, with a silent
fallback to the monitor. The product is **fully functional with zero channel
access**; channels only upgrade poll → push. This mirrors spec 00's central
demand: completion is anchored to one positive artifact — the terminal record —
and every transport here (MCP `status`/`result`, the monitor sentinel, the channel
event) reads that same artifact and nothing else. Silence, across all three, is
never success.

---

## Cross-spec dependencies

- **Spec 00** (frozen): the `terminal` record (§4.3), the `YONDER-DONE ` sentinel
  (§4.4), `wait`/`watch` semantics (§6), legacy aliases (§1). This doc only
  *delivers* those records; it must not redefine them.
- **Spec 01** (remotes): `list_remotes`, the registry behind `submit.remote` and
  `yonder watch`'s SSH resolution.
- **Spec 02** (harnesses): `submit.harness`, and the guarantee that every harness
  emits exactly one terminal record the monitor/channel can detect.
- **Spec 03** (sync): `submit.sync` and `pull`'s `dispatch/<id>` ref.
