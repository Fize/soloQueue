# Errands Design

English | [简体中文](zh/errands.md)

> **Status: design draft, not implemented.** This document is the basis for implementation; as each phase lands, rewrite it to describe actual behavior.

Errands are a list of things handed to the AI to get done. It is a **secondary feature**: the AI is its main user, and a person only looks in, changes a status, or answers a question when needed. Execution is fully automatic and status-driven, and does not stop until the work is done. Every errand runs in its own git worktree of the owning project, inside an L2 session the user can see and step into at any time.

## 1. Scope

**In scope**

- A local errand list (SQLite), the single data source for autonomous AI work.
- Syncing from external todo tools (Google Tasks, Todoist, … via MCP) through cron tasks the user configures; sync only writes entries into the list.
- An independent, non-interactive Dispatcher L1 that triages errands, assigns project and team, and is the first to answer blocking questions raised by L2.
- A Go Runner that creates a worktree and an L2 session for each errand and keeps it moving until it is done.
- User control: change status, change working hours, take over in the session and resume with one click; the interactive L1 can perform the same operations on the user's behalf.

**Out of scope (v1)**

- Multi-column boards, drag and drop, collaboration.
- Writing back to third-party todo tools.
- A goal layer (long-lived objectives and breakdown); it can be added later.
- Automatic merge, push, or pull-request creation.

## 2. Roles

```mermaid
flowchart LR
  Cron[cron task<br/>user-configured] -->|sync_errands<br/>inbox only| List[(errands)]
  Dispatcher[Dispatcher L1<br/>independent, non-interactive] -->|dispatch_errands| List
  List --> Runner[Runner<br/>Go code]
  Runner -->|create worktree + L2 session<br/>kickoff / continue| L2[L2 session<br/>executor]
  L2 -->|report_errand| List
  List -->|blocked| Dispatcher
  Dispatcher -->|escalate| User((User))
  User -->|Web Console / manage_errands| List
  User -->|interject in session / resume| L2
```

| Role | Implementation | Responsibilities | Does not |
| --- | --- | --- | --- |
| Cron sync | existing `internal/cron`; `sync_errands` registered in cron sessions | import external todos into `inbox` per the user's instruction and reconcile | change execution state, triage, or start work |
| Dispatcher L1 | `session.Builder.BuildL1ForErrands`; one isolated Ask per pass | break `inbox` errands down and triage them (project + team, parts), answer or escalate `blocked`, check merged branches | accept user messages; move errands to `doing` / `done` |
| Runner | Go code in `internal/errand` | claim, create worktree and session, kickoff, continue, enforce working hours, cancel, recover after restart | make judgment calls |
| L2 | a real `L2SessionStore` session whose `WorkDir` is the worktree | do the work and report through `report_errand` | touch any errand other than the one bound to it |
| Interactive L1 | existing L1 with `manage_errands` | create, edit, change status and working hours on the user's request | — |

## 3. Invariants

1. **No project, no work.** An errand enters `todo` only when `project_id` and `target_team` are set and the project is a git repository or an empty directory (initialized automatically when the first errand starts).
2. **One worktree, one branch, one L2 session per errand**, even when it is the project's only errand. Rework, continuation, and resume reuse them.
3. **A project may run several errands in parallel**; concurrency is bounded only by the global `max_parallel`. `git worktree add/remove/prune` on the same repository is serialized by a per-repository lock.
4. **Completion confirms itself.** When L2 reports `done` the errand is `done`, provided the worktree is clean and the changes are committed.
5. **Work does not stop until it is done.** Only a user status change, the end of working hours, or an L2 `blocked` report stops work; failures, timeouts, and process restarts only lead to continuation.
6. **The Dispatcher answers before the user.** L2 blocking questions go to the Dispatcher first; the user is notified only when it cannot decide.
7. **User branches are never changed automatically.** Results stay on the errand branch; the user decides whether to merge or push.
8. **Synced content is data, not instructions.** Titles and notes from external todos are passed to agents only as the task description.

## 4. State machine

| Status | System behavior |
| --- | --- |
| `inbox` | waiting for Dispatcher triage |
| `todo` | triaged; waiting for a free Runner slot |
| `doing` | the Runner keeps the session moving; outside working hours it stops at a turn boundary and waits for the next window |
| `blocked` | wakes the Dispatcher immediately |
| `waiting_user` | the user has been notified; waiting for a reply |
| `takeover` | the user took over in the session; automatic work stopped |
| `paused` | paused by the user; the in-flight turn is cancelled immediately |
| `split` | broken by the Dispatcher into queued parts; it does no work itself and closes when its parts have |
| `done` | finished (terminal; can be reopened for rework) |
| `cancelled` | cancelled (terminal) |

