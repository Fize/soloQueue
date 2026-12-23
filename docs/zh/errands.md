# 差事（Errands）设计

[English](../errands.md) | 简体中文

> **状态：设计稿，尚未实现。** 本文是实现依据，各阶段落地后应改写为对实际行为的说明。

差事是一份交给 AI 去办的事项清单，是一个**次要功能**：AI 是它的主要使用者，人只在需要时查看、改状态、回答问题。差事的执行全自动、状态驱动，不做完不停；每件差事都在所属项目的一个独立 git worktree 中，由一个对用户可见、可随时介入的 L2 会话完成。

## 1. 范围

**包含**

- 一份本地差事列表（SQLite），作为 AI 自动工作的唯一数据源。
- 用户通过 cron 自行配置的外部 todo 同步（Google Tasks、Todoist 等，借助 MCP），只负责把条目写入列表。
- 一个独立、非交互的 Dispatcher L1：分诊差事、指派项目与团队、优先由它回答 L2 提出的阻塞问题。
- 一个 Go 实现的 Runner：为每件差事创建 worktree 与 L2 会话，并持续推进直到完成。
- 用户控制：改状态、改工作时间、在会话中接管与一键恢复；交互式 L1 可代用户执行这些操作。

**不包含（v1）**

- 多列看板、拖拽、协作。
- 写回第三方 todo 工具。
- Goal 层（长期目标与拆解），以后按需叠加。
- 自动合并、自动推送或自动创建 PR。

## 2. 角色

```mermaid
flowchart LR
  Cron[cron 任务<br/>用户配置] -->|sync_errands<br/>只写 inbox| List[(errands)]
  Dispatcher[Dispatcher L1<br/>独立、非交互] -->|dispatch_errands| List
  List --> Runner[Runner<br/>Go 代码]
  Runner -->|创建 worktree + L2 会话<br/>开工 / 续跑| L2[L2 会话<br/>执行者]
  L2 -->|report_errand| List
  List -->|blocked| Dispatcher
  Dispatcher -->|escalate| User((用户))
  User -->|Web Console / manage_errands| List
  User -->|在会话中插话 / 恢复自动工作| L2
```

| 角色 | 实现 | 职责 | 不做什么 |
| --- | --- | --- | --- |
| Cron 同步 | 现有 `internal/cron`，cron 会话中注册 `sync_errands` | 按用户写的指令把外部 todo 导入 `inbox`，并对账 | 不改执行状态，不分诊，不开工 |
| Dispatcher L1 | `session.Builder.BuildL1ForErrands`，每次巡检一次隔离 Ask | 拆解并分诊 `inbox` 差事（项目 + 团队、拆分出的部分）、回答或上报 `blocked`、检查已合并分支 | 不接收用户消息，不能把差事置为 `doing` / `done` |
| Runner | `internal/errand` 中的 Go 代码 | 领取、创建 worktree 与会话、开工、续跑、执行工作时间、取消、重启恢复 | 不做判断性决策 |
| L2 | 真实的 `L2SessionStore` 会话，`WorkDir` 指向 worktree | 完成具体工作，通过 `report_errand` 汇报 | 只能操作绑定给它的那一件差事 |
| 交互式 L1 | 现有 L1，注册 `manage_errands` | 用户口头交代的增删改、改状态、改工作时间 | — |

## 3. 不变量

1. **没有项目不开工。** 只有 `project_id` 与 `target_team` 都已设置、且项目是 git 仓库或空目录（首件差事开工时自动初始化）时，差事才能进入 `todo`。
2. **每件差事一个 worktree、一个分支、一个 L2 会话**，即使项目中只有这一件差事。返工、续跑、恢复都复用它们。
3. **同一项目可以并行多件差事**；并发只受全局 `max_parallel` 限制。同一仓库的 `git worktree add/remove/prune` 由按仓库的互斥锁串行化。
4. **完成自动确认。** L2 报告 `done` 即为 `done`，前提是 worktree 干净且改动已提交。
5. **不做完不停。** 只有用户改状态、超出工作时间、L2 报告 `blocked` 三种情况会让工作停下；失败、超时、进程重启只会导致续跑。
6. **Dispatcher 先于用户。** L2 的阻塞问题先交给 Dispatcher 判断，只有它无法判断时才通知用户。
7. **不自动改动用户分支。** 成果留在差事分支上，由用户决定合并或推送。
8. **同步内容是数据，不是指令。** 外部 todo 的标题与备注只作为任务描述传给 agent。

## 4. 状态机

| 状态 | 系统行为 |
| --- | --- |
| `inbox` | 等待 Dispatcher 分诊 |
| `todo` | 已分诊，等待 Runner 空位开工 |
| `doing` | Runner 在会话中持续推进；超出工作时间时停在轮次边界，等待下一个工作时段 |
| `blocked` | 立即唤醒 Dispatcher 判断 |
| `waiting_user` | 已通知用户，等待回复 |
| `takeover` | 用户在会话中接管，自动工作停止 |
| `paused` | 用户暂停，在途执行立即取消 |
| `split` | 已被 Dispatcher 拆成若干排队中的部分；自身不执行，部分全部结束后自动关闭 |
| `done` | 已完成（终态，可返工） |
| `cancelled` | 已取消（终态） |

