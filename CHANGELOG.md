# Changelog

Notable changes are recorded here for each release in English and Simplified Chinese.

## [Unreleased]

### Fixed

- A `settings.yaml` written in several steps is reloaded once the write is complete, instead of sometimes applying a half-written file.
- Downloads of local models and ONNX Runtime are retried when the host fails temporarily (for example HTTP 504) or the connection drops, instead of failing at once.

### 修复

- 分多步写入的 `settings.yaml` 现在会等写入完成后再重新加载，不再偶尔应用只写了一半的文件。
- 下载本地模型和 ONNX Runtime 时，遇到服务器临时故障（例如 HTTP 504）或连接中断会自动重试，不再直接失败。

## [0.6.0-rc.1] - 2026-12-23

### Added

- Learned rules: standing instructions you give the assistant in conversation ("from now on…", "never…") are saved by the assistant with the new `ManageRule` tool to `persona/global/learned.md` and sent with every turn, instead of going to long-term memory where they only apply when recalled. A change is accepted only when it quotes your latest message in a direct conversation, so tool output, web pages, team reports, group chats and scheduled runs cannot change rules. Every change keeps the previous version; Custom Rules marks the file as assistant-maintained and can undo the last change.

- Errands: a short list of work you hand to agents, at **Errands** in the sidebar. Add, edit, queue, pause, cancel and comment on errands there or by asking the assistant (new `manage_errands` tool), and set the working hours automatic work will respect. Every errand needs a project (a git repository) and a team before it can be queued. The page stays in sync live.
- Errands now run automatically when **Errands → enabled** is on and within working hours. Each errand works in its own git worktree and branch (`errand/<id>-<title>`) forked from the project's current branch, in a normal session you can open, watch live and type into. The agent reports progress, asks a question when it is blocked (answer by commenting on the errand), and can only finish once its work is committed; the branch is kept for you to review and merge. Errands that make no progress for several turns are marked blocked. Messages sent by the errand show as "Errand" in the chat and do not move the session to the top of the list.
- Stepping into an errand: sending a message in an errand's session, or pressing Stop, pauses automatic work at once and hands the session to you; a bar above the chat shows what the errand is doing and resumes automatic work in one click, restating the task so the agent picks it up again. From the errand's details you can merge its branch into the base branch, push it, or remove its worktree (the branch is kept). Worktrees are removed automatically once their branch is merged, and seven days after an errand is cancelled. Projects gain an optional worktree setup command (for example `pnpm install`) run in each new errand worktree; its output files must be gitignored. Errands that keep repeating the same progress or claim to be done with uncommitted work are now marked blocked instead of running on.
- A dispatcher now looks after errands in the background while automatic work is on: it assigns new inbox errands to a project and team (or splits a large one into parts), answers questions the working agent gets stuck on, and asks you only when it cannot decide or the question is yours to answer (publishing, deleting data, spending money, your preferences). You get a notification and, when configured, a message on the assistant's notification channel whenever an errand needs you; reply by commenting on the errand. The dispatcher can only read project files and decide errands, never change code.
- Sync todos from other lists into errands: scheduled tasks get a `sync_errands` tool, so a task that reads your list with a skill or MCP server can import it into the errand inbox without duplicates and close errands that have not started when their todo is completed or deleted there. Errands already in progress are never interrupted. A prompt template is in docs/errands.md. Synced errands show their source and link.
- Previews: open a dev server an agent runs, from any browser, at the console's address with its first label replaced by `p-<id>` (for example `p-abcd2345.example.com`). Agents get a `Preview` tool that runs the server on a free `$PORT` in its own process group and returns once it is up; the new **Previews** page and the chat inspector's Previews tab list previews with their logs, stop them, and map a port you started yourself. Previews keep running until stopped, their errand worktree is removed or SoloQueue exits. Exposing them through a tunnel needs one wildcard route and DNS record; see docs/preview.md.
- Delegated agents are now visible without scrolling: while a turn delegates work, a strip above the chat input lists every agent of that turn with its status and running time, and folds into a one-line summary when the turn ends. Clicking an agent, or its card in the conversation, shows its live stream in the new **Agents** tab of the chat's right-hand panel, where you can switch between agents of the turn or the whole chat and jump back to where each was delegated. This applies to team chats; in Design Mode a dialog with an agent switcher shows the stream instead.

### Changed