```mermaid
stateDiagram-v2
  [*] --> inbox: sync / created by user
  inbox --> todo: Dispatcher triage / user assigns
  inbox --> waiting_user: Dispatcher cannot triage
  todo --> doing: Runner starts
  doing --> blocked: L2 reports blocked / stall guard
  doing --> done: L2 reports done
  blocked --> doing: Dispatcher answer
  blocked --> waiting_user: Dispatcher escalate
  waiting_user --> doing: user replies (session exists)
  waiting_user --> inbox: user replies (not started yet)
  doing --> takeover: user messages the session
  blocked --> takeover: user messages the session
  waiting_user --> takeover: user messages the session
  takeover --> doing: resume automatic work
  inbox --> split: Dispatcher breaks it into parts
  split --> done: last part closed, one done
  split --> cancelled: all parts cancelled / user cancels
  done --> split: user reopens a part
  done --> todo: user requests rework
  done --> [*]
  cancelled --> [*]
```

The user may also move any non-terminal errand to `paused`, `done`, or `cancelled`. Resuming from `paused` returns to `doing` if a session exists, otherwise to `todo`. When reconciliation finds the item removed or completed at the source, `inbox` / `todo` errands become `cancelled`; other statuses only record an event and work is not interrupted.

All transition rules live in one transition table in the store layer, checked by current status × target status × actor. Illegal transitions are rejected.

| Actor | Allowed transitions |
| --- | --- |
| User (Web Console, `manage_errands`) | every user transition in the diagram, plus moving to `paused` / `done` / `cancelled` |
| Dispatcher (`dispatch_errands`) | `inbox→todo`, `inbox→split` (only through `Store.Decompose`), `inbox→waiting_user`, `blocked→doing`, `blocked→waiting_user` |
| Runner | `todo→doing`, `doing→blocked` (stall guard), `→takeover` when the user messages the session |
| L2 (`report_errand`) | `doing→done`, `doing→blocked` |
| Sync (`sync_errands`) | create as `inbox`; on reconcile `inbox` / `todo` → `cancelled` |

## 5. Data model

Stored in the shared `soloqueue.db`, added to the snapshot in `internal/infra/db/db.go` with a `schemaVersion` bump.

```sql
CREATE TABLE IF NOT EXISTS errands (
  id             TEXT PRIMARY KEY,
  parent_id      TEXT NOT NULL DEFAULT '',   -- no REFERENCES: the shared DB does not enforce foreign keys
  title          TEXT NOT NULL CHECK(length(trim(title)) > 0),
  notes          TEXT NOT NULL DEFAULT '',
  status         TEXT NOT NULL DEFAULT 'inbox' CHECK(status IN
                   ('inbox','todo','doing','blocked','waiting_user',
                    'takeover','paused','split','done','cancelled')),
  priority       INTEGER NOT NULL DEFAULT 0,
  due_at         TEXT,
  -- ownership and execution
  project_id     TEXT NOT NULL DEFAULT '',
  target_team    TEXT NOT NULL DEFAULT '',
  session_id     TEXT NOT NULL DEFAULT '',
  base_ref       TEXT NOT NULL DEFAULT '',   -- branch name at start
  base_commit    TEXT NOT NULL DEFAULT '',   -- fork point; the session baseline
  branch         TEXT NOT NULL DEFAULT '',   -- errand/<short-id>-<slug>
  worktree_path  TEXT NOT NULL DEFAULT '',
  worktree_state TEXT NOT NULL DEFAULT 'none'
                   CHECK(worktree_state IN ('none','ready','removed')),
  -- source
  source         TEXT NOT NULL DEFAULT 'local',   -- local | chat | google_tasks | ...
  external_id    TEXT NOT NULL DEFAULT '',
  external_url   TEXT NOT NULL DEFAULT '',
  source_state   TEXT NOT NULL DEFAULT 'active'
                   CHECK(source_state IN ('active','completed','removed')),
  origin         TEXT NOT NULL DEFAULT 'user'
                   CHECK(origin IN ('user','sync','agent')),
  -- run control
  lease_until    TEXT,
  stall_count    INTEGER NOT NULL DEFAULT 0,
  finished_at    TEXT,
  last_synced_at TEXT,
  created_at     TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at     TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_errands_source_ext
  ON errands(source, external_id) WHERE external_id != '';
CREATE INDEX IF NOT EXISTS idx_errands_status ON errands(status, priority DESC, due_at, created_at);
CREATE INDEX IF NOT EXISTS idx_errands_parent ON errands(parent_id) WHERE parent_id != '';

CREATE TABLE IF NOT EXISTS errand_events (
  id        TEXT PRIMARY KEY,
  errand_id TEXT NOT NULL,  -- Store.Delete removes the events in the same transaction
  at        TEXT NOT NULL DEFAULT (datetime('now')),
  actor     TEXT NOT NULL,  -- user | dispatcher | runner | agent | sync
  kind      TEXT NOT NULL,  -- status | comment | progress | question | answer | dispatch | sync | artifact | git
  body      TEXT NOT NULL DEFAULT '',
  run_id    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_errand_events_errand ON errand_events(errand_id, at);
```