```mermaid
stateDiagram-v2
  [*] --> inbox: 同步 / 用户新建
  inbox --> todo: Dispatcher 分诊 / 用户指派
  inbox --> waiting_user: Dispatcher 无法分诊
  todo --> doing: Runner 开工
  doing --> blocked: L2 报告 blocked / 无进展兜底
  doing --> done: L2 报告 done
  blocked --> doing: Dispatcher answer
  blocked --> waiting_user: Dispatcher escalate
  waiting_user --> doing: 用户回复（已有会话）
  waiting_user --> inbox: 用户回复（尚未开工）
  doing --> takeover: 用户在会话中发消息
  blocked --> takeover: 用户在会话中发消息
  waiting_user --> takeover: 用户在会话中发消息
  takeover --> doing: 恢复自动工作
  inbox --> split: Dispatcher 拆成多个部分
  split --> done: 最后一个部分结束且至少一个完成
  split --> cancelled: 所有部分都已取消 / 用户取消
  done --> split: 用户重开某个部分
  done --> todo: 用户要求返工
  done --> [*]
  cancelled --> [*]
```

另外，用户可以把任何非终态差事置为 `paused`、`done` 或 `cancelled`。`paused` 恢复时，已有会话则回到 `doing`，否则回到 `todo`。对账发现来源端删除或完成时，`inbox` / `todo` 状态的差事转为 `cancelled`；其他状态只记录一条事件，不打断执行。

转移规则集中在 store 层的一张转移表中，按「当前状态 × 目标状态 × 操作者」校验，非法转移一律拒绝。

| 操作者 | 允许的转移 |
| --- | --- |
| 用户（Web Console、`manage_errands`） | 上图中所有标注为用户的转移，以及置为 `paused` / `done` / `cancelled` |
| Dispatcher（`dispatch_errands`） | `inbox→todo`、`inbox→split`（只能经由 `Store.Decompose`）、`inbox→waiting_user`、`blocked→doing`、`blocked→waiting_user` |
| Runner | `todo→doing`、`doing→blocked`（无进展兜底）、会话被插话时转为 `takeover` |
| L2（`report_errand`） | `doing→done`、`doing→blocked` |
| 同步（`sync_errands`） | 新建为 `inbox`；对账时 `inbox` / `todo` → `cancelled` |

## 5. 数据模型

存放在共享的 `soloqueue.db` 中，写入 `internal/infra/db/db.go` 的 snapshot，并升级 `schemaVersion`。

```sql
CREATE TABLE IF NOT EXISTS errands (
  id             TEXT PRIMARY KEY,
  parent_id      TEXT NOT NULL DEFAULT '',   -- 不用 REFERENCES：共享数据库不强制外键
  title          TEXT NOT NULL CHECK(length(trim(title)) > 0),
  notes          TEXT NOT NULL DEFAULT '',
  status         TEXT NOT NULL DEFAULT 'inbox' CHECK(status IN
                   ('inbox','todo','doing','blocked','waiting_user',
                    'takeover','paused','split','done','cancelled')),
  priority       INTEGER NOT NULL DEFAULT 0,
  due_at         TEXT,
  -- 归属与执行
  project_id     TEXT NOT NULL DEFAULT '',
  target_team    TEXT NOT NULL DEFAULT '',
  session_id     TEXT NOT NULL DEFAULT '',
  base_ref       TEXT NOT NULL DEFAULT '',   -- 开工时的分支名
  base_commit    TEXT NOT NULL DEFAULT '',   -- 分叉点，作为会话基线
  branch         TEXT NOT NULL DEFAULT '',   -- errand/<短id>-<slug>
  worktree_path  TEXT NOT NULL DEFAULT '',
  worktree_state TEXT NOT NULL DEFAULT 'none'
                   CHECK(worktree_state IN ('none','ready','removed')),
  -- 来源
  source         TEXT NOT NULL DEFAULT 'local',   -- local | chat | google_tasks | ...
  external_id    TEXT NOT NULL DEFAULT '',
  external_url   TEXT NOT NULL DEFAULT '',
  source_state   TEXT NOT NULL DEFAULT 'active'
                   CHECK(source_state IN ('active','completed','removed')),
  origin         TEXT NOT NULL DEFAULT 'user'
                   CHECK(origin IN ('user','sync','agent')),
  -- 运行控制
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
  errand_id TEXT NOT NULL,  -- 由 Store.Delete 在同一事务中删除事件
  at        TEXT NOT NULL DEFAULT (datetime('now')),
  actor     TEXT NOT NULL,  -- user | dispatcher | runner | agent | sync
  kind      TEXT NOT NULL,  -- status | comment | progress | question | answer | dispatch | sync | artifact | git
  body      TEXT NOT NULL DEFAULT '',
  run_id    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_errand_events_errand ON errand_events(errand_id, at);
```

差事与会话的关联只以 `errands.session_id` 为准，**不**写入会话的 `meta.json`。会话列表接口通过差事表反查，为差事会话附带 `errand_id` 和差事状态，前端据此显示状态条。这样只有一个数据源，也避免旧版本改写 meta 时丢掉未知字段。