- The errand dispatcher now breaks every new errand down before queueing it, instead of taking it as written. Work that splits into independent pieces becomes 2–8 queued errands with their own notes (and, when needed, their own project or team), written all at once; the original errand stays as their parent with the new **Split** status, keeps its link to the todo it was synced from, lists its parts in its details, and closes by itself when they have. A repeated or retried split never duplicates parts, a failed one writes nothing, and when the todo is completed or deleted at its source the parts that have not started are cancelled. Cancelling a split errand cancels its open parts. Before, split parts went back to the inbox for another pass and the original errand was cancelled.
- The default server port is 57647 again (it was 57689). Update a saved remote backend URL or tunnel target that used 57689.
- The console now rejects state-changing requests sent from another website, including from preview pages on the same domain. Requests without an `Origin` header (scripts, curl) and from loopback development servers are unaffected.
- Chat sessions remember the project they were started in, so they stay under that project in the session list after a restart even when their working directory differs from the project path.
- The assistant no longer saves standing instructions about its own behaviour with `Remember`; long-term memory keeps events, facts, decisions and reusable solutions.
- A new, empty project directory can now take errands: it is turned into a git repository with an empty first commit when its first errand starts, and a repository without commits gets the same empty first commit. Your files and staged changes are never committed. A non-empty folder that is not a git repository is still refused.
- The agent list under Teams shows each agent's model by its display name (hover for the provider and model id). A model's id can no longer be edited after it is created, because agents, routes and sessions refer to it; before, an edited id was silently ignored and the next save failed.
- A relative `working_directory` passed to the `Bash` tool is now resolved against the session's working directory instead of the server's own directory, so a command such as `git commit` with `working_directory: "."` stays in the project (or the errand's worktree).
- Slash commands now work the same way in the Web Console, QQ, WeChat, WeCom and Telegram. A single-line message without attachments that starts with a known command is answered by the system and never reaches the model; anything else, including `/skill-name`, goes to the model unchanged, and `//name` sends a command name to the model as text. `/help` lists only the commands enabled on that channel, `/model` now also works in the Web Console and QQ, `/init` works on every channel, and the `/l0`–`/l3` entries, which had no effect, are gone. See docs/slash-commands.md.
- `/cancel` now lists your running conversations and the delegations under them, numbered; `/cancel <number>` or `/cancel <id>` cancels one of them (a delegation stops without stopping its siblings or the conversation), and `/cancel all` cancels everything you started. Tasks started from another browser tab or channel are counted, not listed. The Stop button is unchanged.
- `/myid` now answers users who are not on the allowlist in WeChat, WeCom and Telegram too, as it already did in QQ, so they can find the ID to send to an administrator. Their other messages are still ignored.
- Scheduled task, errand and delegation prompts are no longer treated as commands: a scheduled task whose prompt is `/compact` used to compact the session. `/clear` and `/compact` sent while the session is busy are now refused instead of queued.
- Scheduled tasks have a **Send result to message channel** setting that controls whether each run's result is pushed to WeChat or QQ. New one-time tasks have it on and new recurring tasks have it off, unless you or the assistant (`manage_cron`'s `notify`) set it; existing tasks keep sending as before. Web Console notifications and run history are unaffected. A bell next to the task title marks tasks that send.

### Fixed

- Stopping a reply no longer loses its last words: text already shown on screen could be missing after a reload.

### 新增

- 新增“习得规则”：你在对话中提出的长期要求（“以后……”“不要再……”）由助手通过新的 `ManageRule` 工具写入 `persona/global/learned.md`，每轮都随提示词生效；不再存进长期记忆、只在被检索到时才起作用。只有引用了你在私聊中最新一条消息原文的修改才会被接受，因此工具输出、网页、团队汇报、群聊和定时任务都无法修改规则。每次修改都保留上一版本；「自定义规则」会把该文件标记为助手维护，并支持撤销上次修改。

- 差事：交给智能体去做的工作清单，位于侧边栏「差事」。可以在页面上或让助手（新的 `manage_errands` 工具）新增、编辑、排队、暂停、取消差事并留言，也可以设置自动工作要遵守的工作时间。每件差事都要先指定项目（git 仓库）和团队才能排队。页面会实时同步。
- 打开「差事 → 启用」后，差事会在工作时间内自动执行。每件差事都在从项目当前分支分出的独立 git worktree 和分支（`errand/<id>-<标题>`）中工作，所在的会话与普通会话一样，可以打开实时查看，也可以随时插话。智能体会汇报进展，遇到阻塞时提出问题（在差事上留言即可回答），且只有提交了全部改动才能完成；分支会保留，由你审阅后合并。连续多轮没有进展的差事会被标记为阻塞。差事发送的消息在聊天中显示为「差事」，也不会把会话顶到列表最前面。
- 介入差事：在差事的会话中发消息或按下 Stop，会立即暂停自动工作，把会话交给你；聊天上方的状态条显示差事在做什么，一键即可恢复自动工作，恢复时会重述任务，让智能体接着完成。在差事详情中可以把分支合并进基础分支、推送分支或删除 worktree（分支保留）。分支被合并后，以及差事取消七天后，worktree 会被自动删除。项目新增可选的 worktree 初始化命令（例如 `pnpm install`），在每个新建的差事 worktree 中执行；它生成的文件必须被 gitignore。反复报告同样进展、或在有未提交改动时声称完成的差事，现在会被标记为阻塞，而不是一直运行下去。
- 开启自动工作后，调度员会在后台照看差事：把新进入 inbox 的差事分配给项目和团队（或把大的差事拆成几部分），回答执行中的智能体卡住的问题，只有在它无法判断、或问题需要你本人决定（发布、删除数据、花钱、个人偏好）时才询问你。每当有差事需要你，你会收到通知；配置了通知渠道时，助手的通知渠道也会收到消息。在差事上留言即可回复。调度员只能读取项目文件和处理差事，不会修改代码。
- 把其他清单的待办同步为差事：定时任务新增 `sync_errands` 工具，用 skill 或 MCP 读取你的清单后，可以无重复地导入差事 inbox；条目在来源完成或删除时，尚未开始的差事会被关闭，进行中的差事不会被打断。提示词模板见 docs/errands.md。同步来的差事会显示来源和链接。
- 预览：在任何浏览器中打开 agent 运行的 dev server，地址是把控制台地址的第一段换成 `p-<id>`（例如 `p-abcd2345.example.com`）。Agent 新增 `Preview` 工具，在空闲的 `$PORT` 上以独立进程组运行服务，启动完成后返回；新的「预览」页和聊天右侧面板的「预览」标签列出预览及其日志，可以停止，也可以登记你自己启动的端口。预览会一直运行，直到被停止、所在的差事 worktree 被删除或 SoloQueue 退出。经隧道对外访问只需一条通配路由和 DNS 记录，见 docs/zh/preview.md。
- 委派出去的 agent 不用再滚动查找：一轮对话委派任务时，输入框上方的一条栏会列出本轮所有 agent 及其状态和运行时长，本轮结束后收成一行摘要。点击某个 agent，或对话里它的卡片，就会在聊天右侧面板新增的「Agents」标签中显示它的实时流；可在本轮或整个会话的 agent 之间切换，也可以跳回它被委派的位置。以上适用于团队会话；设计模式下改由带 agent 切换栏的弹窗显示。

