# 06 — Security Model: secrets, injection, isolation, supply chain

> The consumer spec. Specs 00–05 froze a spine and four adapters and then handed
> *this* document every security-sensitive mechanic they declined to own: spec 02
> §5 ("how secrets reach the remote is spec 06's job"), spec 03 §2 ("the
> credential mechanics are deferred to spec 06"), spec 01 §8 ("spec 06 must extend
> `ref`-pinning and id/repo-name validation to every new transport string-splice"),
> and the cloud-teardown / Mode-2 supply-chain concerns. Yonder runs **your**
> agents on **your** machines — the threat model is small by construction — but
> ephemeral, cloud, and shared remotes move the trust boundary, and that is what
> this spec is for.
>
> **Status:** normative for v1. Nothing here invents protocol fields; it specifies
> the behavior behind credentials, command construction, and isolation.

---

## 0. The one security invariant

> **A credential exists only in the process tree that needs it, for as long as the
> job runs, and never in a file the spine persists or a human diffs.**

`spec.json` and `events.jsonl` are written to disk, fetched back, pushed to git
refs, and reviewed as PR diffs (spec 03 §0). They are the audit trail — and an
audit trail is the *worst* place for a secret. Every rule below is a corollary of
this one: secrets travel by `fromSecret` reference in the spec (§2), resolve to
real values only on the orchestrator at submit time, reach the remote through an
out-of-band channel (env / mounted file / vault fetch) that is injected into the
detached runner's process tree (§2, §3), and are never echoed into the event log
or `runner.log`. Like spec 00 §0, this is the part that must never regress.

---

## 1. Threat model

Yonder is a tool you point at machines you control to run agents you launched. It
is **not** a multi-tenant service, not an internet-facing daemon, and not a
sandbox for untrusted code. Being honest about that scope is what keeps the
security surface small.

**What Yonder defends against:**

| Threat | Defense | Where |
|--------|---------|-------|
| Secrets leaking into persisted/reviewed artifacts | `fromSecret` indirection; never inline in `spec.json`/`events.jsonl` | §2 |
| A malformed/hostile spec checking out or pushing `main` | `ref` pinned to exactly `dispatch/<job-id>`; re-validated runner-side | §4 |
| Command injection through spliced job id / repo / counts | Strict regex validation **before** every splice, on every transport | §4 |
| A failed clone/push masquerading as `success` | Exit-code integrity; `success` requires harness-0 **and** push-OK | §6 |
| An auth prompt hanging a fire-and-forget job forever | `BatchMode=yes` everywhere; non-interactive auth; `rejected` on missing cred | §3, §4 |
| `bypassPermissions` damaging a non-disposable host | Permission-mode scoping by remote kind | §5 |
| A leaked cloud VM (cost + standing credential) | Teardown bound to the terminal record, never a timer | §7 |
| A trojaned dependency (the LiteLLM lesson) | Minimal-dep single binary; no bundled unpinned proxy | §8 |

**What Yonder explicitly does NOT defend against (out of scope for v1):**

- **A malicious harness or prompt.** Dispatch `bypassPermissions` and the agent can
  do anything that box's user can. Yonder controls *where* that is safe (§5), not
  *what* the agent decides to do. The prompt is your code.
- **A compromised orchestrator.** Your laptop is the control plane (spec 00 §1); it
  holds the real secrets and resolves every `fromSecret`. If it is owned, the game
  is over — Yonder adds no laptop-side sandbox.
- **A hostile remote operator.** A remote you don't control can read any secret you
  inject and any source you push. Mitigation: *don't dispatch to remotes you don't
  trust*, plus credential scoping (§2) so a compromised remote leaks one narrow,
  revocable token, not your account.
- **Network-level confidentiality beyond SSH/TLS.** Yonder rides SSH, git-over-TLS,
  and provider HTTPS, adds no transport crypto of its own, and assumes those are
  configured correctly (host-key verification on).
- **Side-channels in the agent's output.** `events.jsonl` is whatever the harness
  printed; a secret the agent echoes lands in the log. Yonder scrubs the credentials
  *it* injects (§3), not arbitrary content the model emits.

The boundary that matters: **a persistent SSH host you own ≈ your laptop** (trusted,
long-lived, holds standing state); **a container or ephemeral cloud VM is
disposable and lower-trust** (it gets a scoped, short-lived credential and is
destroyed after one job). The whole of §5 and §7 follows from that split.

---

## 2. Secret management & the `fromSecret` indirection

Three credential families exist in v1, each with a different lifetime and blast
radius:

| Credential | Used by | Lives (canonically) on | Reaches remote as |
|------------|---------|------------------------|-------------------|
| **git push PAT** | sync `Prepare`/`PushResults` (spec 03) | orchestrator: OS keychain / env / vault | token-echo credential.helper in the runner's env (§3) |
| **per-harness API key** | harness `env`/`stdin` auth (spec 02 §5) | orchestrator: keychain / vault / provider env | injected env var (`env-key`) or stdin to a one-shot login (`stdin-key`) |
| **cloud provisioning creds** | the `cloud` `Provisioner` (spec 01 §3.4) | orchestrator only | **never** — used client-side to provision/teardown; not handed to the runner |

**The `fromSecret` rule (frozen).** A spec references a secret by name; it never
contains one:

```jsonc
// spec.json fragment — a REFERENCE, resolved on the orchestrator at submit time.
{ "env": [ { "name": "CURSOR_API_KEY", "fromSecret": "cursor/composer" } ] }
```

- `fromSecret` is an opaque key into the orchestrator's **secret source**, resolved
  client-side immediately before dispatch. The resolved value is **never** written
  back into `spec.json`, never logged, and never appears in any artifact the spine
  persists or fetches.
- The secret source is pluggable, in precedence order: an OS keychain entry, an
  `env:VARNAME` passthrough, a `file:` mount path, or an external vault
  (`vault:`, `op://`, AWS/GCP secret manager) — all orchestrator-side. v1 ships the
  keychain + env + file backends; vault backends are an additive interface.
- A `fromSecret` that does not resolve is a **`rejected`** terminal (spec 00 §4.3),
  authored client-side before the runner ever starts — never a hang, never a
  best-effort run with a missing key. This is the spec-02 §5 contract ("runner
  rejects on missing credential, never hangs") made concrete on the delivery side.
- **Inline secrets are a validation error.** The submit path refuses a spec whose
  `env[].value` is set to a literal (only `fromSecret` is allowed for credential
  vars), because a literal would be persisted into the diff-reviewed `spec.json`.

**Three delivery channels to the remote**, chosen by remote kind:

| Channel | Used for | Remote kinds |
|---------|----------|--------------|
| **injected-env** | resolved value set in the detached runner's environment before `exec` | `ssh`, `local`, `cloud` |
| **mounted-file** | value written to a tmpfs/`0600` file the runner reads then unlinks | `container` (Docker secrets / `--mount=type=secret`), `cloud` |
| **vault-fetch** | runner fetches from a vault using a short-lived bootstrap token injected client-side | long-lived remotes that already trust a vault |

Whichever channel, the value lands **in the runner's process tree only** and is
unset/unlinked before the harness's result sync, so it cannot leak through a
checked-in `.env`, a shell history, or `git status`.

**Scope every credential to its blast radius.** The git PAT should be a
fine-grained, single-repo, contents-read/write token — *not* an account PAT.
Per-harness keys should be project- or virtual-key-scoped where the provider
supports it (e.g. LiteLLM virtual keys, research/02 §3). Cloud provisioning creds
should be scoped to the provisioner's own project/region. The disposable-remote
posture (§1) assumes exactly this: a compromised ephemeral box yields one narrow,
revocable token, not your kingdom.

---

## 3. The profile-less git-auth recipe (generalized from winbox)

The single hardest-won detail in the existing system (research/00 §"Git auth in a
profile-less session"): the **first dispatched job crashed** because the detached
runner had no loaded user profile, so DPAPI / Credential Manager / Git Credential
Manager were all dead, and git blocked on an interactive prompt that nobody could
answer. The fix generalizes to every profile-less or ephemeral remote.

**The recipe (normative).** When a git kind (spec 03) runs on a remote whose
registry entry names a `git_pat_env` (or the value is delivered via §2), the runner
constructs an **ephemeral token-echo credential helper** entirely in environment
variables, injected into its own process tree and nowhere else:

```
# Conceptual — the runner wires these env vars before any git invocation.
# git assembles config from GIT_CONFIG_COUNT numbered KEY/VALUE pairs:
GIT_CONFIG_COUNT=2
GIT_CONFIG_KEY_0=credential.helper
GIT_CONFIG_VALUE_0=!f() { echo "username=x-access-token"; echo "password=$DISPATCH_GIT_PAT"; }; f
GIT_CONFIG_KEY_1=credential.useHttpPath
GIT_CONFIG_VALUE_1=true
# plus a PINNED home so git can't read a stale on-disk credential store:
HOME=<job-scoped or runner-owned dir>      # posix
USERPROFILE=<runner-owned dir>             # windows
GIT_TERMINAL_PROMPT=0                       # never prompt; fail fast instead
```

Rules that make it safe:

- **In the process tree only, never on disk.** The helper is an env-resident shell
  fragment, not a `git config --global` write. Nothing touches
  `~/.gitconfig`/`~/.git-credentials`. When the runner exits, the credential is
  gone with the process.
- **Never logged.** The runner writes git output to `runner.log` with the PAT-value
  redacted; the helper fragment itself is never echoed. `events.jsonl` carries only
  the `terminal.sync` SHA/booleans (spec 03 §7), never a credential.
- **Pinned `HOME`/`USERPROFILE`.** A WMI-spawned (or `setsid`/container) process may
  inherit an unexpected or empty home; pinning it stops git from picking up a stale
  or attacker-planted credential store, and stops a credential the runner *did* set
  from leaking into a shared profile.
- **Registry-read, not inherited.** On Windows the existing system reads the PAT
  from the registry because machine env does not reliably propagate into
  WMI-spawned trees (research/00). Generalized: the runner obtains the PAT from the
  §2 delivery channel and sets it explicitly in the child env — it never relies on
  ambient inheritance.
- **`x-access-token` username** is the GitHub fine-grained/installation convention;
  other forges use their own (`oauth2` for GitLab). The forge token-username is a
  registry property, defaulting to `x-access-token`.

**Auth failures fail fast, never hang (spec 03 §2 contract).** `GIT_TERMINAL_PROMPT=0`
and `BatchMode=yes` (§4) guarantee that a missing or wrong credential produces an
*immediate* non-zero git exit, which the runner maps to a **`failure`** terminal
with `detail` naming the failed step (clone/fetch/push) — never an invisible prompt
that the watchdog only catches 600s later (spec 02 §4.3). Non-interactive auth is a
hard requirement of the spine, not a nicety.

---

## 4. Injection hardening: validate before you splice

Every Remote launches the runner by constructing a command string or argv on a
foreign shell (spec 01 §3): a WMI `Win32_Process.Create` command line, a
`docker exec` argv, a `setsid` posix command, or cloud `user-data`. Job ids, repo
names, refs, and counts flow from `spec.json` into those strings. **Untrusted-shaped
values spliced into a remote command are the classic injection vector**, and the
existing system hardened the single pwsh splice it had; Yonder extends that to every
transport.

**The rule:** validate every value against a strict regex **before** splicing, on
the orchestrator side; then **re-validate on the runner side** before it touches the
filesystem or git. Validation is defense-in-depth, applied at both ends.

| Value | Regex (must fully match) | Spliced into |
|-------|--------------------------|--------------|
| `job_id` | `^\d{4}-\d{2}-\d{2}-\d{6}-[a-z0-9][a-z0-9-]*$` | every transport command; job-dir path; branch name |
| slug | `^[a-z0-9][a-z0-9-]*$` | job id construction (spec 00 §1) |
| `repo_name` | `^[A-Za-z0-9][\w.-]*$` (single path segment) | `workspace/<repo_name>` path (spec 03 §8) |
| `ref` | `^dispatch/<job-id>$` (exact, job-scoped) | `git fetch`/`reset`/`push` (spec 03 §2) |
| counts (`-n`, idle bounds) | `^\d+$` | command flags |
| `remote` key | registry-membership (closed set) | resolution only — never spliced into a remote command |

**`ref`-pinning is the single most important splice rule (frozen).** `spec.sync.ref`
MUST be exactly `dispatch/<job-id>` and fully-qualified on push
(`refs/heads/dispatch/<id>`). `Prepare` re-validates it before any
`reset --hard`/`clean -fd`. **A malformed spec must never be able to check out or
push `main`/`master`.** A `ref` that does not match `^dispatch/<job-id>$` is a
`rejected` terminal, full stop (spec 00 §3 rule 3, spec 03 §2). This is what makes
the job-scoped ref safe to use simultaneously as a branch name, a workspace key, and
a monitor key.

**`BatchMode=yes` everywhere (frozen).** Every SSH invocation sets
`BatchMode=yes` and a connect timeout; combined with `GIT_TERMINAL_PROMPT=0` (§3)
and the harness's non-interactive auth (spec 02 §5), the rule is uniform: **any
credential or host-key prompt fails fast** rather than hanging a detached,
unattended pipeline into a watchdog timeout. Host-key checking stays on (no
`StrictHostKeyChecking=no` as a blanket default); a new host's key is added to
`known_hosts` deliberately, not auto-accepted into a TOFU hole.

**Per new transport (the spec 01 §8 hand-off):**

| Transport | Splice surface | Hardening |
|-----------|----------------|-----------|
| `ssh` / pwsh | WMI `Win32_Process.Create` command line | validate id/repo/counts before building the command; prefer passing values as runner argv (`yonder run --job <dir>`) over interpolating into a script body, so the shell never re-parses them |
| `ssh` / posix | `setsid yonder run …` | same — values reach the runner as discrete argv elements, not concatenated into a `sh -c` string |
| `container` | `docker exec -d <ctr> yonder run --job /work/jobs/<id>` | validate `<id>`; pass as a single argv element; never `docker exec sh -c "<interpolated>"` |
| `cloud` | VM `user-data` / boot script | validate before templating into user-data; the runner re-validates from the landed `spec.json` on boot — user-data is attacker-relevant because it is logged by the provider |

The defense-in-depth claim: even if a malformed value slips past the orchestrator,
the runner re-validates `job_id`, `repo_name`, and `ref` from the landed
`spec.json` before it touches git or the filesystem — so a single missed check at
either end does not become an escape.

---

## 5. Permission-mode scoping by remote kind

Headless builds need `bypassPermissions`: there is nobody at the remote to approve a
prompt, and `acceptEdits` blocks executing toolchain binaries outside the workspace
(research/00 — the exact reason the existing build jobs run wide open). But
`bypassPermissions` on a **non-disposable** host means the agent can do anything that
host's user can, with no review gate. The resolution is not to forbid it but to scope
it: **`bypassPermissions` is safe on disposable remotes and a deliberate opt-in risk
on persistent ones.**

| Remote kind | Disposable? | Default permission posture | `bypassPermissions` |
|-------------|-------------|----------------------------|---------------------|
| `container` | yes (throwaway namespace) | `bypassPermissions` (advisory default, spec 01 §5) | **safe — recommended.** The container boundary *is* the blast wall. |
| `cloud` (ephemeral) | yes (destroyed after one job, §7) | `bypassPermissions` | **safe.** The VM is reaped; damage dies with it. |
| `local` | **no** (your laptop) | harness default; require explicit opt-in for bypass | **deliberate-opt-in risk.** It is your control plane (§1). |
| `ssh` (persistent host) | **no** (long-lived, standing state) | harness default; require explicit opt-in for bypass | **deliberate-opt-in risk.** Treat like your laptop. |

**The rule (normative):** for a non-disposable remote (`local`, persistent `ssh`),
`permission_mode: "bypassPermissions"` is honored only when the spec sets it
*explicitly* and the operator has accepted the risk for that remote; the submit path
surfaces a one-line warning naming the host. For disposable remotes the registry's
advisory default may supply it without ceremony, because there is no persistent thing
to harm. `spec.json` always wins over the registry advisory (spec 01 §5) — the policy
governs *defaults and warnings*, not a hard veto, because the operator owns the host
either way. What the policy buys is that nobody *accidentally* runs an unattended
wide-open agent on the machine that holds their secrets.

The honest framing: the container/cloud kinds exist partly **so that
`bypassPermissions` has a safe home** (spec 01 §3.3). Disposability is the isolation
mechanism; the permission mode is just the autonomy knob that disposability makes
safe to turn all the way up.

---

## 6. Exit-code integrity

The spine's success criterion is exact (spec 00 §4.3): `status:"success"` requires
the harness to exit `0` **and** the result push to succeed. A failed
clone/fetch/checkout/push must never masquerade as success — the existing system's
exit-code discipline (research/00 §"Exit-code integrity") is preserved and made a
runner property:

- **Each git step's exit code is read unambiguously.** The runner captures
  `clone`/`fetch`/`reset`/`clean`/`push` exit codes directly (the Go binary inspects
  `cmd.ProcessState`); there is no `2>&1 | tee` pipeline that could let a pipe's exit
  status mask a git failure (the existing pwsh trap was `*>> $runLog`, not
  `2>&1 | Add-Content`, for exactly this reason).
- **A failed required step is a `failure` terminal**, with `exit_code` and `detail`
  naming the step — never a downgrade-to-quiet, never a silent retry that reports
  success.
- **The sync-push downgrade is mandatory (spec 02 §4.1).** A harness that exits 0
  with a native success record but whose `PushResults` failed is **`failure`**, not
  `success`. `success` requires *both* halves; the runner downgrades after the sync
  step. This is what stops "the agent finished but the result never left the box"
  from looking like a win.
- **Empty/null is never success.** A missing or empty git output is treated as
  failure, not as an absent-therefore-fine result (the existing system's explicit
  `-ErrorAction Stop` / throw-on-empty rule). Absence of a positive signal is
  failure, mirroring spec 00 §0.

Exit-code integrity is the §0 invariant applied to the *mechanical* steps the spine
depends on: the terminal record tells the truth about whether the source landed and
the results left, independent of what the agent thinks it accomplished.

---

## 7. Cloud teardown is a security concern

A leaked cloud VM is not just a bill — it is a **standing credential and an
unaudited machine** left running with your scoped tokens on it. Cost-leak is an
abuse/security concern, so teardown gets the same discipline as completion:

- **Teardown is bound to the terminal record, never to a timer.** The `Provisioner`
  (spec 01 §3.4) registers a `Teardown` at provision time that MUST run on **every**
  exit path — `success`, `failure`, `crashed`, `timeout`, `rejected`. Leaking a VM
  is the cloud analogue of a false success (spec 01 §3.4) and is forbidden by the
  same logic that forbids silence-equals-done.
- **Destroy after `Fetch`, not before.** The orchestrator pulls outputs
  (`events.jsonl`, results) and *then* destroys the VM, so teardown never races the
  evidence. A provision/boot failure is a client-side `rejected` (the runner never
  ran); a mid-run VM death is `crashed`/`timeout` via the watchdog (spec 02 §4).
- **A watchdog idle-kill backs the bound teardown.** `idle_kill` (spec 01 §5) is a
  belt-and-suspenders cost cap on the box itself, independent of whether the
  orchestrator is still alive to reap it — it is a *floor* on safety, not the primary
  mechanism. The terminal-bound teardown is primary; the idle-kill catches the case
  where the control plane itself died.
- **Provisioning credentials never reach the runner (§2).** They stay on the
  orchestrator; the VM gets only the scoped, short-lived job credentials it needs, so
  a compromised VM cannot provision *more* infrastructure.

---

## 8. Supply chain

Yonder ships as a **single static Go binary** (the locked decision) — that is itself
a supply-chain commitment, and the LiteLLM incident is the cautionary tale that
shapes it.

**The binary's own provenance (normative for releases):**

- **Pinned, minimal dependencies.** Vendored and pinned by checksum (`go.sum`); a
  tiny dependency tree by policy, because every transitive dep is attack surface.
  The runner needs no external sync/auth dependency at runtime — it shells out to the
  ambient `git`/`ssh`/`docker` rather than embedding a stack (this is also why the
  `rsync` kind, which breaks the no-external-dependency property, is opt-in and
  Phase 2+, spec 03 §4).
- **Reproducible builds.** Released with `-trimpath`, pinned toolchain version, and
  `CGO_ENABLED=0`, so a third party can rebuild the published artifact bit-for-bit
  and confirm it matches.
- **Checksummed + signed releases.** Every release ships a `SHA256SUMS` manifest and
  a signature (Sigstore/cosign or minisign); the install path verifies signature and
  checksum before trusting a binary. A version stamp drives the re-`scp`-on-mismatch
  delivery (spec 01 §3.1) — the same stamp is the integrity anchor.
- **Verified binary delivery.** When a Remote ships the binary to a target (`scp`,
  bind-mount, bake-into-image), it verifies the checksum on the far side before
  running it, so a tampered cache cannot silently replace the runner.

**The LiteLLM lesson (explicit).** LiteLLM PyPI **1.82.7 / 1.82.8** were reported
compromised, shipping credential-stealing malware (research/02 §3, research/06). Two
rules fall out:

1. **Never bundle an unpinned proxy.** Mode 2 (model routing via
   `ANTHROPIC_BASE_URL` → LiteLLM / claude-code-router) is **documented-only** in v1
   — partly for tool-use fragility (research/02 §4), and partly *for this exact
   supply-chain reason*. Yonder ships the **contract** ("a base URL that speaks
   Anthropic Messages"), not a vendored proxy; the user brings, pins, and verifies
   their own. If the docs recommend LiteLLM, they pin a known-good version and call
   out the bad ones by number.
2. **A recommended dependency is still a dependency.** Any external proxy a user runs
   alongside the runner is in the runner's trust domain — it sees the agent's
   inference and can see injected provider keys. The docs treat it as such: pin,
   verify, scope its keys (virtual keys, research/02 §3), and prefer running it as a
   loopback sidecar, not an exposed port.

**Plugin marketplace trust.** Yonder ships as a Claude Code plugin (spec 04). The
plugin manifest and the binary it fetches are themselves a supply-chain link: the
plugin pins the binary by version + checksum + signature (above), so installing the
plugin from the marketplace cannot be turned into a binary-swap. The marketplace
entry is a pointer to *signed* artifacts, never an opaque "download and run."

---

## 9. Channels & data egress

The SSH-tail monitor is the primary, local-only observation path (the locked
decision): bytes flow from the remote to your laptop over the SSH channel you already
trust, and nothing leaves that loop. **Channels** (spec 04 §4) are the *optional*
feature that pushes the same records to a phone or chat — and pushing data off the
machine is a data-egress decision, so it is opt-in and user-consented:

- **Channels are off by default.** No record leaves the local SSH/tail loop unless
  the user configures a channel.
- **What leaves, and to where.** A channel forwards the same normalized records
  (`meta`, passthrough, `terminal`) — which means whatever the agent printed,
  including any secret it happened to echo (the out-of-scope side-channel, §1), can
  leave the machine. The user consents to that egress per channel and chooses the
  destination (their own ntfy/Pushover/Slack), so the data path is theirs.
- **Minimize by default.** A channel may be configured to forward only the
  `terminal` sentinel + status (the "done, success/failure" notification) rather than
  the full stream — the minimal-egress posture for a phone notification. Full-stream
  forwarding is the deliberate, heavier opt-in.
- **Channel credentials are `fromSecret` like any other (§2).** A push token for
  ntfy/Pushover/Slack is a secret; it lives by reference, resolves on the
  orchestrator, and is never inlined into a spec or log.

Channels are a *delivery* mechanism for records the spine already owns (spec 00 §7),
not a new data path with new authority — the security posture is simply "the user
decides what leaves their machine, and the default is nothing."

---

## 10. Why this shape (design rationale)

**Why `fromSecret` indirection instead of inline-and-scrub.** The spine's greatest
strength — `spec.json` and `events.jsonl` are plain files you `cat`, fetch, push to a
ref, and review as a diff (spec 00 §8, spec 03 §0) — is exactly what makes inlining a
secret catastrophic: it would be committed, pushed, and PR-reviewed. Rather than
inline-then-scrub (which fails open the moment a scrubber misses a field), Yonder
makes the secret *never present* in the persisted artifact: the spec carries a
reference, the value resolves on the trusted orchestrator, and it reaches the remote
through a channel the spine never reads. The audit trail stays complete and the
secret stays out of it.

**Why credentials live in the process tree and nowhere else.** The single most
expensive bug in the existing system was a profile-less git crash (research/00); the
fix — a token-echo credential helper assembled in env vars, pinned home, never
written to disk — is also the most *secure* shape available, because a credential
that only ever exists in one process tree cannot leak through a config file, a shell
history, a planted credential store, or a fetched-back job directory. The reliability
fix and the security property are the same mechanism, which is why §3 is short and
load-bearing.

**Why disposability is the isolation story, not a sandbox.** Yonder runs your agents
on your machines, so building a sandbox to contain *your own* agent would be
security theater. The honest mechanism is the trust boundary itself: a container or
ephemeral VM is cheap (spec 01 §7 — one binary, no service), so the answer to
"`bypassPermissions` is dangerous on a persistent host" is not a finer permission
model but *run it somewhere disposable*. The permission-mode policy (§5) and the
cloud-teardown discipline (§7) are two halves of one idea: make the blast radius
small and short-lived, then let the agent run wide open inside it.

**Why the supply-chain posture is "ship a contract, not a stack."** The LiteLLM
compromise is the whole argument for the single-binary, minimal-dependency, Mode-2-is-
documentation decision in one incident: a trojaned `pip install` shipped
credential-stealing malware into anyone who bundled it. Yonder's response is
structural — one signed, reproducible, checksum-pinned artifact with a tiny dep tree,
and for the one place a heavyweight dependency is tempting (model routing), it ships
the *interface* and makes the user own the pin. Fewer things to trust, each one
verified, is the only supply-chain story that survives contact with a real CVE.