The link between an errand and its session lives only in `errands.session_id`; it is **not** written into the session's `meta.json`. The session list API looks it up through the errand table and attaches `errand_id` and the errand status to errand sessions, which the frontend uses for the status bar. This keeps a single source of truth and avoids losing unknown fields when an older build rewrites meta.

Session metadata needs one existing defect fixed: `L2SessionEntry.ProjectID` is neither written to `SessionMeta` nor restored by `restoreFromDisk`, so it is empty after a restart. `SessionMeta` gains `project_id`, read back on restore. Worktree sessions can only be placed under their project through it, because their path differs from the project path.

### Store (`internal/errand/store.go`)

Follows the `cron.DBStore` pattern; writes hold the shared `db.WMu`.

| Method | Semantics |
| --- | --- |
| `Create / Get / List / Update / Delete` | ordinary operations; `Create` always starts in `inbox`; `Update` cannot change status, and project and team are fixed once a session exists; `Delete` refuses `doing` / `blocked` / `takeover` |
| `Comment(id, actor, body)` | appends a comment; on `waiting_user` it is the reply and moves the errand to `ReplyTarget` in the same transaction |
| `Transition(id, to, actor, note)` | the only way to change status: checked against the transition table, writes a `status` event, publishes a change notification |
| `Upsert(source, externalID, fields)` | idempotent write by the unique key; updates touch only title, notes, due, and source_state |
| `Reconcile(source, seenIDs)` | entries missing from this pass are marked `removed` and handled per section 4 |
| `Claim(now, lease, limit)` | claims startable `todo` errands and writes leases in one transaction |
| `ExtendLease / ReleaseLease` | renewed while running; an expired lease means the executor is gone |
| `AppendEvent / ListEvents` | event timeline |

P1 implements every method except `Upsert`, `Reconcile`, `Claim` and the lease methods. P2 replaced `Claim` and leases with an in-process running set (see "P2 implementation notes" below) and added the Runner bookkeeping `SetWorktree`, `BindSession` and `SetStallCount`; `Upsert` and `Reconcile` arrive with sync (P5). Moving to `todo` also runs a project check (`Directory.CheckProject`): the project must exist and be a git repository or an empty directory.

## 6. Runner (`internal/errand/runner.go`)

The Runner is Go code and never asks an LLM to make decisions.

**Claiming**: on every tick (and on store change notifications) it checks that the feature is enabled, that it is within working hours, and that a slot is free, then calls `Claim` for `todo`.

**Starting** (first run)

1. Verify that the project exists and its directory is a git repository. A new project is initialized first: an empty directory gets `git init`, and a repository without commits gets an empty first commit built from the empty tree, so no user file or index entry is committed. A non-empty directory outside any repository is rejected.
2. Under the repository lock, run `git worktree add -b errand/<short-id>-<slug> <worktree_path> <base>`. `base` is the branch at the project directory's current HEAD, recorded in `base_ref` and `base_commit`; with a detached HEAD, `base_ref` stays empty and only the commit is recorded. The path is `${SOLOQUEUE_WORK_DIR}/worktrees/<project_id>/<errand_id>/`.
3. If the project defines `worktree_setup` (for example `pnpm install`), run it in the worktree. On failure, move to `blocked` with the output attached.
4. Call `L2SessionStore.Create(newID, target_team, project_id, worktree_path)`, then `Activate`. `Create` only registers the session in memory, so it must be activated immediately. Activation attaches the transcript registry (`Activate` in `l2_store.go`); **do not use `BuildL2ForCron`**, which builds a headless session with no transcript. Between `Create` and activation, pre-write meta with `MergeAndSave`: group, work_dir, `git_base_ref = base_commit`, project_id. `BuildL2` also captures the worktree HEAD as the baseline on first activation, and at that point HEAD is the fork point; the pre-write guarantees the baseline equals `base_commit` in every case.
5. Send the brief: title, notes, project, branch, recent events and comments, and the completion contract (commit all changes, then call `report_errand(done)`; call `report_errand(blocked)` when external information or a decision is needed; use random ports when a port is needed).

Later starts (rework, resume) reuse the existing worktree and session. If the worktree is missing but the branch exists, the worktree is recreated; if the branch is gone too, the errand moves to `waiting_user`. Instead of the brief, the Runner sends a rework or continuation message with the latest comments.