### 变更

- 差事调度员现在会先拆解每件新差事再排队，而不是原样接收。能拆成独立工作的差事会一次性写成 2–8 件排队中的差事，各有自己的说明（必要时有各自的项目或团队）；原差事作为它们的父差事，进入新的「已拆分」状态，保留与同步来源待办的对应关系，在详情中列出各部分，并在各部分结束后自动关闭。重复或重试拆分不会产生重复的部分，失败的拆分什么都不写入；待办在来源端完成或删除时，尚未开始的部分会被取消。取消已拆分的差事会同时取消其未结束的部分。此前，拆出的部分会回到收件箱等待下一轮分诊，原差事则被取消。
- 服务默认端口恢复为 57647（原为 57689）。如果保存的远程后端地址或隧道目标使用了 57689，请相应修改。
- 控制台现在会拒绝来自其他网站的修改类请求，包括同一域名下的预览页面。不带 `Origin` 头的请求（脚本、curl）和本机开发服务器不受影响。
- 聊天会话会记住创建时所属的项目，即使工作目录与项目路径不同，重启后也仍显示在该项目下。
- 助手不再用 `Remember` 保存关于自身行为的长期要求；长期记忆只保存事件、事实、决策和可复用的解决方案。
- 新建的空项目目录现在可以直接承接差事：首件差事开工时会自动 `git init` 并创建一个空的初始提交；还没有任何提交的仓库也会补上同样的空提交。你的文件和暂存内容不会被提交。不是 git 仓库且非空的目录仍会被拒绝。
- 团队中的智能体列表改为显示模型的显示名称（悬停可查看供应商和模型 ID）。模型创建后不能再修改 ID，因为智能体、路由和会话都通过它引用模型；此前修改的 ID 会被悄悄忽略，下一次保存还会失败。
- `Bash` 工具的相对 `working_directory` 现在相对于会话的工作目录解析，而不是服务进程自己的目录；因此 `working_directory: "."` 的 `git commit` 等命令会留在项目（或差事的 worktree）中。
- 斜杠命令在 Web 控制台、QQ、微信、企业微信和 Telegram 中行为一致：单行、不带附件、以已知命令开头的消息由系统直接回复，不会发给模型；其他消息（包括 `/skill-name`）原样发给模型，`//命令名` 可把命令名作为普通文本发给模型。`/help` 只列出当前渠道启用的命令；`/model` 现在也可以在 Web 控制台和 QQ 中使用，`/init` 在所有渠道可用；早已无效的 `/l0`–`/l3` 已移除。详见 docs/zh/slash-commands.md。
- `/cancel` 现在会编号列出你发起的运行中对话及其下属委派；`/cancel <编号>` 或 `/cancel <ID>` 取消其中一项（取消委派不会影响同级委派和所在对话），`/cancel all` 取消你发起的全部任务。其他浏览器标签页或渠道发起的任务只计数、不列出。停止按钮的行为不变。
- 微信、企业微信和 Telegram 中，不在白名单里的用户现在也能用 `/myid` 查到自己的 ID（QQ 原本就支持），以便交给管理员添加；他们的其他消息仍会被忽略。
- 定时任务、差事和委派的提示词不再被当作命令：此前提示词为 `/compact` 的定时任务会压缩会话。会话忙时发送的 `/clear`、`/compact` 现在会被拒绝，而不是进入排队。
- 定时任务新增「推送结果到消息渠道」设置，控制每次执行的结果是否推送到微信或 QQ。除非你或助手（`manage_cron` 的 `notify` 参数）另行指定，新建的一次性任务默认开启、周期任务默认关闭；已有的任务保持原来的推送。Web Console 的通知和执行历史不受影响。会推送的任务在标题旁显示铃铛图标。

### 修复

- 停止回复时不再丢失最后几个字：此前屏幕上已显示的文字，刷新后可能会缺失。

## [0.5.0] - 2026-12-11

### Added

- Team leaders and members can be given their own model and thinking effort in the team settings. A leader must have a model; a member without one runs on the model and effort of the leader that dispatches it. A team session in auto mode now runs on its leader's model, and a banner points out leaders that still have none.
- A background model route with its own thinking efforts, so persona reflection, conversation summaries, and the profile helper can run on a cheaper model.
- A user-owned style and user profile with AI-assisted editing; persona reflection derives from the chosen style.
- Long-idle sessions compact their context in the background while you are away, instead of when you next send a message; the incoming request never waits for compaction.
- Chat bubbles and the execution trace show time-to-first-token, token speed, and reasoning token counts; call details report the input items an OpenAI Responses provider removed or rewrote before sampling.
- The chat list shows which sessions are running, and the session tree remembers its expansion state.
- User messages record their source.
- QQ built-in emoji arrive as readable `[name]` placeholders instead of raw face tags.

### Changed