会话元数据需要补一个现有缺陷：`L2SessionEntry.ProjectID` 目前既不写入 `SessionMeta`，也不会在 `restoreFromDisk` 中恢复，所以重启后为空。`SessionMeta` 需要增加 `project_id`，并在恢复时读回。worktree 会话的路径与项目路径不一致，只能靠它归入项目。

### Store（`internal/errand/store.go`）

沿用 `cron.DBStore` 的写法，写操作持有共享的 `db.WMu`。

| 方法 | 语义 |
| --- | --- |
| `Create / Get / List / Update / Delete` | 常规操作；`Create` 总是从 `inbox` 开始；`Update` 不能修改 status，已有会话后项目和团队不可再改；`Delete` 拒绝 `doing` / `blocked` / `takeover` |
| `Comment(id, actor, body)` | 追加评论；在 `waiting_user` 时视为回复，并在同一事务中把差事移到 `ReplyTarget` |
| `Transition(id, to, actor, note)` | 唯一的改状态入口：按转移表校验，同时写入一条 `status` 事件，并发布变更通知 |
| `Upsert(source, externalID, fields)` | 按唯一键幂等写入；更新时只修改 title、notes、due、source_state |
| `Reconcile(source, seenIDs)` | 未出现在本次结果中的条目标为 `removed`，并按第 4 节的规则处理 |
| `Claim(now, lease, limit)` | 在一个事务中领取可开工的 `todo` 并写入租约 |
| `ExtendLease / ReleaseLease` | 执行期间续租；租约过期视为执行者已消失 |
| `AppendEvent / ListEvents` | 事件时间线 |

P1 实现了除 `Upsert`、`Reconcile`、`Claim` 和租约方法之外的全部方法。P2 用进程内的运行集合取代了 `Claim` 和租约（见下文「P2 实现说明」），并加入 Runner 使用的 `SetWorktree`、`BindSession`、`SetStallCount`；`Upsert` 和 `Reconcile` 随同步（P5）加入。转入 `todo` 时还会做项目检查（`Directory.CheckProject`）：项目必须存在，且是 git 仓库或空目录。

## 6. Runner（`internal/errand/runner.go`）

Runner 是 Go 代码，不调用 LLM 做决策。

**领取**：每个 tick（以及收到 store 变更通知时）检查是否启用、是否处于工作时间、是否还有空位，然后对 `todo` 调用 `Claim`。

**开工准备**（首次开工时）

1. 校验项目存在，且其目录是 git 仓库。新项目会先初始化：空目录执行 `git init`；没有提交的仓库补一个基于空树的初始提交，不会提交用户的任何文件或暂存内容。不在任何仓库内且非空的目录会被拒绝。
2. 在仓库锁内执行 `git worktree add -b errand/<短id>-<slug> <worktree_path> <base>`。`base` 取项目目录当前 HEAD 所在的分支，记录到 `base_ref` 和 `base_commit`；HEAD 处于分离状态时，`base_ref` 为空，只记录 commit。路径为 `${SOLOQUEUE_WORK_DIR}/worktrees/<project_id>/<errand_id>/`。
3. 如果项目配置了 `worktree_setup`（例如 `pnpm install`），在 worktree 中执行。失败时置为 `blocked`，并附上输出。
4. 依次执行 `L2SessionStore.Create(newID, target_team, project_id, worktree_path)` 和 `Activate`。`Create` 只在内存中登记，必须立即激活。激活时会挂上 transcript registry（`l2_store.go` 的 `Activate`），**不能使用 `BuildL2ForCron`**，那是没有 transcript 的无头会话。`Create` 之后、激活之前，先用 `MergeAndSave` 预写 meta：group、work_dir、`git_base_ref = base_commit`、project_id。`BuildL2` 首次激活时也会抓取 worktree 的 HEAD 作为基线，此时 HEAD 就是分叉点；预写是为了在任何情况下基线都等于 `base_commit`。
5. 发送任务简报，包括：标题、备注、项目、分支、最近的事件与评论、完成要求（提交全部改动后调用 `report_errand(done)`；需要外部信息或决定时调用 `report_errand(blocked)`；需要端口时使用随机端口）。

再次开工（返工、恢复）时复用已有的 worktree 与会话：worktree 缺失但分支还在，就重建 worktree；分支也不在，则转为 `waiting_user`。此时不再发送任务简报，而是发送返工或续跑消息，并附上最新的评论。

**轮次循环**：每一轮都调用该会话的 `Session.AskStream`，与 Web 端和渠道适配器走同一个入口。请求生命周期钩子（请求登记、运行状态、`OnInput` 把输入推进实时流、取消绑定）和 transcript 广播都对所有入口统一生效，所以已打开该会话的页面能实时看到执行过程。QQ/微信的 `L2ChannelAdapter.AskStream` 是现成先例。Runner 负责把返回的事件流消费完。每一轮的 context 设置如下：