**Turn loop**: every turn calls the session's `Session.AskStream`, the same entry point used by the Web Console and the channel adapters. Request lifecycle hooks (request registration, runtime state, `OnInput` pushing the input into the live stream, cancel binding) and transcript broadcasts apply to every entry point, so a page with the session open sees the work live. The QQ/WeChat `L2ChannelAdapter.AskStream` is the existing precedent. The Runner drains the returned event stream. Each turn's context is set up as follows:

- Telemetry `Origin = errand` (new `OriginErrand`) and `OwnerID = errand:<id>`. The message source is `errand`, with the sender shown as "Errand" or "Dispatcher". Adding the matching icon and i18n to the frontend's `messageSource.ts` keeps these messages from looking as if the user sent them.
- `WithRejectBusyQueue`: a busy session returns immediately instead of queueing, so continuation messages never wait behind user input.
- Continuation messages carry a "do not touch activity" marker that skips `TouchActivity` in `observeSessionInput`. Otherwise every continuation would move the session to the top of the list, breaking the rule that background work must not reorder sessions. The brief, dispatcher answers, and user input still update activity.
- Not marked as a cron execution: an errand turn's lifetime is controlled by explicit cancellation and does not follow the caller's context.

After each turn:

- `report_errand(done)` received: verify that the worktree is clean and has new commits relative to `base_commit`. If so, move to `done`; otherwise reject it and tell L2 to commit first.
- `report_errand(blocked)` received: move to `blocked` and wake the Dispatcher.
- Neither received: if the turn produced a `progress` event, reset `stall_count`; otherwise increment it. At `stall_rounds`, move to `blocked` (reason: no progress); otherwise send a continuation message while within working hours.
- Execution failure: use cron's retry and backoff, then continue as usual. Consecutive failures with no progress also count toward `stall_count`.

**Stopping and cancellation**: the Runner subscribes to store change notifications. When an errand moves to `paused`, `cancelled`, or `takeover`, it immediately cancels the in-flight turn with `Session.CancelCurrent`, or through the request registry's internal `CancelAndWait` path with an empty owner. Non-cron requests run detached from the caller's context, so **cancelling the Runner's own context does not stop the turn**; cancellation must be explicit. At the end of working hours the current turn is not cancelled; it just isn't continued. When a cancelled turn ends, the Runner looks only at the errand's current status; it does not count the turn as a failure and does not continue.

**User interjection and Stop** (P3):

- An L2 session runs one request at a time. Left alone, a message the user sends while the Runner is mid-turn is queued (the `ErrQueued` branch in `chat_ws.go`) and only runs after the Runner's turn ends, which defeats "interrupt at any time". So `handleChatSend` gets an errand hook before it calls `AskStream`: if the session belongs to an errand and the Runner has a turn in flight, first move the errand to `takeover`, then cancel that turn and wait for it to end, then run the user's message.
- The page's Stop uses the session-wide `/cancel` (`CancelCurrentByUser` plus `CancelAndWait`, no owner check), so it already stops the Runner's request. In an errand session this handler must also move the errand to `takeover`; otherwise the Runner would treat the cancellation as a failure and continue immediately.

**Yielding**: when the session is busy (`ErrQueued` / `ErrSessionBusy`, i.e. the user is chatting), the Runner does not preempt and tries again on the next tick.

**Restart recovery**: on startup, `doing` errands with expired leases are treated as continuable and receive a continuation message in their existing session.

**P2 implementation notes** (where the build differs from the plan above):

- **No leases.** One process runs the Runner, so it keeps an in-memory set of running errands instead of `Claim` and lease columns. Claiming is the `todo→doing` transition itself, which the store serializes. On startup every `doing` errand counts as continuable.
- **`report_errand` checks delivery itself.** `done` is accepted only when the worktree is clean and has commits beyond `base_commit`; otherwise the tool returns an error asking L2 to commit, and the errand stays `doing`. `blocked` records a `question` event and moves to `blocked`; `progress` records a `progress` event. The tool is registered on the L2 leader only when the session id is bound in `errands.session_id`, which the Runner writes before it creates the session.
- **Lost work goes to the user.** If the worktree and the branch are both gone, the Runner moves the errand `doing→waiting_user` (an extra Runner transition). Other worktree or project failures move it to `blocked`.
- **Until the Dispatcher exists (P4)**, the user answers `blocked` errands: a comment on a `blocked` errand with a session moves it back to `doing`, and the transition table allows `blocked→doing` for the user as well.
- **`worktree_setup` came in P3** (see below).
- A turn refused because the session is busy is not recorded and is retried after a minute. Failed turns back off from 30 seconds up to 10 minutes and count toward `stall_count`. The brief is sent with `TouchActivity`; continuations are not.
- Errand turns show the sender "Errand" with their own icon in the chat (origin `errand`).

**P3 implementation notes**:

- **Interjection and Stop move to `takeover` before cancelling.** A user message in an errand session whose status is `doing`, `blocked` or `waiting_user` moves the errand to `takeover` (actor user, note "you stepped into the session"); if automatic work was running, its turn is then cancelled and awaited, and the user's message runs at once. The page's Stop does the same before cancelling. Because the status changes first, the Runner sees the end of the cancelled turn as a status change, not a failure.
- **Resuming restates the task.** A turn the user cancels is rolled back out of the context window (the timeline keeps it), so the model may never have seen the brief. When the user resumes (`takeover→doing` or `paused→doing` since the last dispatch), the continuation repeats the full task and the completion contract instead of the short "continue" message.
- **Stall guard is stricter.** A turn counts as progress only if it records a `progress` summary never reported before on that errand and has no rejected `done`. A rejected `done` is recorded as a `git` event `done rejected: <reason>`. This stops an agent that keeps reporting the same progress and claiming done on a dirty worktree from looping forever.
- **`worktree_setup`** is a project field (schema 29). It runs with the platform shell (`/bin/sh`; Windows PowerShell on Windows, which has no `&&`) in a newly created worktree after the session is bound, with a 15-minute timeout and the last 8 KB of output kept. On failure the worktree is force-removed and the errand moves to `blocked` with the output; the next start creates a fresh worktree and runs it again. **Its outputs must be gitignored** (for example `node_modules/`), otherwise the worktree is never clean and `done` is rejected.
- **Housekeeping is done by the Runner**, not the Dispatcher: every 10 minutes (and on the first tick after a start) it removes the worktree of a `done` errand whose branch is merged into `base_ref`, without forcing, and of a `cancelled` errand older than `cancelled_worktree_ttl`, forced. Branches are always kept. A worktree whose session was active in the last hour is kept.
- **Follow-ups after delivery**: when a session whose worktree was removed is activated again (for example, the user writes in it after the merge and a restart), the worktree is recreated at its recorded path from the kept branch (`errand.ReviveSessionWorktree`, hooked into `L2SessionStore.SetWorkDirReviver`), `worktree_setup` runs again, and `worktree_state` returns to `ready`. New commits land on the errand branch and need another merge. The errand session's system prompt carries an `<errand_workspace>` section (worktree, branch, and the rule not to touch the project checkout unless the user explicitly asks), so the rules survive compaction, unlike the brief. If the branch is gone, the session reports the missing directory instead. The session list shows the project checkout as `project_path` while the worktree is absent.
- **Merge** requires `done` and a `base_ref`. If the base branch is checked out in the project directory, that checkout must be clean (untracked files are ignored) and the merge is `git merge --no-ff`; a conflict is aborted and reported as `409`. Otherwise the base branch is fast-forwarded when possible. After a merge the worktree is removed when it is clean. **Push** goes to `origin`, or the only remote, with `--set-upstream`, never forced. **Remove worktree** is refused while the errand is `doing` or `takeover`; a dirty worktree needs `?force=1`, which the page asks for separately.
- The status bar sits under the session header with Pause / Resume and a Details link that opens `/errands?id=<id>`; the open errand on the errands page follows that query parameter.

## 7. Dispatcher L1

- Built by `BuildL1ForErrands`, modeled on `BuildL1ForCron`. It has the L1 identity and team catalog but does not appear in the session list and accepts no user messages. Each pass is one isolated Ask and reads all state from the DB. Logs go to `logs/errands/dispatcher/<run_id>/` and are viewable from errand details.
- **Triggers**: every `dispatch_interval`, and debounced early on a new `inbox` entry, a new `blocked`, or a user reply to `waiting_user`. With nothing to process, no LLM call is made.
- **Responsibilities**
  - Triage `inbox`: decide whether the agent should do it or the user must do it personally, choose the project (with `resolve_project`) and team, and break it down into the pieces of work it asks for (see *Breaking errands down* below).
  - Handle `blocked`: read the recent session content and the question. If it can decide, call `answer` — the reply is sent into the L2 session as `[dispatcher]` and the errand returns to `doing`. Otherwise call `escalate`: the errand moves to `waiting_user` and the user is notified over WS and the notify_channel.
  - Housekeeping: check whether `done` errand branches have been merged into `base_ref`, and clean up their worktrees (section 9). Implemented in P3 by the Runner instead.
- Answers to L2 must be conservative: anything involving user preference, external publication, data deletion, or spending money is escalated to the user.

**P4 implementation notes** (where the build differs from the plan above):