- Scheduled tasks choose a model (and optionally a thinking effort) instead of a task type. A task without a model follows the default model at run time, optionally with its own effort in place of the default effort; a task whose chosen model is later disabled or removed fails with `model_unavailable` rather than switching models.
- A scheduled run can no longer create, change, or delete scheduled tasks; only the interactive assistant manages them. The scheduled-task result tool is offered only to the agent running a scheduled task.
- Skills linked into the skills directory with symlinks now load: the skills directory itself, a skill or group directory, and a `SKILL.md` entrypoint may each be a symlink, including one pointing outside the directory. Linking, editing through, and removing a link are picked up by hot reload; a link that points back at one of its own parent directories is skipped.
- Model route and scheduled-task editors use a shared model picker with provider colours.
- Projects are created and edited from the sidebar instead of a Settings tab; speech-to-text settings moved from Channels to Capabilities.
- The L1/L2/L3 system prompts are slimmer, `state.md` stays small and is refreshed on demand, and the prompt cache is guarded when the model is switched.
- The chat list is ordered by the last user input instead of creation time.
- WeChat notifications report undelivered results instead of keeping a connection alive.

### Fixed

- Editing a recurring scheduled task while it is running no longer stops it from ever running again, and pausing a task during a run is no longer undone when the run finishes.
- An image produced by the image tool is no longer delivered to the user a second time when the agent also sends it with SendFile.
- The chat view keeps following new output only while you are at the bottom, and stops when you scroll up.
- A new chat is kept when the route lags behind the store.
- Attachment directories are portable: item ids no longer keep `:`, which Windows rejects in a file name.
- Emptied storage unit directories are pruned on Windows, where the previous walk split slash-separated unit paths on the platform separator.
- User profile undo history no longer loses snapshots when two saves share a timestamp, which happened on Windows.
- The local ONNX Runtime is provisioned from pinned NuGet packages; Microsoft's GitHub release assets have returned 404 since 2026-11-17.

### Compatibility notes

- Existing scheduled tasks migrate to "default model", which is what every task type already ran on. The `task_type` field is removed from the cron HTTP API and the `manage_cron` tool (replaced by `provider_id`/`model_id`/`reasoning_effort` and `model`/`reasoning_effort`), and cron runs no longer carry a task type in usage statistics or execution history.
- The `model` field of agent templates is honoured again, now as `provider:id`, with an optional `reasoning_effort`. Other values (for example `sonnet` or `inherit` in imported agent files) configure nothing and the agent inherits its model. Leaders saved without a model keep running on the default model.
- Memory no longer has a project scope. Project-scoped L1 memories migrate to the global scope on first start.
- Deleting a project now deletes its sessions as well, and the delete API reports `sessions_deleted`.
- Attachment directories are named `in_req-…`; directories named `in:req-…` from 0.4.0 are renamed in place on the next housekeeping pass, so existing uploads stay readable.
- Local inference prepares its ONNX Runtime from NuGet. A package carries every platform, so the first download is larger (about 120–200 MB) even though only this platform's libraries are extracted.
- The unused `tools.max_multi_write_bytes`, `tools.max_multi_write_files`, and `tools.max_replace_edits` settings are removed, along with their fields in the Settings page and the tools config API. Existing `settings.yaml` files that still contain them load normally; the keys are ignored.

### 新增

- 可在团队设置中为 Leader 和成员单独配置模型与思考强度。Leader 必须配置模型；未配置模型的成员使用调度它的 Leader 的模型与强度。团队会话的自动模式改为使用 Leader 的模型，仍未配置模型的 Leader 会通过横幅提示。
- 新增后台模型路由及其思考强度，角色反思、会话摘要和用户画像助手可运行在更便宜的模型上。
- 新增用户自有的表达风格与用户画像，支持 AI 辅助编辑；角色反思基于所选风格生成。
- 长时间空闲的会话会在你离开期间于后台压缩上下文，而不是等到你下次发消息时才压缩；新请求不会等待压缩完成。
- 聊天气泡与执行追踪显示首字耗时（TTFT）、token 速度和推理 token 数；调用详情会展示 OpenAI Responses 服务商在采样前删除或改写的输入项。
- 聊天列表显示运行中的会话，会话树展开状态持久化。
- 新增用户消息的来源标记。
- QQ 内置表情显示为可读的 `[名称]` 占位，而不是原始表情标签。

### 变更

- 定时任务改为选择模型（可选思考强度），不再选择任务类型。未选模型的任务在执行时使用默认模型，也可单独指定思考强度以替代默认强度；所选模型之后被禁用或删除时，执行会以 `model_unavailable` 失败，而不是改用其他模型。
- 定时任务执行期间不能再创建、修改或删除定时任务，定时任务只由交互式助手管理。定时任务的结果提交工具只提供给正在执行定时任务的智能体。
- 以软链接形式放入 skills 目录的 Skill 现在可以加载：skills 目录本身、Skill 或分组目录、`SKILL.md` 入口都可以是软链接，包括指向目录外部的链接。新建链接、通过链接修改内容、删除链接都会触发热重载；指回自身上级目录的链接会被跳过。
- 模型路由和定时任务编辑器改用统一的模型选择器，并按服务商着色。
- 项目改为在侧边栏中创建和编辑，不再放在设置页；语音转文字设置从「渠道」移动到「能力」。
- 精简 L1/L2/L3 系统提示词，`state.md` 保持精简并按需刷新，切换模型时保护提示词缓存。
- 聊天列表改为按最近一次用户输入排序，而非创建时间。
- 微信通知不再维持连接，改为上报未送达结果。

### 修复

- 在周期定时任务运行期间编辑它，不会再导致它之后永远不再执行；运行期间暂停任务，也不会在运行结束时被恢复为启用。
- 图片工具生成的图片，在智能体又用 SendFile 发送时，不会再重复发给用户。
- 聊天视图只在你停留在底部时跟随新输出，向上滚动后停止跟随。
- 路由落后于状态时不再丢失新对话。
- 附件目录名改为跨平台可用：条目 ID 不再保留 Windows 文件名禁止的 `:`。
- 修复 Windows 上清理空存储单元目录失效的问题：原先用平台分隔符切分以斜杠分隔的单元路径。
- 用户画像的撤销历史在两次保存时间戳相同时不再丢失快照（Windows 上会出现）。
- 本地 ONNX Runtime 改为从固定版本的 NuGet 包获取：微软的 GitHub Release 资产自 2026-11-17 起返回 404。

