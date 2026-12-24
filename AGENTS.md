# AGENTS.md

Tactical guidance for AI coding agents working in this repository.

> For detailed architecture docs, browse [docs/](docs/architecture.md) (Chinese: `docs/zh/`).

## Build

### Frontend build approvals

The Web Console and Status UI declare pnpm's `allowBuilds.esbuild: true` in
their local `pnpm-workspace.yaml` files. No interactive approval step is
required before running the Makefile targets.

### Linux / macOS (make)

```bash
make build            # Build both browser UIs and Go binary
make build-web        # Build the full Web Console
make build-status     # Build the read-only Status UI
make build-assets     # Build both browser UIs
make build-go         # Build Go binary only (assumes assets already exist)
make start            # Start backend and both browser UIs on one port
make clean            # Remove all build artifacts
```

The Go binary embeds only the independent Web Console and Status UI bundles. Skills are installed into `${SOLOQUEUE_WORK_DIR:-$HOME/.soloqueue}/skills/` and are never bundled into the binary. Always run `make build-assets` (or `make build`) before a production build.

### Cross-platform / CI

- `scripts/build-windows.ps1` — Windows build (pnpm install/test/build for both UIs, then Go).
- `make docker-build` — container image from `deploy/docker/Dockerfile` (`IMAGE ?= soloqueue:local`).
- CI (`.github/workflows/{onnx,windows,release}.yml`) gates on `go test ./...`, `pnpm --dir web lint`, and `python3 -m unittest discover -s .github/scripts -p 'test_*.py' -v` for the release/ONNX helper scripts. CI pins pnpm via `npm install --global pnpm@12.16.1`.
- Releases: pushing a `vX.Y.Z[-pre]` tag runs `release.yml`; a tag with `-` publishes a pre-release. Before tagging, rename `## [Unreleased]` in `CHANGELOG.md` to `## [X.Y.Z] - YYYY-MM-DD` (English and Chinese sections) and let `windows.yml` finish green on that commit. Check locally with `python3 .github/scripts/release.py notes X.Y.Z`; the `prepare` job runs the same check and stops the release before anything is built or pushed.

## Testing

### Go tests

```bash
go test ./...                          # all packages
go test ./internal/memory/timeline/...              # single package
go test -run TestReplayInto ./internal/memory/timeline/...  # single test
```

`internal/assets/dist` is gitignored but required by `//go:embed all:dist` (`internal/assets/embed.go`). In a fresh clone, run `make build-assets` once before `go build ./...` or `go test ./...`.

Optional local tooling: `rtk go test ./...` gives compact output (hides pass lines, shows only failures).

### Frontend lint & tests

```bash
cd web && pnpm lint                # ESLint
cd web && pnpm test                # Vitest
cd web && pnpm test:watch          # Vitest watch mode
cd web && pnpm format              # Prettier
```

The status-ui has no lint script configured.
No Go linter (golangci-lint, go vet) is wired into the Makefile.

## Running locally

```bash
go run ./cmd/soloqueue serve --port 8765    # backend + Status UI

# Full Web Console (separate terminal):
cd web && pnpm install && pnpm dev

# Read-only Status UI (separate terminal):
cd status-ui && pnpm install && pnpm dev
```

Open the Web Console Vite dev server at `http://localhost:5173`; it proxies `/api` and `/ws` to the backend.

**Test setup**: Vitest uses `@` alias → `src/`, jsdom environment, setup file at `src/test-setup.ts`, test files match `src/**/*.test.{ts,tsx}`.

## Go module & binary

`github.com/xiaobaitu/soloqueue`. The Go version is pinned by `go.mod` (`go 1.27.3`); CI reads it via `go-version-file: go.mod`.

`soloqueue start` is the combined browser mode. `serve` defaults to port 57647 and `web` to 57648. All bind `127.0.0.1` by default.
Other subcommands: `version`.
`serve` flags: `--host`, `--port` / `-p`, and `--verbose` / `-v` (logs to stderr).

## Config & data