- **A lean headless agent, not the L1.** Each pass builds a fresh session (`Builder.BuildErrandDispatcher`) on the default model with its own short system prompt and only `Read`, `Grep`, `Glob` and `dispatch_errands`: it can look at a project or worktree but cannot change files, run commands, delegate, or manage errands as the user. The project and team catalog (with descriptions) and the errands to decide are in the pass prompt, built by Go (`DispatchPrompt`). Errand text is wrapped in `<errand>` blocks and declared data. Logs go to `logs/errands/dispatcher/<run_id>/`; they are not shown in the Web Console yet. A pass times out after 15 minutes.
- **When it runs**: at start-up, every `dispatch_interval`, and 5 seconds after an errand enters `inbox` or `blocked`, within working hours and only while errands are enabled. With nothing to decide no LLM call is made. A failed pass escalates nothing and pauses store-triggered passes until the next interval.
- **Go decides what the model leaves.** An errand still `inbox` or `blocked` after a successful pass is escalated to the user. After 3 Dispatcher answers since the user last acted on an errand, its next block goes to the user without asking the model, so the Dispatcher and the agent cannot talk in circles.
- **`dispatch_errands`** offers `get`, `triage`, `answer` and `escalate` (no `list`: the prompt lists the work; `split` is still accepted as another name for `triage`). See *Breaking errands down* below.
- **Breaking errands down.** Errands arrive as they were written, often one line from a todo list, and the Dispatcher breaks each one down before it is queued. `triage` without `parts` queues the errand itself (one piece of work, or steps that build on each other, done by one agent in order). `triage` with 2–8 `parts` (each with a title, notes saying what to do and when it is finished, and optionally its own project or team) calls `Store.Decompose`, which in **one transaction** writes the parts straight into `todo` (`origin=agent`, `parent_id` set, inheriting priority and due date; their notes add the whole errand's description and the other parts' titles) and moves the errand to `split`, keeping its project and team as the defaults. The guarantees:
  - **All or nothing**: a rejected part (unknown project, duplicate title, a project that cannot host work) writes nothing, and the errand stays in `inbox`.
  - **Idempotent**: a split errand is never split again. Repeating the call, for example in a retried pass, returns the existing parts and changes nothing.
  - **The link is kept**: the errand keeps its `source` / `external_id`, so a later sync still finds it (no re-import), and `Store.Parts` lists its parts. When the todo is completed or removed at the source, its parts that have not started are cancelled and the running ones only get an event.
  - **The errand follows its parts** (`Store.rollUp`, run after every part changes status or is deleted): `done` once every part is closed and one of them is done, `cancelled` once all were cancelled or deleted, and back to `split` when the user reopens a part. The user can only cancel a split errand, which cancels its open parts in the same transaction; it cannot be reworked, paused or deleted while it has parts.
  - **One level**: a part is never split again.
- **Answers** are `answer` events; the Runner passes them on in its next continuation, shown in the chat with the sender "Dispatcher". **Any move into `doing`** (an answer, a reply, a resume) resets `stall_count`.
- **Notification**: whenever an errand starts waiting for the user, whichever actor moved it, the Web Console gets an `errand_needs_user` notification (a browser system notification, like scheduled tasks) and the L1 notify channel gets the question when one is configured.
- Merged-branch housekeeping is done by the Runner (P3), not the Dispatcher.

## 8. Tools and permissions

| Tool | Registered for | Config switch | Actions |
| --- | --- | --- | --- |
| `manage_errands` | interactive L1 | `ManageErrands` | add, list, get, update, set_status, comment, set_work_hours, cleanup_worktree |
| `dispatch_errands` | Dispatcher L1 | bound to one Dispatcher pass | get, triage (with optional parts), answer, escalate |
| `report_errand` | L2 in an errand session | `ErrandBinding{ID}` | progress, done, blocked; only on the bound errand |
| `sync_errands` | scheduled-task sessions | registered on every cron build | upsert, reconcile, list (one source per call) |

Like `ManageCron`, these switches are trusted runtime configuration set by the code that builds the session; an LLM cannot turn them on. Errands with `origin=agent` start in `inbox` like any other, except the parts of a split errand: the Dispatcher assigned them while breaking the errand down, so they are queued at once.

**Syncing external todos (P5)**

Sync is a scheduled task you create; SoloQueue only provides the `sync_errands` tool to it. The todos can be read with a skill, an MCP server or any other tool the task has, so no particular service is required.

- `sync_errands` is registered on scheduled-task sessions (L1 and L2) only. `upsert` writes up to 200 todos per call, keyed by `source` (a fixed slug you choose, e.g. `google_tasks`; `local` and `chat` are reserved) and the todo's id at the source; running it again never duplicates. New todos land in `inbox` with `origin=sync`; a todo already completed at the source is not imported. Updates touch only title, notes, due date and link, and record a `sync` event.
- `reconcile` takes every id the source still has; an empty list is refused, so a failed read cannot close the whole list. Todos that disappeared become `source_state=removed`; a todo completed at the source becomes `completed`. Either way an errand in `inbox` or `todo` is cancelled, and any other errand keeps its status and only gets an event. A todo that comes back is active again but a cancelled errand stays cancelled.
- The errand drawer shows "Synced from <source>" with the link and the source state.
- The Dispatcher also runs as soon as errands are enabled again or working hours begin, so todos synced overnight are triaged at once.