### 兼容性说明

- 现有定时任务迁移为“默认模型”，这与此前所有任务类型实际使用的模型一致。定时任务 HTTP 接口和 `manage_cron` 工具移除 `task_type` 字段（分别改为 `provider_id`/`model_id`/`reasoning_effort` 与 `model`/`reasoning_effort`），定时任务的执行不再在用量统计和执行历史中记录任务类型。
- Agent 模板的 `model` 字段重新生效，格式为 `provider:id`，并可选配置 `reasoning_effort`。其他值（例如导入的 Agent 文件中的 `sonnet`、`inherit`）不会生效，该 Agent 继承模型。未配置模型的 Leader 继续使用默认模型。
- 记忆不再有项目作用域。项目级 L1 记忆会在首次启动时迁移到全局作用域。
- 删除项目时会一并删除其会话，删除接口会返回 `sessions_deleted`。
- 附件目录名改为 `in_req-…`；0.4.0 写入的 `in:req-…` 目录会在下一次清理时原位重命名，已有上传文件继续可读。
- 本地推理的 ONNX Runtime 改由 NuGet 获取。包内包含全部平台，因此首次下载体积变大（约 120–200 MB），但只解出本平台的库。
- 移除未生效的 `tools.max_multi_write_bytes`、`tools.max_multi_write_files`、`tools.max_replace_edits` 设置，以及设置页和工具配置接口中的对应字段。仍包含这些键的 `settings.yaml` 可以正常加载，这些键会被忽略。

## [0.5.0-rc.2] - 2026-12-10

### Added

- Long-idle sessions now compact their context in the background while you are away, instead of when you next send a message; the incoming request never waits for compaction.
- Chat shows reasoning token counts, and call details report the input items an OpenAI Responses provider removed or rewrote before sampling.
- QQ built-in emoji arrive as readable `[name]` placeholders instead of raw face tags.

### Changed

- Scheduled tasks choose a model (and optionally a thinking effort) instead of a task type. A task without a model follows the default model at run time, optionally with its own effort in place of the default effort; a task whose chosen model is later disabled or removed fails with `model_unavailable` rather than switching models.
- Model route and scheduled-task editors use a shared model picker with provider colours.
- Projects are created and edited from the sidebar instead of a Settings tab.

### Fixed

- An image produced by the image tool is no longer delivered to the user a second time when the agent also sends it with SendFile.
- The chat view keeps following new output only while you are at the bottom, and stops when you scroll up.
- User profile undo history no longer loses snapshots when two saves share a timestamp, which happened on Windows.

### Compatibility notes

- Existing scheduled tasks migrate to "default model", which is what every task type already ran on. The `task_type` field is removed from the cron HTTP API and the `manage_cron` tool (replaced by `provider_id`/`model_id`/`reasoning_effort` and `model`/`reasoning_effort`), and cron runs no longer carry a task type in usage statistics or execution history.
- Memory no longer has a project scope. Project-scoped L1 memories migrate to the global scope on first start.
- Deleting a project now deletes its sessions as well, and the delete API reports `sessions_deleted`.

### 新增

- 长时间空闲的会话会在你离开期间于后台压缩上下文，而不是等到你下次发消息时才压缩；新请求不会等待压缩完成。
- 聊天中显示推理 token 数；调用详情会展示 OpenAI Responses 服务商在采样前删除或改写的输入项。
- QQ 内置表情显示为可读的 `[名称]` 占位，而不是原始表情标签。

### 变更

- 定时任务改为选择模型（可选思考强度），不再选择任务类型。未选模型的任务在执行时使用默认模型，也可单独指定思考强度以替代默认强度；所选模型之后被禁用或删除时，执行会以 `model_unavailable` 失败，而不是改用其他模型。
- 模型路由和定时任务编辑器改用统一的模型选择器，并按服务商着色。
- 项目改为在侧边栏中创建和编辑，不再放在设置页。

### 修复

- 图片工具生成的图片，在智能体又用 SendFile 发送时，不会再重复发给用户。
- 聊天视图只在你停留在底部时跟随新输出，向上滚动后停止跟随。
- 用户画像的撤销历史在两次保存时间戳相同时不再丢失快照（Windows 上会出现）。

### 兼容性说明

- 现有定时任务迁移为“默认模型”，这与此前所有任务类型实际使用的模型一致。定时任务 HTTP 接口和 `manage_cron` 工具移除 `task_type` 字段（分别改为 `provider_id`/`model_id`/`reasoning_effort` 与 `model`/`reasoning_effort`），定时任务的执行不再在用量统计和执行历史中记录任务类型。
- 记忆不再有项目作用域。项目级 L1 记忆会在首次启动时迁移到全局作用域。
- 删除项目时会一并删除其会话，删除接口会返回 `sessions_deleted`。

## [0.5.0-rc.1] - 2026-12-03

### Added

- Added a background model route with its own thinking efforts, so persona reflection, conversation summaries, and the profile helper can run on a cheaper model.
- Added a user-owned style and user profile with AI-assisted editing, and made persona reflection derive from the chosen style.
- Added message source tracking for user messages.
- Added time-to-first-token and token speed to chat bubbles and the execution trace.
- Added running state to the chat list and persisted the session tree's expansion state.
- Moved speech-to-text settings from Channels to Capabilities.

### Improved