- Work directory: `${SOLOQUEUE_WORK_DIR:-$HOME/.soloqueue}/` (`config.DefaultWorkDir()`)
- Agent templates: `~/.soloqueue/agents/*.md` (YAML frontmatter + markdown; hot-reload via fsnotify)
- Config: `~/.soloqueue/settings.yaml` (YAML; hot-reload via fsnotify)
- MCP servers: `~/.soloqueue/mcp.json` (hot-reload)
- Learned rules: `~/.soloqueue/persona/global/learned.md` — standing user instructions the L1 maintains with `ManageRule` (one rule per line, `<!-- id:rN src:user|assistant YYYY-MM-DD -->` metadata, snapshots in `persona/global/.history/`). A change must quote the user's latest direct message (`internal/session/user_quote.go`); `rules.md` stays user-written
- Skills: `${SOLOQUEUE_WORK_DIR:-$HOME/.soloqueue}/skills/<skill>/SKILL.md` (global definitions installed and hot-reloaded on skill-directory/entrypoint changes; lifecycle managed by `clawhub`); project-compatible Skills may also come from `<project>/.claude/skills/` when an Agent is created
- Timeline JSONL: `~/.soloqueue/logs/timelines/`
- Task level persistence: `logs/timelines/l2-<id>/level` — stores last routing level so restarted sessions preserve task context (prevents "这个功能做完了吗" being misclassified as L0)
- Shared SQLite: `~/.soloqueue/soloqueue.db`
- Errands: tables `errands` / `errand_events` in the shared SQLite; `errands` section of `settings.yaml` (enabled, work hours/days, dispatch interval, parallelism). Every status change goes through `errand.CanTransition`. When `errands.enabled` is on, the Runner (`internal/errand/runner.go`, started by `serve`) works each `doing` errand in its own git worktree under `${SOLOQUEUE_WORK_DIR}/worktrees/<project_id>/<errand_id>/` and its own L2 session (through `session.ErrandHost`); L2 reports back with `report_errand`, registered only on sessions bound in `errands.session_id`. A user message or Stop in an errand session moves it to `takeover` before cancelling the Runner's turn (`interjectErrand` / `takeOverErrand` in `internal/server/errand_handlers.go`). Merge / push / worktree removal are `POST /api/errands/{id}/merge`, `POST .../push`, `DELETE .../worktree` (`internal/errand/delivery.go`); the Runner removes merged and expired-cancelled worktrees every 10 minutes. Projects have an optional `worktree_setup` command (schema 29) whose outputs must be gitignored. The Dispatcher (`internal/errand/dispatcher.go`, started by `serve`) triages `inbox` and answers or escalates `blocked` errands in a headless session per pass (`session.BuildErrandDispatcher`: read-only tools plus `dispatch_errands`; logs in `logs/errands/dispatcher/<run_id>/`); it notifies the user whenever an errand enters `waiting_user`. Scheduled-task sessions get `sync_errands` (`Store.Upsert` / `Reconcile` in `internal/errand/sync.go`) to import external todos keyed by source and external id; see [docs/errands.md](docs/errands.md)
- Local harnesses: a leader template's `harness: {id: claude|codex|pi|opencode|agy|codebuddy, model, effort, cross_team}` makes the L2's chats, errands and delegated tasks run on that local CLI (`internal/harness`, native drivers on the shared `wire` package plus the experimental generic ACP driver in `internal/harness/acp`; behaviour every driver must have is tested in `drivers/drivers_test.go` against the fake CLIs in `harnesstest/`; sessions are bound in `internal/session/harness.go`, delegated tasks get one external session each in `internal/agent/harness_task.go`; executable path in `settings.yaml` under `harnesses.<id>.path`, and additional experimental ACP CLIs under `harnesses.<id>` with `type: acp` and `command`; status, version and models through `Driver.Check` at `/api/harnesses`). The engine is pinned in the session's `meta.json` at creation. SoloQueue tools (`report_errand`, `Preview`, memory, and `delegate` to other teams but never to its own members; `cross_team: false` hides the team and all other teams from each other, see `VisibleLeaderTargets`) reach the CLI through `internal/harness/mcpbridge` and only work during a running turn. Cron runs still use the native loop; see [docs/design/local-l2-harness.md](docs/design/local-l2-harness.md)
- Previews: `p-<id>.<any domain>` hostnames are proxied to local ports by `internal/preview` (`Mux.ServeHTTP` routes them before chi; only the leftmost label is read). Agents start dev servers with the `Preview` tool (not in cron runs; `$PORT` exported, own process group, logs in `logs/previews/`); manual port mappings live in table `previews` (schema 30). Previews never stop on their own: only an explicit stop, removal of their errand worktree (`Worktrees.SetBeforeRemove`) or SoloQueue exit ends them; see [docs/preview.md](docs/preview.md)
- Config loading order (low→high priority): compiled defaults → `settings.yaml`
- Ignored by git: `.soloqueue/`, `.codebuddy/`, `.envsoloqueue`, `logs/`