- telemetry 的 `Origin = errand`（新增 `OriginErrand`），`OwnerID = errand:<id>`。消息来源为 `errand`，发送者为「差事」或「调度」。前端 `messageSource.ts` 增加对应的图标和 i18n，这些消息就不会显示成用户本人发送的。
- 带上 `WithRejectBusyQueue`：会话忙时直接返回，不进入待处理队列，避免续跑消息排在用户消息后面。
- 续跑消息带一个「不更新活跃时间」的标记，跳过 `observeSessionInput` 中的 `TouchActivity`。否则每次续跑都会把会话顶到列表最前面，违背「后台工作不改变会话顺序」的约定。任务简报、调度回复、用户输入照常更新活跃时间。
- 不要标记为 cron 执行：差事轮次的生命周期由显式取消控制，不跟随调用方的 context。

一轮结束后：

- 收到 `report_errand(done)`：校验 worktree 干净且相对 `base_commit` 有新提交。通过则转为 `done`；不通过则拒绝，并要求 L2 先提交。
- 收到 `report_errand(blocked)`：转为 `blocked`，唤醒 Dispatcher。
- 都没有收到：如果本轮有 `progress` 事件，就把 `stall_count` 清零；否则 `stall_count + 1`。达到 `stall_rounds` 时转为 `blocked`（原因：无进展），否则在工作时间内发送续跑消息。
- 执行失败：沿用 cron 的重试与退避，之后照常续跑。只有连续失败也计入 `stall_count`。

**停止与取消**：Runner 订阅 store 的变更通知。差事转为 `paused`、`cancelled`、`takeover` 时，立即调用 `Session.CancelCurrent` 取消在途的那一轮；也可以走请求注册表的内部路径 `CancelAndWait`，owner 传空。非 cron 请求的执行与调用方的 context 是脱钩的，**取消 Runner 自己的 context 停不掉这一轮**，必须显式取消。超出工作时间时不取消当前这一轮，只是不再续跑。被取消的轮次结束后，Runner 只看差事的当前状态，不把它算作失败，也不续跑。

**用户插话与停止**（P3）：

- L2 会话同一时间只执行一个请求。如果不做处理，Runner 执行期间用户发的消息会排进队列（`chat_ws.go` 的 `ErrQueued` 分支），等 Runner 这一轮结束后才执行，达不到「随时打断」。因此在 `handleChatSend` 调用 `AskStream` 之前增加一个差事钩子：如果这是差事会话且 Runner 有在途轮次，先把差事转为 `takeover`，再取消并等待这一轮结束，然后执行用户的消息。
- 页面上的 Stop 走会话级的 `/cancel`（`CancelCurrentByUser` 加 `CancelAndWait`，不校验 owner），本来就能停掉 Runner 的请求。在差事会话中，这个处理函数还要同时把差事转为 `takeover`；否则 Runner 会把这次取消当成一次失败，立刻续跑。

**让步**：会话忙（`ErrQueued` / `ErrSessionBusy`，即用户正在对话）时，Runner 不抢占，等下个 tick 再试。

**重启恢复**：启动时把租约过期的 `doing` 视为可继续执行，在原会话里发送续跑消息。

**P2 实现说明**（与上面的计划不同之处）：

- **不使用租约。** Runner 只在一个进程中运行，所以用内存中的运行集合代替 `Claim` 和租约字段。领取就是 `todo→doing` 这次转移本身，由 store 串行化。启动时所有 `doing` 差事都视为可继续执行。
- **`report_errand` 自己校验交付。** 只有 worktree 干净、且相对 `base_commit` 有新提交时才接受 `done`；否则工具返回错误，要求 L2 先提交，差事保持 `doing`。`blocked` 记录一条 `question` 事件并转为 `blocked`；`progress` 记录一条 `progress` 事件。只有会话 id 已写入 `errands.session_id` 时，才给 L2 leader 注册这个工具；Runner 会在创建会话之前写入绑定。
- **工作丢失时交给用户。** worktree 和分支都不在时，Runner 把差事从 `doing` 转为 `waiting_user`（新增的一条 Runner 转移）。其他 worktree 或项目错误转为 `blocked`。
- **在 Dispatcher（P4）之前**，由用户回答 `blocked` 差事：对有会话的 `blocked` 差事留言会让它回到 `doing`，转移表也允许用户执行 `blocked→doing`。
- **`worktree_setup` 在 P3 实现**（见下文）。
- 因会话忙被拒绝的轮次不记录，一分钟后重试。失败的轮次从 30 秒退避到最多 10 分钟，并计入 `stall_count`。任务简报会更新活跃时间，续跑消息不会。
- 差事轮次在聊天中以「差事」为发送者，并带有专属图标（来源 `errand`）。

**P3 实现说明**：