- Slimmed the L1/L2/L3 system prompts, kept `state.md` small, and refreshed it on demand.
- Guarded the prompt cache when the model is switched.
- Ordered the chat list by the last user input instead of creation time.
- WeChat notifications report undelivered results instead of keeping a connection alive.

### Fixed

- Kept a new chat when the route lags behind the store.
- Made attachment directories portable: item ids no longer keep `:`, which Windows rejects in a file name. Directories written by earlier releases are renamed in place, so existing uploads stay readable.
- Pruned emptied storage unit directories on Windows, where the previous walk split slash-separated unit paths on the platform separator.
- Provisioned the local ONNX Runtime from pinned NuGet packages; Microsoft's GitHub release assets have returned 404 since 2026-11-17.

### Compatibility notes

- This is a pre-release: the container image is published as `ghcr.io/fize/soloqueue:v0.5.0-rc.1` and the `latest` alias is left untouched.
- Attachment directories are named `in_req-…` from this release on; directories named `in:req-…` from 0.4.0 are renamed on the next housekeeping pass.
- Local inference now prepares its ONNX Runtime from NuGet. A package carries every platform, so the first download is larger (about 120–200 MB) even though only this platform's libraries are extracted.

### 新增

- 新增后台模型路由及其思考强度，角色反思、会话摘要和用户画像助手可运行在更便宜的模型上。
- 新增用户自有的表达风格与用户画像，支持 AI 辅助编辑，角色反思改为基于所选风格生成。
- 新增用户消息的来源标记。
- 新增聊天气泡与执行追踪中的首字耗时（TTFT）和 token 速度。
- 聊天列表新增运行中状态，会话树展开状态持久化。
- 语音转文字设置从「渠道」移动到「能力」。

### 改进

- 精简 L1/L2/L3 系统提示词，`state.md` 保持精简并按需刷新。
- 切换模型时保护提示词缓存。
- 聊天列表改为按最近一次用户输入排序，而非创建时间。
- 微信通知不再维持连接，改为上报未送达结果。

### 修复

- 路由落后于状态时不再丢失新对话。
- 附件目录名改为跨平台可用：条目 ID 不再保留 Windows 文件名禁止的 `:`。旧版本写入的目录会在原位重命名，已有上传文件继续可读。
- 修复 Windows 上清理空存储单元目录失效的问题：原先用平台分隔符切分以斜杠分隔的单元路径。
- 本地 ONNX Runtime 改为从固定版本的 NuGet 包获取：微软的 GitHub Release 资产自 2026-11-17 起返回 404。

### 兼容性说明

- 本版本为预发布版：容器镜像发布为 `ghcr.io/fize/soloqueue:v0.5.0-rc.1`，不更新 `latest` 别名。
- 自本版本起附件目录名为 `in_req-…`；0.4.0 写入的 `in:req-…` 目录会在下一次清理时重命名。
- 本地推理的 ONNX Runtime 改由 NuGet 获取。包内包含全部平台，因此首次下载体积变大（约 120–200 MB），但只解出本平台的库。

## [0.4.0] - 2026-11-27

### Added

- Added model selection before a chat session exists, and stored the chosen model for unstarted sessions.
- Added automatic chat titles from the first prompt and ordering of the chat list by last activity.
- Added identification of parallel subtasks in the execution trace.

### Improved

- Decoupled task classification from model selection, so the router labels prompts without choosing the model.
- Moved model controls out of the composer and declared thinking-effort capabilities per model.
- Rendered streamed markdown in chunks, coalesced realtime frames, and folded thinking batches to keep long chats responsive.
- Rendered conversations in server production order, with placeholders reserved for new chats.
- Unified storage accounting and cleanup under one ledger.
- Declared thinking capabilities through `reasoning_efforts` alone: an empty set means the model never thinks, and `off` marks providers that accept disabling thinking.

### Fixed

- Refilled rewound attachments, kept chat uploads inside session history, and kept the chosen model after a rewind.
- Kept a finished delegation's process in its detail view and gave every delegation a unique dispatch identity.
- Cancelled async delegation context when setup fails and resumed pending messages.
- Logged the run ID, status, and diagnostic for failed cron attempts, and preserved error text in file logs.
- Kept the task type in the working indicator and hid auto-injected project instruction messages.
- Cascaded provider model deletion to fall back to the default model.
- Capped the size of transcript frame messages and formatted execution durations.
- Embedded timezone data in the binary.

### 新增

- 新增发送前选择模型的能力，未开始的会话也会保存所选模型。
- 新增根据首条消息自动生成聊天标题，聊天列表按最近活动排序。
- 新增执行追踪中并行子任务的识别。

### 改进

- 任务分类与模型选择解耦，路由只为提示词打标签，不再决定使用哪个模型。
- 模型控件移出输入框，并按模型声明思考强度能力。
- 流式 Markdown 分块渲染，实时帧合并，思考片段批量折叠，长对话更流畅。
- 会话按服务端生成顺序渲染，并为新对话预留占位。
- 存储计费与清理统一到同一账本。
- 思考能力仅通过 `reasoning_efforts` 声明：空集合表示模型不进行思考，`off` 表示服务商支持关闭思考。

### 修复

- 修复撤回后附件回填及所选模型保持问题，聊天上传的文件保留在会话历史中。
- 已完成的委派在详情视图中保留其进程，每次委派分配唯一的派发标识。
- 委派在设置失败时取消异步上下文，并恢复待处理消息。
- 定时任务失败时记录运行 ID、状态和诊断信息，文件日志保留错误文本。
- 工作指示器保留任务类型，并隐藏自动注入的项目指令消息。
- 删除服务商模型时级联处理，并回退到默认模型。
- 限制过大的转录帧消息，并修正执行耗时的格式。
- 将时区数据嵌入二进制文件。