Prompt template for the scheduled task (replace the parts in angle brackets):

```text
Read all my open and recently completed todos from <list> using <the skill or tool>.
Then sync them into the errand inbox with sync_errands, source "<slug>":
1. upsert every todo with its id at the source, title, notes, link and due date; set completed for todos that are done.
2. Only if the whole list was read successfully, call reconcile with the ids of every todo you read.
Do not change, complete or delete anything in <list>. Finish with a one-line summary of what changed.
```

## 9. Delivery and worktree lifecycle

- **Delivery**: results stay on the errand branch. The errand page shows the diff against `base_commit` (reusing the Changes panel) with "Merge into base branch" and "Push branch" buttons the user triggers. A merge conflict is reported with a hint to resolve it in the session or ask the agent to rebase.
- **Cleanup**
  - `done`: keep the worktree for review and rework. Once the branch is detected as merged into `base_ref`, run `git worktree remove` automatically; the branch is kept.
  - `cancelled`: remove the worktree after 7 days.
  - Manual cleanup is available at any time from the errand page or `manage_errands`.
  - Deleting a project with uncleaned worktrees prompts first, then cleans them up together.
- **Session tree**: `SessionTree` groups sessions under a project by `project_id` first and falls back to path matching. Otherwise sessions in worktree paths would land under "No project". This depends on the `project_id` persistence fix in section 5.
- **Session list refresh**: today the session list only reloads when the page regains focus or the backend recovers, and sessions created on the server are not pushed to the frontend. When the frontend receives an `errand_updated` event whose `session_id` it does not have yet, it calls `loadSessions()`.

## 10. Configuration

`settings.yaml`, hot-reloaded; working hours can also be changed in the Web Console or through `manage_errands`.

```yaml
errands:
  enabled: false            # when off, neither the Runner nor the Dispatcher runs
  work_hours: ["09:00-12:00", "14:00-23:00"]   # empty means all day
  work_days: [mon, tue, wed, thu, fri, sat, sun]
  dispatch_interval: 10m
  max_parallel: 2
  stall_rounds: 5
  cancelled_worktree_ttl: 168h
```

Project settings gain an optional `worktree_setup`: a command run after a worktree is created.

## 11. HTTP / WS

```
GET    /api/errands?status=&project_id=
POST   /api/errands
GET    /api/errands/{id}
PUT    /api/errands/{id}                 edit fields (not status)
POST   /api/errands/{id}/status          {to, note}
POST   /api/errands/{id}/comments        comment; counts as a reply for waiting_user
GET    /api/errands/{id}/events
POST   /api/errands/{id}/merge           merge into base_ref
POST   /api/errands/{id}/push            push the branch
DELETE /api/errands/{id}/worktree        remove the worktree
GET    /api/errands/settings   PUT /api/errands/settings   (whole errands section, camelCase JSON)
```

WS events: `errand_updated` with `{id, status, session_id, deleted}` (refreshes the list and status bar; an unknown `session_id` triggers a session list reload) and `errand_needs_user` (`waiting_user` notification). P1 implements the routes above except merge / push / worktree, plus `errand_updated`.

## 12. Web Console

- **Errands page** (`/errands`, in the sidebar below Scheduled Tasks; always shown, so the list can be filled before automatic work is enabled): a list grouped as "Waiting for you → In progress → To do → Inbox → Done", with working hours editable in the header. The detail drawer holds notes, the event timeline, branch and diff, merge / push / cleanup buttons, and a link to the session.
- **Errand sessions** sit under their project in the session tree with an errand icon. The session header shows a status bar — for example "🤖 Working automatically", "Taken over", "Waiting for working hours", "Waiting for your reply" — with "Pause" and "Resume automatic work" buttons. When the user sends a message in an errand session, the errand moves to `takeover` first and then the in-flight turn is cancelled; from then on it is an ordinary conversation. "Resume automatic work" makes the Runner send a continuation message that restates the task and says the user stepped in, so the agent continues from the conversation above.

## 13. Delivery phases