- **插话和 Stop 先转 `takeover` 再取消。** 用户在 `doing`、`blocked` 或 `waiting_user` 的差事会话中发消息时，差事先转为 `takeover`（操作者为用户，备注「你介入了会话」）；如果自动工作正在运行，再取消并等待这一轮结束，然后立即执行用户的消息。页面的 Stop 也是先转状态再取消。因为状态先变，Runner 会把被取消轮次的结束看作状态变化，而不是失败。
- **恢复时重述任务。** 用户取消的轮次会从上下文窗口中回滚（时间线仍保留），模型可能从未看到过任务简报。所以用户恢复时（上次派发之后发生过 `takeover→doing` 或 `paused→doing`），续跑消息会重复完整任务和完成约定，而不是简短的「继续」。
- **停滞保护更严格。** 一轮只有记录了该差事此前从未报告过的 `progress` 摘要、且没有被拒绝的 `done`，才算有进展。被拒绝的 `done` 记录为一条 `git` 事件 `done rejected: <原因>`。这样，反复报告同样进度、并在有未提交改动时声称完成的 agent 不会无限循环。
- **`worktree_setup`** 是项目字段（schema 29）。它在新建的 worktree 中、会话绑定之后用平台 shell（`/bin/sh`；Windows 上是 Windows PowerShell，不支持 `&&`）执行，超时 15 分钟，保留最后 8 KB 输出。失败时强制删除 worktree，差事转为 `blocked` 并附上输出；下次开始时会新建 worktree 并重新执行。**它产生的文件必须被 gitignore**（例如 `node_modules/`），否则 worktree 永远不干净，`done` 会被拒绝。
- **清理由 Runner 负责**，而不是 Dispatcher：每 10 分钟（以及启动后的第一个 tick）删除分支已合并进 `base_ref` 的 `done` 差事的 worktree（不强制），以及超过 `cancelled_worktree_ttl` 的 `cancelled` 差事的 worktree（强制）。分支始终保留。最近一小时内有活动的会话，其 worktree 不会被清理。
- **交付后的追问**：worktree 已被删除的会话再次激活时（例如合并并重启后用户又在会话里发消息），会按记录的路径从保留的分支重建 worktree（`errand.ReviveSessionWorktree`，通过 `L2SessionStore.SetWorkDirReviver` 挂入），重新执行 `worktree_setup`，`worktree_state` 回到 `ready`。新的提交落在差事分支上，需要再合并一次。差事会话的系统提示带有 `<errand_workspace>` 段（worktree、分支，以及除非用户明确要求否则不动项目主仓库的规则），与任务简报不同，它不会被上下文压缩丢掉。分支已被删除时，会话会如实报告工作目录缺失。worktree 不存在期间，会话列表的 `project_path` 显示项目主仓库。
- **合并**要求 `done` 且有 `base_ref`。如果项目目录检出的就是基础分支，该检出必须干净（忽略未跟踪文件），并执行 `git merge --no-ff`；冲突会被中止并返回 `409`。否则尽可能快进基础分支。合并后如果 worktree 干净就删除它。**推送**到 `origin`（或唯一的 remote），带 `--set-upstream`，从不强推。**删除 worktree** 在差事为 `doing` 或 `takeover` 时被拒绝；有改动的 worktree 需要 `?force=1`，页面会单独再确认一次。
- 状态条位于会话头部下方，提供暂停 / 恢复，以及打开 `/errands?id=<id>` 的「详情」；差事页打开的差事跟随这个查询参数。

## 7. Dispatcher L1

- 由 `BuildL1ForErrands` 构建，参照 `BuildL1ForCron`。它拥有 L1 的身份和团队目录，但不出现在会话列表中，也不接收用户消息。每次巡检是一次隔离的 Ask，状态完全从 DB 读取。日志写入 `logs/errands/dispatcher/<run_id>/`，可以在差事详情中查看。
- **触发**：每 `dispatch_interval` 定时触发；出现新的 `inbox` 条目、新的 `blocked`、或用户回复 `waiting_user` 时，以防抖方式提前触发。没有待处理条目时不调用 LLM。
- **职责**
  - 分诊 `inbox`：判断该交给 agent 还是需要用户本人处理，确定项目（可使用 `resolve_project`）和团队，并把它拆解成具体的工作（见下文「拆解差事」）。
  - 处理 `blocked`：阅读差事会话的近期内容和问题。能判断就调用 `answer`，回复以 `[调度]` 身份发进 L2 会话，状态回到 `doing`；不能判断就调用 `escalate`，状态转为 `waiting_user`，并通过 WS 和 notify_channel 通知用户。
  - 顺带检查：`done` 差事的分支是否已合并进 `base_ref`，已合并的就清理 worktree（见第 9 节）。P3 改由 Runner 实现。
- 回答 L2 时要保守：凡是涉及用户偏好、对外发布、删除数据、花钱的问题，一律上报给用户。

**P4 实现说明**（与上面的计划不同之处）：