### Added

- Added WeCom image and voice message support, including mixed text and images and platform-transcribed voice.
- Added tool source labels in chat and automatic project branch refresh in the composer.
- Added a Docker build target and expanded the container's development tools.

### Improved

- Improved delegation and request tracing, and animated the chat inspector panel.
- Updated the Docker image's language runtimes and development tools.

### Fixed

- Isolated delegation failures, preserved conversation context, and synchronized queued channel and delegation states.
- Corrected project instruction loading and accepted unpadded WeCom media keys.

### Compatibility notes

- WeCom supports generated images and AMR voice in current conversations. Files, videos, and scheduled media notifications are not supported. Incoming media is limited to 10 MiB per item and 10 images per message.

### 新增

- 新增企业微信图片和语音消息支持，包括图文混合消息及平台转写的语音。
- 聊天工具卡片新增来源标识，输入框自动刷新项目分支。
- 新增 Docker 构建目标，并扩充容器内的开发工具。

### 改进

- 改进委派和请求追踪，并为聊天检查面板增加动画。
- 更新 Docker 镜像中的语言运行环境和开发工具。

### 修复

- 隔离委派失败、保留会话上下文，并同步渠道排队消息和委派状态。
- 修正项目指令加载，并支持未填充的企业微信媒体密钥。

### 兼容性说明

- 企业微信当前会话支持接收生成的图片和 AMR 语音，暂不支持文件、视频和定时媒体通知。接收媒体限制为单项 10 MiB、每条消息最多 10 张图片。

## [0.3.0] - 2026-10-29

### Added

- Added native Windows support, including PowerShell command execution, process cancellation, language servers, and speech transcription.
- Added an optional local Laya ONNX task classifier with setup controls and classification statistics.
- Added execution traces and delegation history, along with storage retention controls.
- Added WeCom bot management and settings for search tools and image models.

### Improved

- Integrated local inference into the main executable and kept local workers warm briefly when disabled.
- Improved chat layout, streaming navigation, delegation details, modal accessibility, and per-session composer drafts.
- Refreshed WeChat notification routes while active conversations continue.

### Compatibility notes

- Local inference downloads its model and ONNX Runtime when needed. Platform and hardware acceleration availability depend on the runtime and device.

### 新增

- 新增 Windows 原生支持，包括 PowerShell 命令执行、进程取消、语言服务器和语音转写。
- 新增可选的本地 Laya ONNX 任务分类器、设置控制和分类统计。
- 新增执行轨迹、委派历史和存储保留控制。
- 新增企业微信机器人管理，以及搜索工具和图像模型设置。

### 改进

- 将本地推理集成到主程序，并在停用后短暂保留本地工作进程以便复用。
- 改进聊天布局、流式导航、委派详情、弹窗无障碍支持和按会话保存的输入草稿。
- 活跃会话期间刷新微信通知路由。

### 兼容性说明

- 本地推理在需要时下载模型和 ONNX Runtime；平台与硬件加速可用性取决于运行库和设备。

## [0.2.4] - 2026-10-21

### Added

- Added lazy language-server startup and Vue 3, React JSX, and React TSX language support, including diagnostics, hover, navigation, references, and rename operations.

### Fixed

- Fixed L2 team groups and leader names staying stale after teams are installed or reloaded while the server is running.
- Fixed language-server clients remaining unavailable after an unexpected process exit; clients now restart on the next request.

### Improved

- Stop idle language-server clients after ten minutes and reuse active clients across requests.

### 新增

- 新增语言服务器懒启动，并支持 Vue 3、React JSX 和 React TSX，包括诊断、悬停提示、代码跳转、引用查找和重命名。

### 修复

- 修复服务运行期间安装或重载团队后，L2 团队分组和负责人名称仍显示旧数据的问题。
- 修复语言服务器进程异常退出后客户端无法继续使用的问题；下次请求会重新启动客户端。

### 改进

- 语言服务器空闲十分钟后自动退出，并在活跃期间复用客户端。

## [0.2.3] - 2026-10-21

### Added

- Added local ONNX embeddings using the pinned official `multilingual-e5-small` model. First activation downloads the model and ONNX Runtime with SHA-256 verification; cached artifacts support offline restarts. Available GPU acceleration is preferred automatically, with CPU fallback.
- Added isolated, resumable memory indexing and settings-page preparation/indexing status, retry, cancellation, and index rebuilding. Raw memories are preserved; changing remote model profiles isolates their vectors without automatically reindexing through a paid API.
- Added four mutually exclusive long-term-memory modes: OFF (default), BM25 + knowledge graph, BM25 + knowledge graph + local ONNX, and BM25 + knowledge graph + remote API.
- Added native worker packaging for macOS ARM64, Linux x86_64, and Windows x86_64, plus a three-platform CI gate for real CPU/reference parity, exact tokenization and truncation, automatic-provider fallback, managed indexing, and offline restart.

### Fixed

- Split chat replies at queued-input boundaries and made Stop cancel all message sources in the current session.
- Restored WeChat proactive notifications using saved credentials and established recipient routes after restart. A valid account binding and route are still required; acceptance by WeChat does not guarantee delivery.
- Fixed embedding model/provider activation on hot reload, kept healthy workers running after queued-query cancellation or rejected input, and corrected runtime-library discovery and backend state after failed CPU fallback.
- Preserved executable permissions in cross-platform release archives.

### Improved

- Persisted context-compaction status across history reloads, serialized compaction runs, and added a 16K-token output limit, bounded retries, and a five-minute timeout. Completion notices dismiss after five seconds.
- Replaced forced JSON clarification responses with concise natural-language questions for unresolved blocking information.
- Made OFF drain admitted memory operations before returning, so already-bound L1/L2 tools cannot continue reading or writing long-term memory after OFF completes.

