# 03 — Sync Adapter: how source reaches the remote and results come back

> One of the adapters *around* the spine (spec 00). Sync answers exactly two
> questions: **how does the dispatched source code land on the remote**, and
> **how do the agent's results come back**. Everything here conforms to
> `spec.json.sync` and `terminal.sync` as frozen in spec 00 §3 / §4.3 — this
> document does not invent fields, it specifies the behavior behind them.
>
> **Status:** normative for v1. `kind: git-branch` is the v1 spine; the other
> kinds are specified here but phased (see the kinds table, §8).

---

## 0. The one decision

> **Source sync is git, by default branch-push — committed work only.** The
> orchestrator pushes local `HEAD` to a job-scoped ref, the remote resets a
> workspace to it, runs, and pushes result commits back on the same ref.

This is inherited verbatim from the existing system (research/00 §"Source sync =
git, exclusively") and locked for Yonder v1. The consequences are deliberate and
load-bearing: you sync *commits*, so you get a shared origin as the transport, a
push credential as the only remote secret, and **free PR-style diff review** of
whatever the agent did. Uncommitted work is not a first-class citizen of the
spine; the adapters that carry dirty trees (`rsync`, `archive`) exist, but they
are Phase 2+ and trade away provenance to get there.

---

## 1. The `Sync` interface

A single static Go binary implements both ends. The orchestrator-side and
runner-side methods are split because they run on different machines at different
times, but one `Sync` value (selected by `spec.sync.kind`) owns both halves so
the round trip is internally consistent.

```go
// Sync is selected once per job from spec.sync.kind. Small and honest:
// two methods on the orchestrator, two on the runner. No other surface.
type Sync interface {
	// Kind reports the spec.sync.kind this implementation serves.
	Kind() string // "git-branch" | "git-worktree" | "rsync" | "archive" | "none"
}

// orchestrator side — runs on the control plane (your laptop), pre-dispatch.
type Sender interface {
	// Push makes the dispatched source reachable by the remote and returns the
	// pinned ref the runner must materialize. For git-branch this pushes HEAD
	// to refs/heads/dispatch/<job-id> on origin. MUST be a no-op-safe retry.
	Push(ctx context.Context, repo Repo) (ref string, err error)

	// Pull retrieves result commits after terminal.sync.pushed==true. For the
	// git kinds this is `git fetch origin <ref>`; for non-git kinds it is the
	// inverse of the kind's result transport, or a no-op when none.
	Pull(ctx context.Context, repo Repo, ref string) error
}

// runner side — runs on the remote, inside the detached runner (spec 00 §5).
type Receiver interface {
	// Prepare materializes the dispatched source into a workdir the harness will
	// run in, reset exactly to spec.sync.ref. MUST fail loudly (returns err →
	// terminal status:"failure") rather than run against a wrong/partial tree.
	Prepare(spec Spec) (workdir string, err error)

	// PushResults publishes whatever the harness left behind and reports the
	// three fields that populate terminal.sync. Called on the success path only
	// when spec.sync.push_results==true; the head/dirty values are still
	// computed and reported even when push is disabled or fails.
	PushResults(workdir string) (head string, dirty int, pushed bool, err error)
}
```

`Prepare` is the only method that gates whether the harness runs at all: a
malformed or unreachable source is a `rejected`/`failure` terminal, never a run
against the wrong tree. `PushResults` is the sole author of the `terminal.sync`
object (spec 00 §4.3) — see §6.

---

## 2. `git-branch` — THE SPINE

The full round trip, end to end:

```
orchestrator (laptop)                         remote runner
─────────────────────                         ─────────────────────
Push: git push origin                  ──►     origin (shared, e.g. GitHub)
      HEAD:refs/heads/dispatch/<id>
                                               Prepare:
                                                 clone-or-fetch → workspace/<repo_name>
                                                 git fetch origin dispatch/<id>
                                                 git reset --hard FETCH_HEAD
                                                 git clean -fd
                                               (run harness in that workdir)
                                               PushResults:
                                                 git push origin HEAD:dispatch/<id>
Pull: git fetch origin dispatch/<id>   ◄──     result commits on the same ref
```

Illustrative commands (the Go binary issues these; never chained):

```sh
# orchestrator, Push:
git push origin HEAD:refs/heads/dispatch/2026-06-13-141103-build-installer

# remote, Prepare (workspace keyed by repo_name):
git -C "$WS/repo" fetch origin dispatch/2026-06-13-141103-build-installer
git -C "$WS/repo" reset --hard FETCH_HEAD
git -C "$WS/repo" clean -fd

# remote, PushResults:
git -C "$WS/repo" push origin HEAD:dispatch/2026-06-13-141103-build-installer
```

**Why committed-only.** The transport is a ref. Git only moves what is committed,
so anything the orchestrator hasn't committed is invisible to the dispatch — the
submit path warns on a dirty working tree but proceeds with `HEAD`. This is not a
limitation to apologize for: it makes the dispatched unit a single immutable
commit graph, which is what makes a job *reproducible, replayable, and
diff-reviewable*. The same property on the way back means the agent's entire
output is a set of commits you review as a PR, not an opaque tarball.

**Consequences (the honest cost).**
- Needs a **shared origin** both ends can reach (the orchestrator pushes to it,
  the remote fetches and pushes back to it).
- Needs a **push credential on the remote** — and the remote runner is detached
  and frequently *profile-less* (research/00 §"Git auth in a profile-less
  session": the first dispatched job crashed exactly here). The credential
  mechanics are **deferred to spec 06**; this spec only requires that `Prepare`
  and `PushResults` run inside whatever credential context spec 06 establishes,
  and that an auth failure surfaces as a `failure` terminal (never a hang — SSH
  and git must be non-interactive so a missing credential fails fast).
- You get **free PR-style review**: the result ref is a branch you can open a PR
  against, diff, or cherry-pick.

**`ref` is pinned, always.** `spec.sync.ref` MUST be exactly
`dispatch/<job-id>` and fully-qualified on push (`refs/heads/dispatch/<id>`).
`Prepare` re-validates this before any `reset`/`clean`: a malformed spec must
**never** be able to check out or push `main`/`master`. This is the spine's
single most important safety property (spec 00 §3 rule 3, spec 06 §2). A `ref`
that does not match `^dispatch/<job-id>$` is a `rejected` terminal, full stop.

---

## 3. `git-worktree` — the same-machine fast path

When the remote is *the same machine and the same repository* as the
orchestrator, pushing to origin and fetching it back is pure ceremony. The
synthesis flagged this: it is still the git spine — commits, pinned ref, diff
review — but with **no round trip to origin**.

```sh
# Prepare, when remote.kind==local && same repo:
git -C "$REPO" worktree add --detach "$WS/<job-id>" dispatch/<job-id>
# (the ref still exists locally; submit created it without pushing)
```

The orchestrator's `Push` creates the local ref `dispatch/<job-id>` pointing at
`HEAD` but does **not** push to origin; `Prepare` adds a detached worktree at
that ref into a per-job directory; `PushResults` commits in the worktree and
updates the local ref (and `Pull` is a no-op — the commits are already in the
shared object store).

**When the orchestrator picks this automatically.** Selection is automatic, not
user-specified, under exactly this condition:

> `remote.kind == "local"` **AND** the remote's working repo is the **same git
> repository** (same `.git` object store) as the orchestrator's.

In that case the orchestrator rewrites `spec.sync.kind` from `git-branch` to
`git-worktree` at submit time. Any other remote (SSH, container, cloud) keeps
`git-branch`. Worktrees also dodge the shared-workspace race (§7) for free
because each job gets its own working directory.

---

## 4. `rsync` — the dirty-tree adapter (Phase 2+)

For when you need to dispatch **uncommitted** work — a debugging session against
a tree you don't want to commit, or a repo-less directory. `Prepare` is fed by an
`rsync` of the orchestrator's working tree (respecting `.gitignore`-style
excludes) into `workspace/<repo_name>`; `PushResults` rsyncs the workdir back.

**Tradeoffs (why it's not the spine).**
- **No diff review** — you get a synced directory, not a commit graph.
- **No provenance** — there is no immutable ref recording what ran. A job is no
  longer reproducible from its spec alone.
- Requires an `rsync` binary on both ends — the only kind that breaks the
  "single static Go binary, no external sync dependency" property, so it is
  opt-in and **Phase 2+**.

`terminal.sync.head` is `null` for rsync (no commit); `dirty_files` is reported
as the count of files that differed on the way back (§6).

---

## 5. `archive` — tar over the existing transport (Phase 2+)

For remotes with **no git and no rsync** — some minimal containers, locked-down
build images. `Prepare` receives a one-shot `tar` stream over the remote's
existing transport (the same SSH/exec channel spec 01 uses), unpacked into
`workspace/<repo_name>`. It is **one-shot**: by default there is **no result
push** (`push_results:false`), because there's no incremental channel back. A
paired result archive (tar the workdir back over the same transport) is possible
but must be explicitly requested; absent that, results stay on the remote and
`terminal.sync.pushed` is `false`.

`archive` is the lowest-common-denominator escape hatch: it assumes nothing but
a filesystem and a byte stream. It buys reach at the cost of everything the git
spine gives you, so it too is **Phase 2+**.

---

## 6. `none` — in-place (long-lived dev boxes)

The remote **already has the code** — a long-lived dev box, a checkout someone
maintains by hand, a mounted volume. `Push` is a no-op, `Prepare` returns the
pre-existing workdir as configured (it does **not** reset or clean — that's the
point), and `PushResults` does nothing.

Per spec 00 §4.3, when `sync.kind == "none"` the entire `terminal.sync` object is
**`null`** — there is no push, no head to report, no dirty count that means
anything in Yonder's terms (the box's state is the user's responsibility). This
is the one kind where Yonder deliberately surrenders provenance because the user
asked for an in-place run.

---

## 7. Populating `terminal.sync`

`PushResults` is the sole author of the `terminal.sync` object (spec 00 §4.3):

```jsonc
"sync": { "pushed": true, "dirty_files": 0, "head": "a1b2c3d" }   // or null
```

| kind | `pushed` | `dirty_files` | `head` |
|------|----------|---------------|--------|
| `git-branch` | true iff push to `dispatch/<id>` succeeded | uncommitted entries after the harness (count of `git status --porcelain` lines) | result commit SHA (`git rev-parse HEAD`) |
| `git-worktree` | true iff local ref updated | same as git-branch, in the worktree | result commit SHA |
| `rsync` | true iff the return rsync completed | files that differed on the way back | `null` (no commit) |
| `archive` | false unless a paired result archive was requested+sent | from the unpacked diff, if computed | `null` |
| `none` | — entire `sync` object is `null` — | — | — |

**What `dirty_files > 0` means.** The harness left **uncommitted changes** in the
workspace. For the git kinds this is expected to be `0` on a well-behaved job
(the prompt tells the agent to commit its work — spec 00 §3.1), so a non-zero
count is a *signal*, not a silent loss: it is surfaced in the terminal record so
the orchestrator (and the human) can see "the agent did work it didn't commit."
The changes are **surfaced, not lost** — they remain in the remote workspace
(and, for `git-worktree`, in your local worktree) for inspection or rescue. A
non-zero `dirty_files` does **not** by itself fail the job; `success` still
requires only "harness exited 0 **and** result push succeeded" (spec 00 §4.3).

---

## 8. The remote workspace

**Workspace keyed by `repo_name`.** Every git kind materializes into
`workspace/<repo_name>` (existing system: `C:\work\<repo>`). `repo_name` is a
single validated path segment (`^[A-Za-z0-9][\w.-]*$`, spec 00 §3) — `Prepare`
re-validates it before touching the filesystem so a malformed spec can't escape
the workspace root.

**The shared-workspace race (the teardown's known limit #5).** Two jobs for the
*same* repo, dispatched to the *same* remote, both resolve to
`workspace/<repo_name>` and **race**: job B's `reset --hard` + `clean -fd` can
yank the tree out from under job A mid-run. The existing system mitigates this
only crudely (a `-N` flag to pick a different workspace key by hand).

Yonder's fix is structural and per-kind:
- **`git-worktree`** gives each job its **own** working directory
  (`$WS/<job-id>`) over a shared object store — concurrent same-repo jobs no
  longer collide, and this is the same-machine default anyway (§3).
- **`git-branch`** gets a **per-job workspace directory** option:
  `workspace/<repo_name>/<job-id>` (clone-or-fetch into the per-job dir) when
  concurrency on a repo is expected, falling back to the shared
  `workspace/<repo_name>` for the cheap single-job-per-repo case. The choice is a
  remote-registry property (spec 01), not a protocol field — the spine is
  unchanged either way.

The invariant the workspace layout must preserve: **`Prepare` for job X never
mutates the working tree of an in-flight job Y.** Worktrees and per-job dirs both
satisfy it; the bare shared workspace does not, and is therefore only safe under
the one-job-per-repo assumption.

---

## 9. Kinds at a glance

| kind | committed-only? | needs origin? | result review? | round trip | phase |
|------|-----------------|---------------|----------------|------------|-------|
| `git-branch` | yes | yes (shared) | yes — PR diff | push → fetch/reset → push → fetch | **v1 (spine)** |
| `git-worktree` | yes | no (local objects) | yes — local diff | none (same object store) | v1 |
| `rsync` | no (dirty trees) | no | no | rsync out → rsync back | Phase 2+ |
| `archive` | no | no | no | tar out → (optional) tar back | Phase 2+ |
| `none` | n/a (in-place) | no | n/a (`sync` is null) | none | v1 |

---

## 10. Why this shape (design rationale)

**Why git-branch is the spine and not rsync.** The cheapest thing a fleet of
heterogeneous remotes can agree on is *a git ref on a shared origin*. It needs no
agent installed (the remote already has git, or gets one static binary), no open
port, no daemon — exactly the minimalism spec 00 §8 is built to preserve. And it
hands you, for free, the thing every other dispatch system bolts on later:
provenance and review. A dispatched job is a commit; its result is a commit; the
audit trail is `git log`. rsync can move more (dirty trees), but it moves it as
an opaque blob with no record of what ran — which is why it's an adapter, not the
spine.

**Why one `Sync` value owns both ends.** The push side and the prepare side must
agree on the ref, the workspace key, and the credential context, or you get the
classic split-brain bug: the orchestrator pushed to one place, the runner fetched
from another, and the job runs against stale source. Binding both halves to a
single kind selected once from `spec.sync.kind` makes that disagreement
unrepresentable. The interface stays small — `Push`/`Pull`/`Prepare`/
`PushResults` — because the spine only needs source-out and results-back; any
adapter that wants more is doing too much.

**Why dirty changes are surfaced, never swallowed.** A headless agent that does
work and forgets to commit it is a real failure mode, and the worst possible
response is to silently `clean -fd` it into oblivion on the next job. By counting
uncommitted files into `terminal.sync.dirty_files` — without failing the job —
Yonder turns "the agent left a mess" from a silent data-loss into a visible
signal, consistent with spec 00 §0's core stance: the system reports mechanical
truth and lets the human read the verdict.

**Why automatic `git-worktree` selection.** The same-machine case is common (a
`local` remote running against the repo you're already in) and round-tripping it
through origin is wasted latency and a needless credential dependency. Detecting
`remote.kind==local && same repo` and silently switching to worktrees keeps the
fast path fast without adding a knob the user has to know about — the spine's
behavior (commits, pinned ref, review) is identical, only the transport collapses.