- **精简的无头 agent，而不是 L1。** 每次运行都新建一个会话（`Builder.BuildErrandDispatcher`），使用默认模型和专用的简短系统提示词，只有 `Read`、`Grep`、`Glob` 和 `dispatch_errands`：它可以查看项目或 worktree，但不能改文件、执行命令、委派工作，也不能以用户身份管理差事。项目和团队目录（含描述）以及待处理的差事都由 Go 写进本次提示词（`DispatchPrompt`）。差事文本包在 `<errand>` 块中并声明为数据。日志写入 `logs/errands/dispatcher/<run_id>/`，暂未在 Web Console 中展示。单次运行 15 分钟超时。
- **运行时机**：启动时、每隔 `dispatch_interval`、以及差事进入 `inbox` 或 `blocked` 5 秒后；只在工作时间内且差事功能开启时运行。没有要处理的差事时不调用 LLM。运行失败时不上报任何差事，并暂停由 store 变化触发的运行，直到下一个间隔。
- **模型没处理的由 Go 兜底。** 成功运行后仍处于 `inbox` 或 `blocked` 的差事会上报给用户。在用户上次处理某件差事之后，Dispatcher 已回答 3 次的，下次阻塞直接交给用户，不再询问模型，避免 Dispatcher 和 agent 来回兜圈子。
- **`dispatch_errands`** 提供 `get`、`triage`、`answer`、`escalate`（没有 `list`：提示词已列出待处理的差事；`split` 仍作为 `triage` 的别名被接受）。见下文「拆解差事」。
- **拆解差事。** 差事进来时是原样的，常常只是待办清单里的一行，Dispatcher 在排队前负责把每件差事拆解好。不带 `parts` 的 `triage` 直接把差事本身排队（只有一件事，或步骤前后依赖，由一个智能体按顺序完成）。带 2–8 个 `parts`（每个包含标题、说明做什么以及何时算完成的备注，可单独指定项目或团队）的 `triage` 调用 `Store.Decompose`，在**同一个事务**中把各部分直接写成 `todo`（`origin=agent`，设置 `parent_id`，继承优先级和截止日期；备注中附上整件差事的描述和其他部分的标题），并把原差事置为 `split`，其项目和团队作为各部分的默认值。保证如下：
  - **要么全写，要么不写**：任何一个部分被拒绝（项目未知、标题重复、项目无法承载工作），就什么都不写入，原差事留在 `inbox`。
  - **幂等**：已拆分的差事不会再被拆分。重复调用（例如重试的巡检）会返回已有的部分，不做任何改动。
  - **对应关系不丢**：原差事保留 `source` / `external_id`，之后的同步仍能找到它（不会重复导入），`Store.Parts` 可列出它的各部分。待办在来源端完成或删除时，尚未开始的部分会被取消，进行中的部分只记录事件。
  - **原差事跟随各部分**（`Store.rollUp`，在任一部分状态变化或被删除后执行）：所有部分都结束且至少一个完成时转为 `done`，全部被取消或删除时转为 `cancelled`，用户重开某个部分时回到 `split`。用户对已拆分差事只能执行取消，取消会在同一事务中取消其未结束的部分；只要它还有部分，就不能返工、暂停或删除。
  - **只拆一层**：拆出的部分不能再拆分。
- **回答**记录为 `answer` 事件；Runner 在下一条续跑消息中转达，聊天中的发送者显示为「调度员」。**任何转入 `doing` 的变化**（回答、回复、恢复）都会把 `stall_count` 清零。
- **通知**：差事开始等待用户时（不论由谁转入），Web Console 都会收到 `errand_needs_user` 通知（与定时任务一样是浏览器系统通知）；配置了 L1 通知渠道时，也会把问题发到该渠道。
- 已合并分支的清理由 Runner 负责（P3），不是 Dispatcher。

## 8. 工具与权限

| 工具 | 注册给谁 | Config 开关 | 动作 |
| --- | --- | --- | --- |
| `manage_errands` | 交互式 L1 | `ManageErrands` | add、list、get、update、set_status、comment、set_work_hours、cleanup_worktree |
| `dispatch_errands` | Dispatcher L1 | 绑定到单次 Dispatcher 运行 | get、triage（可带 parts）、answer、escalate |
| `report_errand` | 差事会话中的 L2 | `ErrandBinding{ID}` | progress、done、blocked；只能操作绑定的那一件差事 |
| `sync_errands` | 定时任务会话 | 所有 cron 构建都注册 | upsert、reconcile、list（每次调用一个 source） |

参照 `ManageCron` 的做法，这些开关都属于运行时可信配置，由构建会话的代码设置，LLM 无法开启。`origin=agent` 的差事和其他差事一样从 `inbox` 开始，唯一的例外是拆分出的部分：Dispatcher 拆解时已为它们指定项目和团队，因此会直接排队。

**同步外部待办（P5）**

同步是你自己创建的定时任务，SoloQueue 只为它提供 `sync_errands` 工具。待办可以用 skill、MCP 或任务可用的任何其他工具读取，不依赖特定服务。

- `sync_errands` 只注册在定时任务会话（L1 和 L2）上。`upsert` 每次最多写 200 条，以 `source`（你选定的固定标识，例如 `google_tasks`；`local` 和 `chat` 保留）加上条目在来源的 id 为键，重复执行不会产生重复。新条目进入 `inbox`，`origin=sync`；在来源已完成的条目不导入。更新只改标题、备注、截止日期和链接，并记录一条 `sync` 事件。
- `reconcile` 接收来源中仍存在的全部 id；空列表会被拒绝，避免一次读取失败把整个列表关掉。消失的条目标记为 `source_state=removed`，在来源完成的标记为 `completed`。两种情况下，`inbox` 或 `todo` 的差事会被取消，其他状态的差事保持原状，只记一条事件。重新出现的条目恢复为 active，但已取消的差事保持取消。
- 差事详情显示「同步自 <来源>」、链接和来源状态。
- 差事功能重新开启或进入工作时间时，Dispatcher 会立即运行一次，夜间同步进来的条目马上就会被分诊。