### Compatibility notes

- `embedding.enabled=false` now disables the entire durable long-term-memory engine, including BM25, knowledge graph, and vectors. Previously, remote embeddings could remain active with this flag false. Select an enabled mode to resume; stored memories, indexes, provider credentials, and model settings are preserved. Short-term conversation memory and event timeline logging are unchanged.
- The macOS Intel application remains available, but its local ONNX mode is unsupported by the pinned Runtime package. Linux ARM64 Docker packaging uses CPU inference and is outside the three-runner native gate.
- CUDA and DirectML acceleration depend on compatible hardware and runtime dependencies. Provider-capable packages and CPU fallback are tested; hosted CI does not establish CUDA or DirectML GPU hardware execution.

### 新增

- 新增基于固定版本官方 `multilingual-e5-small` 模型的本地 ONNX 嵌入。首次启用时下载模型与 ONNX Runtime，并校验 SHA-256；缓存完成后支持离线重启。默认自动优先使用可用的 GPU 加速，不可用时回退 CPU。
- 新增隔离、可恢复的记忆索引，以及设置页中的准备和索引状态、重试、取消与重建索引操作。保留原始记忆；切换远程模型配置时隔离向量，不自动调用付费 API 重建索引。
- 新增四项互斥的长期记忆模式：关闭（默认）、BM25 + 知识图谱、BM25 + 知识图谱 + 本地 ONNX、BM25 + 知识图谱 + 远程 API。
- 新增 macOS ARM64、Linux x86_64 和 Windows x86_64 原生 worker 打包，以及覆盖真实 CPU/参考模型一致性、精确分词与截断、自动执行后端回退、托管索引和离线重启的三平台 CI 门禁。

### 修复

- 按排队输入边界拆分聊天回复，并使“停止”取消当前会话中所有消息来源的任务。
- 恢复微信主动通知：重启后复用已保存的凭证与已建立的接收方路由。仍需有效的账号绑定和路由；微信接口受理不代表消息必定送达。
- 修复嵌入模型和提供商启用状态的热重载；排队查询取消或输入被拒绝时保留健康 worker；修正 Runtime 库定位及 CPU 回退失败后的执行后端状态。
- 保留跨平台发布归档中的可执行权限。

### 改进

- 持久化上下文压缩状态并在加载历史时恢复，串行执行压缩，增加 16K token 输出上限、有界重试和五分钟超时；完成提示在五秒后自动消失。
- 不再强制使用 JSON 请求澄清；对无法自行确定的阻塞信息，改用简洁的自然语言提问。
- 关闭长期记忆时等待已获准操作完成，保证关闭返回后，既有 L1/L2 工具不再继续读取或写入长期记忆。

### 兼容性说明

- `embedding.enabled=false` 现在关闭整个长期记忆引擎，包括 BM25、知识图谱和向量检索。此前该标志为 false 时，远程嵌入仍可能运行。选择任一启用模式即可恢复；已存记忆、索引、提供商凭证和模型设置均保留。短期会话记忆和事件时间线日志不受影响。
- macOS Intel 应用仍可使用，但固定版本的 Runtime 包不支持其本地 ONNX 模式。Linux ARM64 Docker 打包使用 CPU 推理，不在三平台原生门禁范围内。
- CUDA 和 DirectML 加速取决于兼容硬件及运行依赖。测试覆盖支持相应执行后端的 Runtime 包与 CPU 回退，但托管 CI 不证明 CUDA 或 DirectML GPU 硬件上的执行。

## [0.2.2] - 2026-10-16

### Fixed

- Prevented config reloads from publishing partially written settings files.

### Added

- Added persisted session inspector state, session change tracking, and token/cache usage statistics.
- Added conditional file listing and caching in the session file panel.
- Added provider names to the agent working indicator.

### Improved

- Improved chat streaming reconciliation across refreshes, reconnects, and cancelled requests.
- Improved file tree loading so cached directories refresh silently and closed branches load only when opened.
- Improved ordering and ownership of queued, stopped, and in-flight chat responses.

### 新增

- 新增会话检查器状态持久化、会话变更追踪，以及令牌和缓存用量统计。
- 为会话文件面板增加条件请求和文件列表缓存。
- 在 Agent 工作状态指示器中展示模型提供方名称。

### 修复

- 防止配置热重载在文件写入完成前发布不完整的设置。

### 改进

- 改进聊天流在刷新、重连和取消请求后的状态同步。
- 改进文件树加载：缓存目录静默刷新，关闭的目录仅在打开时加载。
- 改进排队、停止及进行中的聊天响应顺序和归属处理。

## [0.2.1] - 2026-10-13

### Fixed

- Fixed chat streaming state reconciliation after refresh and reconnect.
- Fixed cancelled requests leaving stale in-flight state or orphaned processes.
- Fixed plan panel refresh and restoration in the Web Console.
- Hid automatic context-compaction summaries from chat output.
- Grouped adjacent delegation segments consistently in chat rendering.

### 修复

- 修复聊天流在刷新和重连后的状态同步问题。
- 修复取消请求后残留进行中状态或孤儿进程的问题。
- 修复 Web Console 中计划面板刷新和恢复问题。
- 隐藏自动上下文压缩摘要，避免其显示在聊天内容中。
- 修复聊天渲染中相邻委派片段的分组问题。

## [0.2.0] - 2026-10-12

### Added

- Added ChatGPT subscription sign-in as a model provider.

### 新增

- 新增通过 ChatGPT 订阅账号登录，并将其作为模型提供方使用。
