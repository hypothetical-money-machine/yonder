# 05 — Model-Router Mode: documented, not built

> A scoped **guide**, not an adapter contract. Yonder builds **Mode 1** (harness
> dispatch — the spine of specs 00–04). **Mode 2** (model routing) is an optional,
> third-party capability you can stand up *alongside* Yonder. This document tells
> you how, draws the boundary that makes it a separate mode, and lists the caveats
> so you go in with eyes open. Derived from research/02.
>
> **Status:** normative where it states rules; advisory where it documents a
> capability Yonder does not ship. **Yonder does not bundle, own, or ship a
> routing proxy in v1.**

---

## 0. Two modes that reach disjoint targets

Yonder swaps "the brain" of a coding job in exactly one way: **Mode 1 — harness
dispatch.** There is a second, unrelated way to swap a model that lives *outside*
Yonder: **Mode 2 — model routing.** They are not alternatives to each other; they
point at **disjoint targets** and operate at different layers.

| | **Mode 1 — harness dispatch** | **Mode 2 — model routing** |
|---|---|---|
| What it swaps | the **harness** (`claude`, `cursor-agent`, `codex`, …) | the **model behind one harness** (`claude`'s own loop) |
| Mechanism | Yonder dispatches a job → runner → headless agent → terminal record (specs 00–02) | `ANTHROPIC_BASE_URL` → a proxy → some other provider |
| Who owns it | **Yonder** (the whole product) | a **third-party proxy** you bring (LiteLLM / claude-code-router) |
| Reaches | every harness, incl. **composer-2.5** via `cursor-agent` | OpenAI / Gemini / DeepSeek / Qwen / Bedrock / Vertex / Ollama |
| Cannot reach | — | **composer-2.5** (no raw-inference endpoint exists — §2) |
| Status in v1 | **built, frozen** | **documented only** |

> **Rule.** Yonder v1 implements Mode 1. Mode 2 is a capability you compose from
> existing tools; Yonder neither ships a proxy nor depends on one. Nothing in
> Mode 2 may alter the spine: the job-dir ABI, the event log, and **the one
> invariant — silence is never success (spec 00 §0)** — hold regardless of which
> model answers behind the base URL.

---

## 1. Why these are different layers

Mode 1 replaces the *agent program* driving the job. Mode 2 leaves the agent
program (`claude -p`) exactly as-is and only redirects **where its inference
calls go**. Claude Code points all API traffic at whatever `ANTHROPIC_BASE_URL`
names; a proxy that speaks the **Anthropic Messages** format (`/v1/messages`,
`/v1/messages/count_tokens`) can stand in for `api.anthropic.com` with no fork or
patch of Claude Code (research/02 §1, §"Adversarial verification").

That is the whole of Mode 2: an env var plus a sidecar. It is genuinely useful —
and **commoditized**: LiteLLM, claude-code-router, and Conductor already do it
well. There is no reason for Yonder to reimplement it.

---

## 2. The decisive boundary: composer is a Mode 1 target, not a Mode 2 target

The motivating example for "swap the model" is usually **composer-2.5** (Cursor's
agentic model). It is the cleanest case that forces the two-mode split:

> **There is nothing for `ANTHROPIC_BASE_URL` to point at for composer.** Cursor
> exposes **no raw-inference endpoint anywhere** — no `/v1/chat/completions`, no
> `/v1/messages`. Every Cursor surface (Cloud Agents API, TS/Python SDK,
> `cursor-agent` CLI) is **agent-scoped**: you create an agent that runs inside
> Cursor's harness with `model.id: "composer-2.5"`. Composer is not a model you
> call; it is a model that runs *inside* Cursor's agent (research/02 §5).

Therefore the user's motivating example is a **Mode 1** thing. You reach composer
by **driving `cursor-agent` headless** as a Yonder harness adapter (spec 02) — not
by routing. **Routing cannot do it.** Beware the wording trap: blogs that say you
can "call composer via the Cursor SDK" mean *agent creation* (`model.id` on a run),
not raw inference. Yonder messaging must not blur this, or users will expect to
route to composer and hit a wall.

---

## 3. How Mode 2 works, if you want it

This is advisory: do it yourself with an existing proxy. Pick one:

- **claude-code-router** — solo, zero-infra, per-scenario routing (`default` /
  `background` / `think` / `longContext` / `webSearch` buckets).
- **LiteLLM** — team, with auth, audit, and model allowlists via scoped virtual keys.

A minimal worked example, pointing Claude Code at a **LiteLLM proxy you already
run** (Yonder ships none of this):

```bash
# 1. Start your chosen proxy yourself (PINNED — see §4(e)). It serves the
#    Anthropic Messages API on some local port. Yonder does not start it.
#    litellm --config ./litellm.config.yaml --port 4000   # your proxy, your pin

# 2. Redirect Claude Code's own loop at it before dispatching the job.
export ANTHROPIC_BASE_URL=http://127.0.0.1:4000
export ANTHROPIC_AUTH_TOKEN=$LITELLM_MASTER_KEY

# 3. (Optional) populate the /model picker from the gateway. Off by default;
#    only surfaces models whose id begins with claude/anthropic; CC v2.1.129+.
export CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY=1

# 4. Run Claude Code exactly as normal — the loop is unchanged, only the backend moved.
claude -p --output-format stream-json
```

```yaml
# litellm.config.yaml — your file, your provider keys. Illustrative, not shipped.
model_list:
  - model_name: claude-sonnet            # the id Claude Code asks for
    litellm_params:
      model: openai/gpt-some-model        # the upstream it really hits
      api_key: os.environ/OPENAI_API_KEY
```

The gateway must forward the `anthropic-version` and `anthropic-beta` request
headers, or Claude Code runs with reduced functionality (research/02 §"Adversarial
verification").

---

## 4. Caveats — read before you route

Each row is a real, cited failure mode (research/02 §4–§5). These are **warnings**,
not edge cases.

| # | Caveat | What actually happens |
|---|--------|-----------------------|
| (a) | **Cannot reach composer** | No raw-inference endpoint exists. Composer is Mode 1 only (§2). |
| (b) | **Degraded tool-use fidelity** | A proxy overwriting `finish_reason: "tool_calls"` → `"stop"` makes Claude Code treat the reply as plain text and **the agent loop breaks**. Tool-name mutation (`Bash`→`bash`) yields "No such tool available." On reasoning-model transformers, streamed tool-call deltas corrupt and **tool success drops 100% → 0%**. |
| (c) | **Broken prompt caching** | A custom `ANTHROPIC_BASE_URL` gateway forces tools into the **cached prefix** and **disables tool-search deferral** (per Anthropic's own docs); any tool-list change then invalidates the whole cache. Non-Anthropic backends rarely implement prefix caching at all. |
| (d) | **Commoditized** | LiteLLM, claude-code-router, and Conductor all already do this. Yonder reimplementing it would add nothing. |
| (e) | **Security — supply chain** | LiteLLM PyPI **1.82.7 / 1.82.8** shipped **credential-stealing malware**. A proxy in this position sees every prompt **and your `ANTHROPIC_AUTH_TOKEN`**. **Pin and verify any proxy you choose; never run an unpinned one.** |

> **Net.** Mode 2 is *good enough* for chat / refactor / summarize and light tool
> use, and **fragile** for heavy agentic tool loops — especially against reasoning
> models. Route tool-heavy jobs to **non-reasoning chat models**, and **never
> silently fall back** to routing for a job that needs the full tool loop.

---

## 5. If you still want it — a future, additive hook

Yonder does **not** build Mode 2 in v1, but the spine leaves room for it later
**without a protocol bump**, because it is purely an env-var concern:

- A future `spec.json.harness.env` passthrough could carry `ANTHROPIC_BASE_URL`
  and `ANTHROPIC_AUTH_TOKEN` to a `claude` harness, so a routed job is just a
  normal Mode 1 dispatch with two extra env vars set on the runner. This is
  **additive** (spec 00 §7: new optional `harness.*` fields bump nothing).
- Yonder would still **not start or bundle the proxy.** The user runs and pins
  their own; Yonder only forwards the address. The terminal-record invariant
  (spec 00 §0) is unaffected — it does not care which model produced the tokens.

We deliberately stop short of bundling a proxy for two reasons: **security** —
a shipped proxy is a credential-bearing supply-chain liability we'd own (§4(e));
and **scope** — it is commoditized (§4(d)), so owning it buys nothing and costs
maintenance and trust.

---

## 6. Design rationale — why documenting beats building

Building Mode 2 would mean **reimplementing a solved, commoditized thing**
(LiteLLM / claude-code-router already nail it), **owning a security liability**
(a proxy that sees every prompt and the auth token, with a live supply-chain CVE
in the category), and **shipping a capability that cannot even do the headline
use-case** (composer is Mode 1 only). Documenting it instead lets a user who
genuinely wants routing compose it from a pinned, audited proxy in minutes, keeps
Yonder's surface area small, and keeps the one invariant the only promise Yonder
makes about completion. **Mode 1 is the product; Mode 2 is a footnote you can opt
into.** That asymmetry is the point.