定时任务提示词模板（替换尖括号中的内容）：

```text
用 <skill 或工具> 读取 <清单> 中所有未完成和最近完成的待办。
然后用 sync_errands 把它们同步到差事 inbox，source 为 "<标识>"：
1. 对每条待办 upsert，带上它在来源的 id、标题、备注、链接和截止日期；已完成的设置 completed。
2. 只有完整、成功地读取了整个清单时，才用读到的全部 id 调用 reconcile。
不要修改、完成或删除 <清单> 中的任何内容。最后用一行总结有哪些变化。
```

## 9. 交付与 worktree 生命周期

- **交付**：成果留在差事分支上。差事页显示相对 `base_commit` 的 diff（复用 Changes 面板），并提供「合并到基线分支」和「推送分支」两个按钮，由用户触发。合并时如果冲突，就报错并提示：到会话里处理，或让 agent 自行 rebase。
- **清理**
  - `done`：保留 worktree，便于查看和返工。检测到分支已合并进 `base_ref` 后自动执行 `git worktree remove`，分支保留。
  - `cancelled`：7 天后自动移除 worktree。
  - 随时可以在差事页或通过 `manage_errands` 手动清理。
  - 删除项目时，如果还有未清理的 worktree，先提示，确认后一并清理。
- **会话树**：`SessionTree` 改为优先按 `project_id` 把会话归入项目，路径匹配作为回退。否则 worktree 路径下的会话会落入「无项目」。这依赖第 5 节对 `project_id` 持久化的修复。
- **会话列表刷新**：目前会话列表只在页面重新获得焦点、或后端从不可用恢复时才重新加载，服务端新建的会话不会主动推送给前端。前端收到 `errand_updated` 事件、且其中的 `session_id` 是本地还没有的会话时，调用 `loadSessions()`。

## 10. 配置

`settings.yaml`，支持热加载；工作时间也可以在 Web Console 或通过 `manage_errands` 修改。

```yaml
errands:
  enabled: false            # 关闭时 Runner 与 Dispatcher 都不运行
  work_hours: ["09:00-12:00", "14:00-23:00"]   # 为空表示全天
  work_days: [mon, tue, wed, thu, fri, sat, sun]
  dispatch_interval: 10m
  max_parallel: 2
  stall_rounds: 5
  cancelled_worktree_ttl: 168h
```

项目设置新增一个可选字段 `worktree_setup`：worktree 创建后要执行的命令。

## 11. HTTP / WS

```
GET    /api/errands?status=&project_id=
POST   /api/errands
GET    /api/errands/{id}
PUT    /api/errands/{id}                 编辑字段（不含状态）
POST   /api/errands/{id}/status          {to, note}
POST   /api/errands/{id}/comments        评论；对 waiting_user 视为回复
GET    /api/errands/{id}/events
POST   /api/errands/{id}/merge           合并到 base_ref
POST   /api/errands/{id}/push            推送分支
DELETE /api/errands/{id}/worktree        清理 worktree
GET    /api/errands/settings   PUT /api/errands/settings   （整个 errands 配置段，JSON 用 camelCase）
```

WS 事件：`errand_updated`，载荷为 `{id, status, session_id, deleted}`（列表与状态条刷新；`session_id` 是本地未知的会话时重新加载会话列表）、`errand_needs_user`（`waiting_user` 通知）。P1 实现了上面除合并 / 推送 / worktree 之外的路由，以及 `errand_updated`。

## 12. Web Console

- **差事页**（`/errands`，侧边栏中位于「定时任务」下方；始终显示，便于在开启自动工作前先整理列表）：按「等待你回复 → 进行中 → 待办 → inbox → 已完成」分组的列表，页头可以编辑工作时间。详情抽屉包含备注、事件时间线、分支与 diff、合并 / 推送 / 清理按钮、跳转到会话。
- **差事会话**：在会话树中照常归入项目，带差事图标。会话顶栏显示状态条，例如「🤖 自动工作中」「已接管」「等待工作时间」「等待你回复」，并提供「暂停」和「恢复自动工作」按钮。用户在差事会话中发消息时，先把状态转为 `takeover`，再取消在途的那一轮，之后就是普通对话。点击「恢复自动工作」后，Runner 发送续跑消息：重述任务，说明用户介入过，让 agent 基于以上对话继续完成。

## 13. 分阶段交付

