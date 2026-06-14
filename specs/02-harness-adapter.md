# 02 — Harness Adapter: the Go interface every agent CLI wears

> The adapter layer that sits between a harness's native output dialect and the
> Yonder spine (spec 00). Spec 00 §4 froze the *shape* of `events.jsonl` — exactly
> one `meta` first, one `terminal` last, passthrough in between — and explicitly
> delegated to this document the two things it does not own: **how each harness's
> native output becomes that stream**, and **the heartbeat/timeout watchdog** that
> makes spec 00 §0's invariant ("silence is never success") true for harnesses
> that won't emit a terminal event on their own.
>
> **Status:** normative for v1. Source of truth for harness behavior is
> research/03 (the harness landscape).

---

## 0. The adapter contract, in one sentence

> **An adapter emits exactly one normalized `meta` and one `terminal` per job
> regardless of the harness's native format; it passes the middle through verbatim
> when the harness already speaks Claude-flavored stream-json, and normalizes it
> into that shape when it doesn't.**

Everything below is the mechanism for keeping that sentence true. The adapter is
**not** an event-vocabulary inventor (spec 00 §8) — its entire job is the two
owned records plus honest middle-of-stream translation. When in doubt, an adapter
does *less*: a correct `meta` + `terminal` with raw passthrough beats a clever
re-encoding that drops fields.

---

## 1. Where the adapter lives

The runner is a single static Go binary, `yonder`. A harness adapter is **Go code
inside that binary** — a small type that knows one harness's invocation and one
harness's output dialect. There is no plugin ABI, no subprocess-per-adapter, no
scripting layer: adding a harness means adding a Go type and registering it. This
keeps the remote footprint to one binary (spec 00 §8, "why a directory of files")
and makes the adapter set auditable in one place.

The runner's main loop is harness-agnostic:

```
claim ─► write meta ─► spawn argv ─► for each stdout line: Normalize ─► append
       ─► watchdog runs concurrently ─► on terminal/exit/timeout: write terminal
```

The harness-specific knowledge is fully contained in the `Harness` value the
runner selects from `spec.json.harness.kind`.

---

## 2. The `Harness` interface

Small and honest. Five methods; the runner owns everything else (claim, file IO,
sync, the watchdog clock).

```go
// Harness is the per-CLI adapter. One implementation per harness.kind.
// All methods are pure given the JobSpec; the runner supplies IO and timing.
type Harness interface {
	// Kind is the spec.json harness.kind enum value this adapter handles.
	Kind() string

	// Command returns the full argv to exec, already including model,
	// permission-mode, output-format and workdir flags resolved from the spec.
	// prompt.md is delivered on stdin (spec 00 §3.1), not in argv.
	Command(spec JobSpec, workdir string) (argv []string, env []EnvVar)

	// Normalize translates ONE raw stdout line from the harness into zero or
	// more normalized event lines to append to events.jsonl. For Claude-flavored
	// harnesses this is identity/passthrough (return the line unchanged). For
	// others it renames/reshapes. It MUST NOT emit meta or terminal — those are
	// owned by the runner. Returns nil to drop a line (e.g. non-JSON banner noise).
	Normalize(raw []byte) (events [][]byte)

	// DetectTerminal inspects a raw line for a NATIVE terminal signal. If the
	// harness emitted its own end-of-turn record (Claude/Cursor/Amp result,
	// Codex turn.completed/turn.failed, Gemini result), return the mapped
	// Terminal and true. The runner uses this to stop the watchdog and write the
	// single normalized terminal. Harnesses with no native terminal event
	// (Cline, aider, often Goose) always return (nil, false): the runner then
	// synthesizes from exit code (§4).
	DetectTerminal(raw []byte) (t *Terminal, ok bool)

	// MapModel maps spec.harness.model (null = default) to this harness's argv
	// token, or returns Managed/Config to tell Command how to apply it (§6).
	MapModel(model *string) ModelBinding

	// MapPermissionMode maps spec.harness.permission_mode to this harness's
	// autonomy flag(s). null = harness default. (§6)
	MapPermissionMode(mode *string) []string
}

// Terminal is the adapter's contribution to the spec-00 §4.3 record. The runner
// fills protocol/job_id/harness/sync/finished_at; the adapter sets these:
type Terminal struct {
	Status   string // success|failure|crashed|timeout|rejected (spec 00 §4.3)
	ExitCode int    // harness process exit code (or mapped from native record)
	Detail   string // human-readable reason on non-success; "" on success
}

type ModelBinding struct {
	Mode ModelMode // Flag | Config | Managed
	Args []string  // e.g. ["--model","composer-2.5"] when Mode==Flag
}
```