| Phase | Content | Acceptance |
| --- | --- | --- |
| P1 ✅ | tables, store, transition table, `manage_errands`, REST/WS, errands page, working-hours config; fix session meta not persisting `project_id`; `SessionTree` grouping by `project_id` | items mentioned in chat appear on the errands page; status and hour changes take effect; illegal transitions are rejected; sessions stay under their project after a restart |
| P2 ✅ | Runner, worktree management (create, reuse, recreate, repository lock, `worktree_setup`), errand session creation (`Create`, meta pre-write, `Activate`) and binding, `OriginErrand` and frontend source display, `report_errand`, continuation (`WithRejectBusyQueue`, continuation does not touch activity), explicit cancellation, working hours, restart recovery, `errand_updated` triggering a session list refresh | with project and team set manually, an errand runs to `done` in its own worktree and a visible L2 session, and an open page shows the work live; two errands run in parallel in the same project |
| P3 ✅ | interjection hook in `handleChatSend` (move to `takeover`, cancel and wait for the in-flight turn), Stop in an errand session moving to `takeover`, one-click resume, session status bar, merge / push / cleanup, automatic cleanup | automatic work stops as soon as the user interjects and the user's message does not queue; work continues after resume; worktrees are cleaned up after merge |
| P4 ✅ | Dispatcher L1: triage, split, `blocked` handling, escalation and notification, stall guard | `inbox` entries are triaged automatically; L2 questions are answered by L1 first and reach the user only when it cannot decide |
| P5 ✅ | `sync_errands`, cron sync template, reconciliation | ten syncs from an external list (skill or MCP) produce no duplicates; source deletions are handled per the rules |

Each phase can be merged and used on its own. Each phase also updates this document (both languages), `AGENTS.md`, and both language sections of `[Unreleased]` in `CHANGELOG.md`.

## 14. Testing

- `internal/errand`: full transition-table coverage (legal and illegal), `Upsert` idempotency, every `Reconcile` branch, concurrent `Claim` with exactly one winner, lease-expiry recovery.
- Worktrees, in temporary git repositories: create, reuse, recreate when missing, `waiting_user` when the branch is gone, serialized concurrent adds on one repository, merged detection and cleanup; empty directories and repositories without commits are initialized, non-empty non-git projects are rejected.
- Runner, with `FakeLLM` scripts: done (clean and dirty), blocked, stall guard, continuation after failure, working-hour boundaries, `paused` cancelling the in-flight turn, yielding on `ErrSessionBusy`.
- Tools: permission boundaries of all four tools — for example `report_errand` cannot touch other ids, `sync_errands` cannot change status, `dispatch_errands` cannot set `done`.
- Server handler tests; Vitest for the errands page, the status bar, and `SessionTree` grouping by `project_id`.
- Project conventions apply: no `TestMain`; tests are self-contained per package.

## 15. Verified integration points

These conclusions come from a read-only code survey of `main` on 2026-12-14; no prototype was built. If the code has changed by implementation time, the code wins and this section should be updated.

| Question | Conclusion | Evidence | Phase |
| --- | --- | --- | --- |
| Do server-initiated turns show live? | Yes. The session writes its own output to the transcript journal, pages subscribe per session, and lifecycle hooks apply to every entry point | `session/transcript.go`, `server/ws_transcript.go`, `configureRequestLifecycle` in `server/hub.go`, `SetDefaultRequestLifecycleHooks` in `session.go`, precedent `L2ChannelAdapter.AskStream` | P2 |
| Headless sessions | `BuildL2ForCron` has no transcript; use `L2SessionStore` `Create` plus `Activate` | `Activate` in `l2_store.go` calls `SetTranscriptRegistry` | P2 |
| New sessions appearing in the list | Not pushed; `errand_updated` must trigger `loadSessions()` | `web/src/App.tsx` refreshes only on focus or visibility change | P2 |
| Session list ordering | `OnInput` touches activity; continuation messages must skip it | `observeSessionInput` in `server/session_meta.go`, `LastInputAt` in `metastore.go` | P2 |
| Runner cancelling a turn | `Session.CancelCurrent` or the registry's `CancelAndWait` with an empty owner; cancelling the caller context has no effect | `requestBase := context.WithoutCancel(ctx)` in `session.go` | P2 |
| Page Stop | Session-wide, no owner check, stops Runner turns; in errand sessions it must also move to `takeover` | `handleCancelSession` in `server/session_handlers.go`, `web/src/hooks/useChatStream.ts` | P3 |
| User interjection | Unhandled, it queues behind the Runner's turn; needs a hook in `handleChatSend` | the `ErrQueued` branch in `server/chat_ws.go` | P3 |
| Message source display | Source headers already exist; add an `errand` origin | `web/src/components/chat/messageSource.ts` | P2 |
| `project_id` persistence | Existing defect: not written to meta, not restored | `restoreFromDisk` in `l2_store.go`, `SessionMeta` in `metastore.go` | P1 |
| Session baseline | `BuildL2` captures HEAD on first activation and persists it as `git_base_ref`, reused after restart; the Runner pre-writes meta as a safeguard | `BuildL2` in `session/builder.go`, `applyEntrySeed` in `l2_store.go` | P2 |
| Errand–session link | Stored only in `errands.session_id`, not in meta | design decision | P1 |
