# 01 — Landing Page (DRAFT)

> Polished marketing copy for the Yonder landing page / GitHub README hero.
> This is the one file that's *meant* to read as marketing, not internal prose.
> Render targets: `yonder.dev` (or GH Pages) + the repo README. Voice: confident,
> concrete, developer-to-developer. It is 2026.

---

<!-- ===================== HERO ===================== -->

# Yonder

### Work runs over yonder, on machines you own.

Your laptop is the control plane. The work runs on **N machines you own** — an SSH
box, a container, an ephemeral cloud VM — driving **any agent** you want: Claude
Code, `cursor-agent`, `codex`, `gemini`. All from inside Claude Code.

Open source. No hosted backend. No lock-in.

<p>
  <a href="#install"><b>⌘ Install the plugin →</b></a> &nbsp;·&nbsp;
  <a href="https://github.com/hypothetical-money-machine/yonder">★ Star on GitHub</a> &nbsp;·&nbsp;
  <a href="#demo">Watch the 60-second demo</a>
</p>

```
/plugin marketplace add hypothetical-money-machine/yonder
/plugin install yonder
```

> A job is done only when there's a finish record on disk. **Silence is never success.**

---

<!-- ===================== 60-SECOND DEMO ===================== -->

## See it in 60 seconds <a id="demo"></a>

You're on a Mac. The build only runs on Windows. Watch:

```
> /dispatch build to winbox: "npm ci && npm run build:win && npm test"

  ⟳ submitted   job a3f1   →  remote: winbox (ssh)   harness: claude
  ⟳ syncing     branch yonder/a3f1 pushed
  ⟳ running     detached on winbox · tail: ~/.yonder/a3f1/run.jsonl

  … close your laptop. go get coffee. the runner doesn't care. …

  ✓ terminal record written   job a3f1   subtype: success   17m04s
    3 files changed · tests 142 passed · branch yonder/a3f1 ready to pull
```

```
> /dispatch pull a3f1
  ✓ merged yonder/a3f1 → feature/win-build
```

No GUI to alt-tab to. No connection to babysit. No guessing whether it finished —
the finish record either exists or it doesn't.

> **Prefer a second opinion over a remote build?** Swap the demo:
> `/dispatch fan-out "fix the flaky test" → claude, cursor-agent (composer-2.5), codex`
> and diff three finish records side by side.

---

<!-- ===================== HOW IT WORKS ===================== -->

## How it works

**Three moving parts. One invariant.**

### 1. Submit from where you already are
Type `/dispatch` in Claude Code. Yonder pushes your work as a git branch and starts
a **detached** runner on the remote you pick. Control returns to you immediately.

### 2. The runner runs headless, on a machine you own
The agent loop executes on the remote — SSH host, container, or cloud VM. It writes
a normalized, tailable JSONL stream as it goes. Disconnect freely; the runner is
detached and doesn't need you.

### 3. The finish record is the source of truth
The job ends by writing **exactly one terminal record** to the JSONL. Yonder's MCP
server surfaces it back in your session, unprompted. `/dispatch pull` merges the
branch. Done means *done* — provably.

> **The invariant:** a job is complete **iff** a terminal record exists. No record,
> not finished. A dropped pipe can't fake success, because success has a positive,
> on-disk signature you (or a script, or another agent) can check.

---

<!-- ===================== FEATURE GRID ===================== -->

## What you get

| | |
|---|---|
| 🖥️ **Any machine you own** | One adapter over SSH hosts, local subprocess, containers/devcontainers/WSL, and ephemeral cloud VMs. Your infra, not ours. |
| 🤖 **Any agent** | Claude Code, `cursor-agent` (reaches **composer-2.5**, Opus, GPT-5.5, Gemini 3.1, Grok), `codex`, `gemini`, Amp, opencode, Cline, Goose, aider — normalized to one finish record. |
| 🔌 **Native to Claude Code** | Ships as a Claude Code plugin: a `/dispatch` skill + an MCP server. `/plugin install` and you're done. No separate app. |
| 📜 **Durable finish record** | The terminal-record protocol: silence is never success. Detach, close the lid, come back tomorrow — the answer is in a file. |
| 🌿 **Git-branch sync** | Every job gets its own branch. Checkpointed, reviewable, mergeable with `/dispatch pull`. Local jobs use a worktree fast path. |
| 🚫 **No hosted backend** | Nothing runs on our servers — we don't have any. No vendor VMs, no closed protocol, no per-minute compute bill. |
| 👀 **Push, not poll** | The MCP server pushes live progress and completion into your open session. `watch` rides a monitor; `wait` rides background Bash. |
| 🆓 **Open source, forever** | The protocol, adapters, CLI, and plugin are OSS and always will be. Single Go binary, zero runtime deps on the remote. |

---

<!-- ===================== WORKS WITH MATRIX ===================== -->

## Works with

**Harnesses** — install the CLI, Yonder normalizes the rest:

| Harness | Reaches | Status |
|---|---|---|
| **Claude Code** (`claude -p`) | Claude (Opus / Sonnet / Haiku) | ✅ baseline |
| **Cursor** (`cursor-agent`) | **composer-2.5**, Opus, GPT-5.5, Gemini 3.1, Grok 4.3 | ✅ near-identity adapter |
| **Codex** (`codex exec`) | GPT-5.x / codex-* | ✅ |
| **Gemini CLI** (`gemini -p`) | Gemini 2.x / 3.x (covers Qwen Code) | ✅ |
| **Amp** (`amp -x`) | managed (GPT-5.5 / Opus) | ✅ |
| **opencode** | any provider (models.dev) | ✅ |
| **Cline / Goose** | various (incl. free Kimi K2.5) | ✅ synthesized terminal |
| **aider** | various | ✅ full wrapper |

**Remotes** — one normalized adapter:

| Remote | Mechanism | Availability |
|---|---|---|
| **SSH host** | direct, detached runner | ✅ v1 |
| **Local subprocess** | a harness on this Mac, no SSH | ✅ v1 |
| **Container / devcontainer / WSL** | `docker exec` / `wsl` exec env | 🔜 Phase 2 |
| **Ephemeral cloud VM** | provision-on-submit, tear down after | 🔜 Phase 3 |

> *Model routing (point Claude Code at a proxy to reach other inference APIs) is a
> documented optional mode — see the guide. It can't reach composer and has real
> tool-use/caching caveats, so it's a footnote, not a feature.*

---

<!-- ===================== OSS / SOCIAL PROOF ===================== -->

## Built in the open

Yonder is **Apache-2.0-licensed** and community-built. No "open core, real features
behind a login." The protocol, every adapter, the CLI, and the plugin are open and
will stay that way.

- ⭐ **Star the repo** — it's how this kind of tool finds its people.
- 🛠️ **Write an adapter** — a new remote or harness is a small, well-shaped PR.
- 💬 **Bring your setup** — weird OS combo? six agents? a fleet of dev boxes? That's
  exactly who this is for.
- ❤️ **[Sponsor on GitHub](https://github.com/sponsors/hypothetical-money-machine)** if Yonder saves you
  the tmux+SSH dance you used to hand-roll.

> *"People already hand-roll exactly this over SSH. Yonder productizes it — with a
> protocol guarantee the DIY versions lack, packaged where the Claude Code audience
> already lives."*

---

<!-- ===================== FAQ ===================== -->

## FAQ

**Is this affiliated with Anthropic?**
No. Yonder is an independent, community open-source project. It is *built for* and
*compatible with* Claude Code, but it is not official, not endorsed by, and not
affiliated with Anthropic. "Claude Code" is a trademark of Anthropic; we use it only
to describe compatibility.

**Do I need a hosted account or cloud subscription?**
No. There's no Yonder backend. You bring your own machines and your own agent CLIs.
Yonder is the control plane that lives on your laptop.

**How is this different from Emdash?**
Emdash is a great provider-agnostic desktop app for running agents over SSH. Yonder
is a different shape: it installs *inside* Claude Code as a plugin (not a separate
app), it guarantees a durable finish record (not just a live stream), and it targets
ephemeral cloud VMs and containers in addition to SSH hosts.

**How is this different from Devin / Jules / Codex Cloud / Claude Code on the web?**
Those run your agent on *their* VMs, with *their* protocol, locked to *their* model.
Yonder runs *your* agent on *your* machine. No managed compute, no lock-in, nothing
on someone else's backend.

**What does "silence is never success" mean?**
A Yonder job is finished only when a terminal record has been written to disk. A
dropped connection, a killed process, or a hung agent can't pretend to have
succeeded — success has a positive, machine-checkable signature.

**Can I run more than one agent on the same task?**
Yes — that's a favorite use. Fan one prompt out to Claude, `cursor-agent`
(composer-2.5), and `codex`, then compare the three finish records.

**Is it really all open source?**
Yes. Apache-2.0. Protocol, adapters, CLI, plugin. A hosted control plane for teams
*may* exist someday as an option — but the spine is free forever and the OSS won't
be hollowed out to push it.

**What language is it written in?**
A single Go binary for the control-plane CLI and a thin MCP server — zero runtime
dependencies on the remote. Runners are portable shell / PowerShell.

---

<!-- ===================== INSTALL CTA ===================== -->

## Install <a id="install"></a>

Inside Claude Code:

```
/plugin marketplace add hypothetical-money-machine/yonder
/plugin install yonder
```

Then dispatch your first job:

```
/dispatch to <your-remote>: "run the build"
```

That's it. Your laptop steers; the work runs over yonder.

<p align="center">
  <a href="https://github.com/hypothetical-money-machine/yonder"><b>★ Star on GitHub</b></a> ·
  <a href="https://github.com/sponsors/hypothetical-money-machine">❤️ Sponsor</a> ·
  <a href="#demo">▶ 60-second demo</a>
</p>

<sub>Yonder is an independent open-source project, not affiliated with or endorsed
by Anthropic. `ccdispatch` is a legacy alias for `yonder`.</sub>