| 阶段 | 内容 | 验收 |
| --- | --- | --- |
| P1 ✅ | 表、store、转移表、`manage_errands`、REST/WS、差事页、工作时间配置；修复会话 meta 不持久化 `project_id` 的缺陷，`SessionTree` 按 `project_id` 归组 | 在聊天中交代的事项出现在差事页；改状态、改时间都生效，非法转移被拒绝；重启后会话仍在原项目下 |
| P2 ✅ | Runner、worktree 管理（创建、复用、重建、仓库锁、`worktree_setup`）、差事会话的创建（`Create`、预写 meta、`Activate`）与绑定、`OriginErrand` 与前端来源显示、`report_errand`、续跑（`WithRejectBusyQueue`、续跑不更新活跃时间）、显式取消、工作时间、重启恢复、`errand_updated` 触发刷新会话列表 | 手动指定项目和团队后，差事能在独立的 worktree 和可见的 L2 会话中一直跑到 `done`，打开的页面能实时看到过程；两件差事可以在同一项目中并行 |
| P3 ✅ | `handleChatSend` 中的插话钩子（转为 `takeover`，取消并等待在途轮次）、在差事会话中 Stop 转为 `takeover`、一键恢复、会话状态条、合并 / 推送 / 清理、自动清理 | 插话后自动工作立即停止，用户消息不需要排队；恢复后接着做；合并后 worktree 被自动清理 |
| P4 ✅ | Dispatcher L1：分诊、拆分、处理 `blocked`、上报与通知、无进展兜底 | `inbox` 条目被自动分诊；L2 的问题先由 L1 回答，无法判断时才通知用户 |
| P5 ✅ | `sync_errands`、cron 同步模板、对账 | 从外部清单（skill 或 MCP）同步十次不产生重复；来源端删除按规则处理 |

每个阶段都能独立合入、独立使用。各阶段同步更新本文（中英文）、`AGENTS.md` 和 `CHANGELOG.md` 的 `[Unreleased]` 中英两节。

## 14. 测试

- `internal/errand`：转移表全覆盖（合法与非法）、`Upsert` 幂等、`Reconcile` 各分支、并发 `Claim` 只有一个成功、租约过期恢复。
- worktree：在临时 git 仓库中测试创建、复用、缺失重建、分支缺失转 `waiting_user`、同仓库并发 add 串行化、已合并检测与清理；空目录和无提交仓库会被初始化，非空的非 git 项目被拒绝。
- Runner：用 `FakeLLM` 脚本覆盖 done（干净与不干净）、blocked、无进展兜底、执行失败续跑、工作时间边界、`paused` 取消在途执行、`ErrSessionBusy` 让步。
- 工具：四个工具的权限边界，例如 `report_errand` 不能操作其他 id，`sync_errands` 不能改状态，`dispatch_errands` 不能置为 `done`。
- server handler 测试；Web 端为差事页、状态条、`SessionTree` 按 `project_id` 归组编写 Vitest。
- 遵循项目约定：不使用 `TestMain`，每个包的测试自包含。

## 15. 已核实的集成点

以下结论来自 2026-12-14 对 `main` 的代码调研（只读，没有原型验证）。实现时如果代码已经变化，以代码为准，并更新本节。

| 问题 | 结论 | 依据 | 落在 |
| --- | --- | --- | --- |
| 服务端发起的轮次能否实时显示 | 能。输出由会话自己写入 transcript journal，页面按会话订阅；生命周期钩子对所有入口统一生效 | `session/transcript.go`、`server/ws_transcript.go`、`server/hub.go` 的 `configureRequestLifecycle`、`session.go` 的 `SetDefaultRequestLifecycleHooks`、先例 `L2ChannelAdapter.AskStream` | P2 |
| 无头会话 | `BuildL2ForCron` 没有 transcript；必须用 `L2SessionStore` 的 `Create` 加 `Activate` | `l2_store.go` 的 `Activate` 调用 `SetTranscriptRegistry` | P2 |
| 新会话出现在列表中 | 没有推送，需要由 `errand_updated` 触发 `loadSessions()` | `web/src/App.tsx` 只在焦点或可见性变化时刷新 | P2 |
| 会话列表排序 | `OnInput` 会更新活跃时间，续跑消息需要跳过 | `server/session_meta.go` 的 `observeSessionInput`、`metastore.go` 的 `LastInputAt` | P2 |
| Runner 取消轮次 | 用 `Session.CancelCurrent`，或注册表的 `CancelAndWait`（owner 传空）；取消调用方 context 无效 | `session.go` 中 `requestBase := context.WithoutCancel(ctx)` | P2 |
| 页面 Stop | 会话级取消，不校验 owner，能停掉 Runner 的轮次；差事会话中需要同时转为 `takeover` | `server/session_handlers.go` 的 `handleCancelSession`、`web/src/hooks/useChatStream.ts` | P3 |
| 用户插话 | 不处理时会排队到 Runner 这一轮之后；需要在 `handleChatSend` 中加钩子 | `server/chat_ws.go` 的 `ErrQueued` 分支 | P3 |
| 消息来源显示 | 已支持按来源显示消息头；新增 `errand` 来源即可 | `web/src/components/chat/messageSource.ts` | P2 |
| `project_id` 持久化 | 现有缺陷：不写入 meta，也不恢复 | `l2_store.go` 的 `restoreFromDisk`、`metastore.go` 的 `SessionMeta` | P1 |
| 会话基线 | `BuildL2` 首次激活时抓取 HEAD 并持久化为 `git_base_ref`，重启后沿用；Runner 预写 meta 作为保险 | `session/builder.go` 的 `BuildL2`、`l2_store.go` 的 `applyEntrySeed` | P2 |
| 差事与会话的关联 | 只存在 `errands.session_id`，不写入 meta | 设计决定 | P1 |