Notes that keep it honest:

- `Normalize` returns **0..n** lines so a single native event (e.g. Codex's
  `item.completed` wrapping an `agent_message`) can fan out, and noise lines can
  be dropped. It never returns `meta`/`terminal`.
- `DetectTerminal` is **separate** from `Normalize` because the native terminal
  record is also valid passthrough content: the runner both passes it through
  *and* reads its status to author the owned `terminal`. The two owned records are
  always runner-written, never harness-written, even when a perfectly good native
  `result` exists.
- There is intentionally **no** `Parse`/`Render`/`Cost` method. Rich rendering is
  the reader's job (spec 00 §4.1); the adapter does not interpret content.

---

## 3. The per-harness reference table

Adapter classes, smallest to largest:

| class | meaning |
|-------|---------|
| **identity** | native stdout is Claude-flavored stream-json; `Normalize` returns the line unchanged; native terminal mapped 1:1. |
| **passthrough** | same wire shape, light field touch-up (drop/rename a field) but no reshaping; native terminal present. |
| **name-map** | structured JSON, *different* event vocabulary; `Normalize` renames event types; native turn-end event maps to terminal. |
| **synth-terminal** | structured JSON middle, but **no native terminal event**; runner synthesizes terminal from exit code (§4). |
| **full-wrapper** | no structured output at all; adapter manufactures the entire normalized middle *and* the terminal from stdout + exit + git state. |

| harness | headless invocation | native output | adapter class | what it reaches |
|---|---|---|---|---|
| **claude** | `claude -p --output-format stream-json --verbose` (stdin prompt) | NDJSON `system/init`, `assistant`, `user`, `result` | **identity** (reference) | Claude family via `--model`; Bedrock/Vertex/Foundry |
| **cursor-agent** | `cursor-agent -p --output-format stream-json --force` | NDJSON `system/init`, `user`, `assistant`, `tool_call`, `result` — mirrors Claude | **passthrough** (result lacks `total_cost_usd`/`usage`; uses `request_id`) | **composer-2.5**, Auto, Opus 4.8, GPT-5.5, Gemini 3.1 Pro, Grok 4.3 via `--model` |
| **codex** | `codex exec --json` (`-m gpt-5.5`, `--full-auto`) | JSONL `thread.started`, `turn.started`, `item.*`, `turn.completed`, `turn.failed` | **name-map** | gpt-5.5/5.4/5.4-mini, gpt-5.3-codex-spark |
| **gemini** | `gemini -p --output-format json` (stream-json variant when present) | single `{response,stats,error?}`; or NDJSON `init/message/tool_use/result` | **name-map** (stream) / **synth-terminal** (single-object default) | gemini-2.5-pro / 3.x via `--model` |
| **amp** | `amp -x … --stream-json` (stdin prompt) | Claude-compatible NDJSON ending in `result/success` | **passthrough** (model is **managed** — no `--model`) | GPT-5.5 / Opus 4.8 / fast, modes deep/smart/rush |
| **opencode** | `opencode run --format json -m provider/model` (`--dir`) | streaming JSON events; ACP NDJSON in `serve` mode | **name-map** (terminal shape under-documented → confirm; fall back to §4) | any provider via models.dev (`provider/model`) |
| **cline** | `cline --json` `--auto-approve true` (`-c/--cwd`) | NDJSON `run_start`, `agent_event` (`ask`/`say`) — **no terminal event** | **synth-terminal** | free Kimi K2.5 + Anthropic/OpenAI/etc via `-m`/`-P` |
| **goose** | `goose run -t … --no-session --output-format stream-json` | line-delimited events; **terminal schema undocumented** | **synth-terminal** (use `DetectTerminal` if a native record is confirmed empirically) | provider/model via config/env overrides |
| **aider** | `aider -m … --yes` (`-f file`) | **plain text + git commits only — no JSON** | **full-wrapper** | LiteLLM model zoo via `--model` |

`cursor-agent` is the locked motivating case (spec 00 / project decisions): its
`-p --output-format stream-json` is near-identical to Claude's and is the
**only scriptable path to composer-2.5** (no public API), so it is the
highest-value second harness and very nearly an identity adapter. The honest
wrinkle is field-level, not structural — its `result` omits Claude's
`total_cost_usd`/`usage` and names ids differently — so it is classed
**passthrough**, not **identity**: pass the line through, do not promise the
missing fields.