## Architecture

> **See also**: [docs/architecture.md](docs/architecture.md) for the full system architecture overview.

### CodeGraph (code intelligence)

This repo is indexed by CodeGraph (`.codegraph/` exists). Use before grep/read:

```bash
codegraph explore "<symbol names or question>"
```

Returns verbatim source of relevant symbols plus call paths in one call. Covers dynamic dispatch (callbacks, React re-render, JSX children) that grep can't follow.

### Task routing (`internal/router/` & `internal/tasktype/`)

The router classifies each user prompt by work nature (not difficulty) purely as a label — the task type is shown in the UI, written to usage metrics, and kept for follow-up continuity, but it never selects a model. One configured model (`model_routes.default`, with an optional `default_effort`) serves every turn; work nobody waits on (persona reflection, conversation summaries, the profile helper) uses the optional `model_routes.background` model, which defaults to the same model with thinking off:

| TaskType | Use case |
| -------- | -------- |
| `general` | Conversation, writing, translation, summarizing |
| `engineering` | Code, debugging, testing, API, deployment |
| `research` | Web search, documentation lookup, current info |

The classifier uses Local FastTrack rules (code blocks, tracebacks, commands) first. After that, `classifier.engine` picks the engine: `llm` (default) calls the configured classifier model, `laya` runs the local ONNX decision model and never calls the LLM — a failure degrades to the previous/default fallback. `priorLevel` preserves session context for follow-up prompts.

The local engine downloads a pinned 1.3GB checkpoint into `models/laya/laya-multilingual-fp32/` and provisions ONNX Runtime 1.30.0. It runs an isolated internal mode of the main Go executable. Disabling it parks that process for 60s so toggling does not reload the model. `make build` and `make build-go` require cgo and include local inference. Status and actions are exposed at `/api/config/classifier/{status,actions}`.

### Thinking effort

A model declares which reasoning efforts it supports (`thinking.reasoning_efforts`, closed vocabulary `off|low|medium|high|xhigh|max`, order preserved for rendering); the session selects at most one (`/model provider:model xhigh`, or the Web Console). An empty set means the model never thinks. `off` is a declaration that the provider accepts disabling thinking, which is not universal — a model that omits it always thinks, and the session picker then offers no way to silence it. No selection means no `reasoning_effort` is sent, so the provider decides; selecting `off` sends a disabled thinking mode with no effort. The legacy single-value `thinking.reasoning_effort` is read only for migration — a non-empty value expands to the intensity vocabulary (never `off`) on load and the key is cleared on save (`normalizeThinking` in `internal/config/service.go`).

### Dependency container (`internal/runtime/`)

`Stack` is built once at startup and holds all shared dependencies (LLM client, tools config, agent registry, skill registry, MCP managers, tokenizer, compactor, shared SQLite DB). Hot-reload replaces the LLM client and tools config via `sync.RWMutex`.

### Directory layout