aider is the lone **full-wrapper**: it has no machine-readable output and no
documented exit-code semantics. Its adapter runs aider, captures stdout, reads
the resulting git commit(s), and manufactures the entire normalized middle plus
the terminal. Its git-commit-as-output model already aligns with the Yonder spine
(spec 00 §5 pushes result commits back) — the only missing piece is the event
stream, which the wrapper synthesizes.

---

## 4. THE WATCHDOG

> Spec 00 §0 and §4.3 (`timeout`) delegate this section. It is the mechanism that
> makes "silence is never success" true for **every** row in §3, including the
> harnesses that emit no native terminal event and the ones that hang after their
> final message.

The runner authors the `terminal` record on **every** exit path. There are exactly
four ways a job reaches its terminal, evaluated in this precedence:

### 4.1 Native terminal detected (identity / passthrough / name-map)

`DetectTerminal` returned `(t, true)` for a line. The runner:
1. has already passed that line through as normalized middle, then
2. writes the owned `terminal` using `t.Status`/`t.ExitCode`/`t.Detail`, then
3. drains remaining stdout, reaps the process, and stops the watchdog.

Mapping of native records to status (spec 00 §4.3 enum):

| native record | status |
|---|---|
| Claude/Cursor/Amp `result` `subtype:success`, `is_error:false` | `success` (if sync push also succeeds) |
| Claude/Cursor/Amp `result` `is_error:true` / error subtype | `failure` |
| Codex `turn.completed` | `success` (if sync push also succeeds) |
| Codex `turn.failed` (has `error.message`) | `failure`, `detail` = message |
| Gemini `result` ok / exit 0 | `success`; exit 42 (input) / 53 (turn-limit) → `failure` with specific detail |

A harness that exits 0 with a native success record but whose result **push
failed** is still `failure` per spec 00 §4.3 — the runner downgrades after the
sync step, since `success` requires both halves.

### 4.2 Clean process exit, no native terminal (synth-terminal)

The process exited (EOF on stdout, child reaped) and `DetectTerminal` never fired.
Synthesize from the exit code:

```
exit_code == 0  → status:"success"   (subject to the sync-push downgrade in §4.1)
exit_code != 0  → status:"failure", detail:"harness exited N with no terminal event"
```

This is the Cline / Goose / single-object-Gemini path. It is also the aider path:
the full-wrapper additionally records `sync.head`/`dirty_files` from the git state
it produced. **A clean exit is enough to author a terminal** — what is *not* enough
is the absence of one.

### 4.3 Heartbeat timeout (the hang)

The dangerous case: the harness is alive, has stopped producing output, and will
not exit (a wedged tool call, a model stall, a hung MCP server). No native
terminal, no process exit — exactly the "quiet stream looks like done" failure
spec 00 §8 calls out.

Define a heartbeat over the **event log's own growth**, not wall-clock since start:

```
let last_progress = now() at meta-write
on every byte appended to events.jsonl (any Normalize output): last_progress = now()
on every child stdout read (even dropped lines):               last_progress = now()

watchdog tick (every tick_interval, default 5s):
  if (now() - last_progress) > idle_timeout AND child has not exited:
      kill the child process group (SIGTERM, then SIGKILL after grace)
      write terminal{ status:"timeout", exit_code: <killed code>,
                      detail: "no event-log progress for <idle_timeout>" }
      stop.
```

- `idle_timeout` is **per-job configurable** via `spec.json.harness.extra_args`
  contract or a remote default; the protocol fixes the *semantics*, not the
  number. Recommended default: **600s** of total silence. A separate, larger
  `hard_timeout` (default off) bounds total runtime regardless of progress and
  also fires `status:"timeout"`.
- The clock is **liveness of the log**, not of the model: a long, chatty
  tool-running turn keeps appending bytes and never trips the watchdog; a wedged
  process that has gone silent does. This is the only honest signal available
  uniformly across all nine harnesses — every adapter writes to one log.
- Killing the process group (not just the pid) is required because harnesses spawn
  tool subprocesses that can hold stdout open and defeat EOF detection.

### 4.4 Runner crash

If the runner itself dies (panic, OOM, signal), a deferred `recover()` /
`signal.Notify` trap writes `terminal{status:"crashed"}` before exit (spec 00
§4.3). On a remote with no chance to run the trap (hard kill -9 of the runner,
VM yanked), the orchestrator's own client-side deadline reports the job as
unresolved — **never as success** (spec 00 §6, `wait` must not resolve on silence).

### 4.5 The completeness claim

Combining §4.1–§4.4, every harness in §3 reaches a runner-written `terminal` on
every path:

| harness | normal path | hang path |
|---|---|---|
| claude, cursor-agent, amp | §4.1 native `result` | §4.3 timeout |
| codex | §4.1 native `turn.*` | §4.3 timeout |
| gemini | §4.1 (stream) or §4.2 (single-object) | §4.3 timeout |
| opencode, cline, goose | §4.2 clean exit | §4.3 timeout |
| aider | §4.2 clean exit + git state | §4.3 timeout |

There is no path on which a Yonder job goes silent and is counted done. That is
the whole point of the watchdog, and it is **non-negotiable** (spec 00 §8).

---

## 5. Headless AUTH BOOTSTRAP — the biggest practical risk

> Research/03 §"open Qs" names headless auth, not output format, as the real
> per-remote gotcha. An adapter that perfectly normalizes output is useless if the
> harness can't authenticate on an ephemeral remote with **no browser and no
> interactive TTY**. This section is normative for what spec 01 (remote) and spec
> 06 (security) must provide; the adapter only *declares* the style it needs.

Each `Harness` declares an `AuthStyle` and the runner refuses to start a job
(`status:"rejected"`, spec 00 §4.3) if the required credential is absent — silence
is never success, and a half-authed harness that prompts an invisible login is the
classic silent hang.

### 5.1 The three auth styles

| style | shape | ephemeral-remote story |
|---|---|---|
| **env-key** | read an API key from an env var the runner sets before exec | **easiest.** The remote bootstrap injects the secret; no harness-side login. |
| **stdin-key** | pass a key to a one-shot `login` subcommand on stdin | **easy.** One non-interactive command before the harness runs. |
| **device-code** | print a code + URL, poll until a human authorizes in a browser elsewhere | **painful.** Requires out-of-band human action; unsuitable for fire-and-forget ephemeral jobs unless the credential is pre-minted and cached. |

### 5.2 Per-harness auth (honest about the painful ones)

| harness | primary headless auth | style | notes |
|---|---|---|---|
| **claude** | `ANTHROPIC_API_KEY` (or `apiKeyHelper`) | env-key | under `--bare`/CI the keychain is skipped, so the env var is the path; Bedrock/Vertex use cloud creds instead. |
| **cursor-agent** | `CURSOR_API_KEY` env | env-key | clean for ephemeral remotes; the composer-2.5 path needs a Cursor account/key with CLI access. |
| **codex** | `codex login --with-api-key` (key on stdin) **or** `OPENAI_API_KEY` | stdin-key / env-key | also offers `--device-auth`; **avoid device-auth on ephemeral remotes**. |
| **amp** | `AMP_API_KEY` env | env-key | model is managed, so the key is the only knob. |
| **opencode** | `opencode auth login` or provider env keys | stdin-key / env-key | per-provider keys via models.dev; env keys preferred for headless. |
| **gemini** | `GEMINI_API_KEY` env (or Vertex creds) | env-key | OAuth login path exists but is device-code — avoid it headless. |
| **cline** | provider key via `-P`/env | env-key | free Kimi K2.5 tier still needs an account/key. |
| **goose** | provider key via config/env | env-key | config-driven; runner must template the config or set env. |
| **aider** | `--model` + provider env key (LiteLLM) | env-key | LiteLLM reads standard provider env vars. |

**Verdict:** env-key is the dominant, ephemeral-friendly style and every harness
in the table supports it. The trap is the device-code fallbacks (Codex
`--device-auth`, Gemini OAuth): an adapter **must never** invoke an interactive
login path on a remote — it would print a URL nobody sees and hang until the
watchdog kills it. Adapters select the non-interactive path explicitly.

### 5.3 Recipe shapes

```jsonc
// env-key (claude, cursor-agent, amp, gemini, cline, goose, aider)
// runner sets env before exec; Command() declares which vars it needs.
{ "env": [ { "name": "CURSOR_API_KEY", "fromSecret": "cursor/composer" } ] }

// stdin-key (codex, opencode) — one-shot login before the harness, non-interactive
//   sh: printf '%s' "$KEY" | codex login --with-api-key   (then: codex exec --json …)
```

How secrets *reach* the remote (vault, injected env, mounted file) is **spec 06's
job**; how the bootstrap step runs before the harness is **spec 01's job**. This
spec only fixes: (1) the adapter declares an `AuthStyle` + required var names, and
(2) the runner rejects rather than hangs when they're missing.

---

## 6. Model + permission-mode mapping

Each harness names these differently; the adapter is the translation table.

### 6.1 Model

`spec.json.harness.model` is **optional** (spec 00 §3) precisely because of this
spread. `MapModel` returns one of three bindings:

| binding | harnesses | how |
|---|---|---|
| **Flag** | claude (`--model`), cursor-agent (`--model composer-2.5`), codex (`-m`), gemini (`--model`), opencode (`-m provider/model`), cline (`-m`), aider (`--model`) | append a flag to argv |
| **Config** | goose | runner templates the harness config / sets provider env before exec |
| **Managed** | amp | model is chosen by the harness; `spec.model` must be `null` or the adapter rejects with detail "amp model is harness-managed" |

Adapters **must not** hardcode `composer-2.5` (or any token) blindly — research/03
flags that Cursor's display name ("Composer 2.5") differs from the CLI id; the
cursor-agent adapter resolves the token against the CLI's own model list and
fails closed (`rejected`) on an unknown id rather than silently falling back to a
default model.

### 6.2 Permission mode

`spec.json.harness.permission_mode` maps to each harness's autonomy flag(s). The
normalized vocabulary follows Claude's:

| normalized mode | claude | cursor-agent | codex | gemini/opencode/cline | aider |
|---|---|---|---|---|---|
| `bypassPermissions` | `--permission-mode bypassPermissions` | `--force` | `--full-auto` | `--auto-approve`/`--yolo`-class flag | `--yes` |
| `acceptEdits` | `--permission-mode acceptEdits` | (closest equivalent) | (sandbox flag) | auto-approve edits only | `--yes` (no finer grain) |
| `default` / `null` | harness default | harness default | harness default | harness default | interactive — **forbidden headless**; adapter forces `--yes` or rejects |

aider has no fine-grained permission model, so the adapter forces non-interactive
(`--yes`) and treats anything that would prompt as `rejected` — an unattended
remote must never block on a y/n prompt (it would hang into a §4.3 timeout).

---

## 7. Frozen vs. open

**Frozen for v1 (changing these is a behavior break):**
- The five-method `Harness` interface surface (§2) and the rule that `meta` +
  `terminal` are **always runner-written**, never harness-written (§2, §4).
- The four terminal paths and their precedence (§4.1 native → §4.2 clean-exit →
  §4.3 idle-timeout → §4.4 crash) and the completeness claim (§4.5).
- The watchdog keying on **event-log liveness**, not wall-clock or model output
  (§4.3).
- "Adapter declares `AuthStyle`; runner rejects on missing credential, never
  hangs" (§5).

**Open / additive (no break):**
- New harness rows in §3 and their adapter class.
- The numeric defaults for `idle_timeout` / `hard_timeout` / `tick_interval`.
- New `ModelBinding.Mode` values if a future harness needs one.
- The warm-pool / `serve`-attach mode (opencode ACP, Cursor worktrees) —
  research/03 §6 roadmap, explicitly **not v1**.

---

## 8. Why this shape (design rationale)

**Why five methods and not a fat plugin.** The adapter's honest job is tiny:
build argv, translate a line, recognize a native terminal, map a model, map a
permission mode. Everything reliability-critical — claiming, the log, sync, the
watchdog, the two owned records — lives in the harness-agnostic runner, so a
buggy adapter can mistranslate a *middle* line but can **never** break completion
detection. Keeping the interface small is what lets nine harnesses (and the next
nine) share one trustworthy spine.

**Why the runner, not the harness, writes `terminal` — even when a native one
exists.** If adapters were allowed to "forward" the harness's own terminal, the
invariant would be only as strong as the *least* reliable harness. By making the
runner author the record on every path and treating native terminals as mere
*input* to that decision (§4.1), the guarantee is uniform: identity adapters and
the aider full-wrapper produce the exact same record discipline. Spec 00 §0's
"silence is never success" becomes a property of the runner, not a hope about
each CLI.

**Why the watchdog watches the log, not the model.** A model can think quietly
for minutes mid-turn; a tool can run for an hour. Wall-clock timeouts either kill
legitimate long work or are set so high they never catch real hangs. Event-log
liveness is the one signal that means the same thing across all nine harnesses —
*the job is still producing observable progress* — and it degrades gracefully:
even a harness with no terminal event and no useful exit code (aider on a hang)
is caught the instant its log stops growing. That is the cheapest possible signal
that is also correct, which is exactly the trade spec 00 was built to make.

**Why auth is flagged as the top risk and pushed to specs 01/06.** Output
normalization is solved engineering — research/03 shows the field converged on
Claude stream-json. Credentials on an ephemeral, browserless remote are not: a
single device-code prompt turns a fire-and-forget job into an invisible hang. So
the adapter's only auth responsibility is to *declare its style and fail closed*;
the actual secret delivery (spec 06) and pre-harness bootstrap (spec 01) are where
the real work lives, and naming that boundary here is the point.