```
cmd/soloqueue/          cobra entrypoint (main.go + cli/)
internal/agent/         actor-model agent (LLM + tool loop + mailbox)
internal/agenttools/    agent tools subsystem (native tools, mcp, lsp, skill)
internal/agenttools/mcp MCP server manager + config (includes lsp subpackage)
internal/agenttools/skill Claude Code-compatible skill system
internal/agenttools/tools native tool implementations + tool execution engine
internal/channel/       shared channel contracts plus QQ and WeChat implementations
internal/config/        hot-reload config (YAML schema + settings)
internal/cron/          cron-based scheduled task execution
internal/errand/        errands (差事): store, transition table, project/team directory, Runner, worktrees (docs/errands.md)
internal/harness/       local coding CLIs as L2 engines: process control, pool, Claude Code / Codex / Pi drivers, ACP driver (OpenCode, Antigravity CLI, CodeBuddy Code), MCP tool bridge
internal/iface/         shared interfaces (breaks agent↔tools cycle)
internal/infra/         technical infrastructure (db, logger, telemetry, workdir)
internal/infra/db/      SQLite wrapper + schema migrations
internal/infra/logger/  structured logging + rotating file writer
internal/infra/telemetry LLM token usage tracking (wraps LLMClient)
internal/infra/workdir/ work directory helper
internal/llm/           provider-agnostic LLM protocol + DeepSeek transport
internal/memory/        memory & context subsystem (ctxwin, conversation, engine, timeline)
internal/memory/conversation/ short-term memory: LLM-driven conversation summaries
internal/memory/ctxwin/       context window (tiktoken, dual-waterline compaction)
internal/memory/engine/       long-term memory: BM25 (FTS5) + KG + optional vector
internal/memory/timeline/     append-only JSONL event sourcing
internal/preview/       p-<id> hostname → local port proxy, managed dev server processes (docs/preview.md)
internal/prompt/        prompt assembly, templates, team management
internal/router/        task classification & model routing (TaskType: general/engineering/research)
internal/router/laya/   local ONNX decision engine (classifier.engine: laya) + manager lifecycle
internal/infra/onnxruntime/ pinned ONNX Runtime provisioning (1.24.2 embedding, 1.30.0 decide) from pinned NuGet packages; the GitHub release assets have returned 404 since 2026-11-17, so do not reintroduce those URLs
internal/runtime/       shared dependency container (Stack, built once)
internal/server/        REST + WebSocket HTTP router (chi/v5)
internal/session/       session manager (single active, inFlight atomic CAS)
internal/slashcmd/      single slash command registry, per-channel enable table, /cancel (docs/slash-commands.md)
internal/team/          auto-reload for LLM-written agent/group files
internal/team/store/    filesystem-backed team & agent persistence
internal/infra/localonnx/ Go ONNX inference for embedding and local classification
internal/infra/tokenizer/ Go tokenizer used by both local models
web/                    Full browser Web Console (React 19 + TypeScript + Vite + TailwindCSS v4 + Zustand)
status-ui/              Independent read-only backend status page
deploy/docker/          container image build (make docker-build)
```

### Branch boundary

`main` excludes simulation and is being prepared for a stable release; no stable release is implied by this extraction. `experimental/simulation` preserves the full pre-extraction implementation from `6efd796`. Historical simulation database files are retained but are not opened or initialized by `main`; do not delete them as part of extraction. Use a separate `SOLOQUEUE_WORK_DIR` when experimenting on the preserved branch so settings rewrites do not affect the work directory used by `main`. See [README.md](README.md#branch-boundary).

### Memory engine (`internal/memory/engine/`)

Config-driven hybrid search: BM25 (SQLite FTS5) + Knowledge Graph (in-process, pure Go) + optional vector (OpenAI embeddings).

- Config: `[embedding] provider = "none"` (default, zero deps) or `"openai"` (remote).
- `Engine` is the single entry point, constructed in `runtime.buildMemoryEngine()`, shared via `Stack.MemoryEngine`.
- Embedder is injected — returns `nil` for `"none"`. All code paths check `nil` before using.
- Vector search is optional — `VectorSearcher.Enabled()` returns false when embedder or vecStore is nil.
- RRF fusion (k=60) deduplicates by `content_hash`; same memory found by multiple pipelines gets a combined score.
- Salience uses Ebbinghaus decay computed at query-time — no background job needed.

### Short-term memory (`internal/memory/conversation/`)

LLM-driven conversation summaries triggered on context window compaction. `Manager` coordinates summarization and persistence to daily `.md` files under the work directory. Shared via `Stack.MemoryManager`.

## Critical invariants

1. **System prompts must NOT be written to timeline.** The session builder pushes them with `replayMode=true`.
2. **`filterCompletePairs`** removes orphaned tool_calls from LLM payloads to prevent HTTP 400 errors.
3. **`inFlight atomic.Int32` CAS lock** in Session ensures only one concurrent Ask per session. Returns `ErrSessionBusy`.
4. **`runJob` goroutine catches panics** via `defer/recover`. Agent's `RunCommand` with `Cancel` not nil must use `exec.CommandContext`.
5. **HTTP boundary** — production commands bind only to `127.0.0.1`; external authentication, TLS, CORS, and public access belong to a user-managed ingress.
6. **Preview hosts never reach the console.** Any `p-*` Host is answered by `internal/preview`, registered or not; the console rejects state-changing requests from other origins (`sameOriginWriteGuard`) because previews share its site and login cookie.

## Key patterns

- **Functional options**: `WithTools`, `WithMailboxCap`, `WithSkills`, `WithTableName`, etc.
- **Logger categories**: `logger.CatApp`, `logger.CatActor`, `logger.CatMessages`, `logger.CatConfig`, `logger.CatTool`, `logger.CatLLM`, `logger.CatMCP`.
- **Config hot-reload**: callers read latest via `cfg.Get()`; fsnotify under the hood.
- **Agent state machine**: `Idle → Processing → (Idle | Stopping → Stopped)`.
- **FakeLLM** (`internal/agent/agenttest/fakellm.go`): scripted LLM stub for testing — use instead of mocking across packages.
- **RunCommand**: `run_command.go` executes `/bin/sh -c` and uses process-group cancellation on supported Unix-like platforms.
- **Environment info in prompts**: `internal/prompt/environment.go` injects `<environment>` into system prompts with OS, arch, shell, working directory, explore directory.
- **Slash commands** are registered only in `internal/slashcmd`; ingresses call `slashcmd.Handle` and never parse commands. `Session.AskStream` does not parse prompt text — clear/compact run only when the ingress marks the context with `session.WithControl`. Per-channel availability lives in `internal/slashcmd/policy.go` (absent = enabled). See [docs/slash-commands.md](docs/slash-commands.md).
- **QQ returns `expires_in` as a string** — do not parse as integer.
- **Test conventions**: no `TestMain` or shared fixtures. Self-contained per package.
- **Package manager**: `pnpm` (NOT npm). Lockfiles are per package: `web/pnpm-lock.yaml`, `status-ui/pnpm-lock.yaml` (no root lockfile).
- **Frontend**: State management via Zustand stores (`web/src/stores/`). Real-time updates via WebSocket. `@/` path alias maps to `src/`.
- **TelemetryClient** (`internal/infra/telemetry/`): wraps `agent.LLMClient` to log token usage to SQLite on every Chat/ChatStream call.

## Known discrepancies

- The full browser console lives in `web/`; the independent status page lives in `status-ui/`.

## Cron notification limitations

Cron task results are delivered through the configured notification channel. WeChat
uses the current enabled account's saved authentication credential and a previously
saved recipient route, including the conversation context token.

Delivery is per-task opt-in: `scheduled_tasks.notify` gates channel delivery (text
and media) in `deliverL1ResultViaChannel` / `deliverL2ResultViaChannel`. On create
an absent value becomes `cron.DefaultNotify` (one-time on, recurring off); updates
keep it when absent. Tasks that existed before schema 32 were set to notify. Web
Console toasts (`OnTaskStart` / `OnTaskComplete`) ignore it.

1. **Requires agent config**: Set `notify_channel` to the desired channel in the
   agent template or `~/.soloqueue/persona/roles/channels.yaml` for L1. The selected
   WeChat account must match the session binding and allow the recipient.

2. **Requires an established recipient route**: A valid, allowed user message must
   establish the WeChat route at least once. When the route and account credentials
   are saved, notifications can be attempted after restart without another message.
   L2 notification routes are restored by agent group.

3. **Credentials and context can expire**: Saved authentication does not guarantee
   that WeChat will accept an old conversation context. Check account credentials
   or send a new WeChat message when the reported failure requires it.

4. **Acceptance is not guaranteed delivery**: Missing routes, rejected requests and
   network failures are diagnosed in the logs. Notification failure does not change
   the task execution result; check the Web UI for that result. An accepted API
   request does not prove user receipt, and a network timeout leaves acceptance
   unknown. Notifications are not automatically retried.
