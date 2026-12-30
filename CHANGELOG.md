# Changelog

Notable changes are recorded here for each release in English and Simplified Chinese.

## [0.6.0] - 2026-12-30

### Added

- Queue errands for agents to run during working hours in separate Git worktrees. Sync todos from scheduled tasks, take over a running errand, and review, merge or push the result.
- Run team leaders on Claude Code, Codex or Pi. Choose a model and reasoning effort per chat. ACP support for OpenCode, Antigravity CLI, CodeBuddy Code and custom clients is experimental.
- Local engines receive the leader's system prompt and global rules, can delegate to team members and can collaborate across teams. Changing a team's engine affects new chats only.
- Save standing instructions with `ManageRule`, connect Streamable HTTP MCP servers with custom headers, and open agent-run dev servers through preview URLs.
- Follow delegated work in the Agents tab and use `/cancel` to list or stop running tasks.

### Changed

- The default server port is back to 57647. Update saved URLs and tunnels that use 57689.
- New recurring tasks default to channel notifications off. Each task has its own notification setting.
- Long user messages collapse in chat. The running indicator appears on the Stop button. Task classification and the workspace Previews tab have been removed.

### Fixed

- Preserve command output on nonzero exits and the last part of a reply when stopped.
- Preserve project and workspace state and resolve the leader's model and skills before the first message.
- Load all pages of MCP tools and refresh active agents' tools after MCP settings change.

### 新增

- 支持安排差事，Agent 在工作时段内使用独立的 Git 工作树执行。可通过定时任务同步待办，随时接管差事，检查、合并或推送执行结果。
- 团队负责人可使用 Claude Code、Codex 或 Pi，每个会话可单独选择模型和思考强度。通过 ACP 接入 OpenCode、Antigravity CLI、CodeBuddy Code 及自定义客户端的功能仍处于实验阶段。
- 本地引擎可继承负责人的系统提示词和全局规则，向团队成员委派任务或跨团队协作。切换团队引擎只影响新会话。
- 支持通过 `ManageRule` 保存长期指令，为 Streamable HTTP MCP 服务配置自定义请求头，并通过预览地址访问 Agent 启动的开发服务。
- 可在 Agents 标签页查看委派进度，使用 `/cancel` 列出或停止运行中的任务。

### 变更

- 默认服务端口恢复为 57647。使用 57689 的用户请更新已保存的地址和隧道配置。
- 新建的周期任务默认关闭渠道通知，可为每个任务单独设置。
- 聊天中自动折叠较长的用户消息，运行指示移至停止按钮。移除任务分类功能和工作区的预览标签页。

### 修复

- 命令以非零状态退出时保留输出，停止回复时保留末尾内容。
- 修复项目和工作区状态丢失，以及发送首条消息前负责人模型和技能解析异常的问题。
- 加载所有分页的 MCP 工具，并在 MCP 配置变更后刷新运行中 Agent 的工具列表。

## [0.6.0-rc.3] - 2026-12-29

### Added

- Connect to Streamable HTTP MCP servers and configure custom request headers in the Web Console.
- Choose the local CLI model and reasoning effort for each chat, even before the first message.

### Changed

- Local engines now receive the team leader’s system prompt and global rules and can delegate to team members. They still use their own skills and MCP servers.
- Team settings now clarify that changing the engine affects only new chats. Existing chats keep their current engine.
- Active agents refresh their tools when MCP server settings change. SoloQueue saves `mcp.json` with owner-only permissions on Unix.

### Fixed

- MCP clients now fetch every page of the tool list and retry failed connections on the next request after a 60-second cooldown.

### 新增

- 支持在 Web 控制台接入 Streamable HTTP MCP 服务并配置自定义请求头。
- 支持为每个会话单独选择本地 CLI 的模型和思考强度，发送首条消息前即可设置。

### 变更

- 本地引擎现在会收到团队负责人的系统提示词和全局规则，可将任务委派给团队成员，仍使用自身的技能和 MCP 服务。
- 团队设置中明确提示，切换引擎仅对新会话生效，已有会话继续使用原引擎。
- 修改 MCP 服务配置后，运行中的 Agent 会刷新工具列表。Unix 系统上保存的 `mcp.json` 仅允许文件所有者读写。

### 修复

- 修复 MCP 工具列表分页时只加载第一页的问题。连接失败后，客户端会在 60 秒后的下一次请求中重试。

## [0.6.0-rc.2] - 2026-12-25

### Added

- Team leaders can run chats, delegated tasks and errands on local Claude Code, Codex or Pi CLIs.
- Experimental ACP support for OpenCode, Antigravity CLI, CodeBuddy Code and custom ACP-compatible CLIs.
- Configure local engines, check their availability and select models in the Web Console.
- Teams using local engines can delegate tasks to other teams. Cross-team collaboration can be disabled per team.
- Start chats without selecting a project from the sidebar.

### Changed

- Active delegations are grouped by batch, with history and details available on demand.
- Local engines use their own instructions without inheriting the team leader's system prompt.

### Fixed

- `settings.yaml` is no longer reloaded half-written.
- Local model and ONNX Runtime downloads retry temporary failures.
- Agents keep the `Preview` tool after a settings change.
- Idle CLI sessions are evicted in the correct order on Windows.

### 新增

- 团队负责人可使用本机的 Claude Code、Codex 或 Pi 执行直聊、委派任务和差事。
- 实验性支持 ACP 协议，内置 OpenCode、Antigravity CLI 和 CodeBuddy Code，也可接入其他兼容 ACP 的 CLI。
- 支持在 Web 控制台配置本地引擎、检测可用性和选择模型。
- 使用本地引擎的团队支持跨团队委派，可按团队关闭跨团队协作。
- 支持从侧边栏直接发起不关联项目的对话。

### 变更

- 进行中的委派任务按批次分组，支持按需查看历史记录和任务详情。
- 本地引擎使用自身的指令，不再继承团队负责人的系统提示词。

### 修复

- 不再加载只写了一半的 `settings.yaml`。
- 下载本地模型和 ONNX Runtime 遇到临时故障会自动重试。
- 修改设置后，Agent 不再失去 `Preview` 工具。
- 修复 Windows 下空闲 CLI 会话淘汰顺序异常的问题。

## [0.6.0-rc.1] - 2026-12-23

### Added

- Learned rules: the assistant saves your standing instructions with `ManageRule` and applies them every turn.
- Errands: hand agents a list of work, from the sidebar or with `manage_errands`.
- Errands run automatically within working hours, each in its own git worktree and branch.
- Take over an errand by sending a message or pressing Stop; merge, push or remove its worktree from its details.
- Projects have an optional worktree setup command.
- An errand dispatcher assigns new errands, answers agents' questions and asks you only when needed.
- Scheduled tasks can sync todos from other lists into errands with `sync_errands`; see docs/errands.md.
- Previews: open dev servers run by agents at `p-<id>` addresses; see docs/preview.md.
- Delegated agents are listed above the chat input, with live streams in the new **Agents** tab.

### Changed

- The errand dispatcher splits large errands into independent parts under the original errand.
- The default server port is 57647 again; update saved URLs and tunnels that use 57689.
- The console rejects state-changing requests from other websites.
- Chat sessions stay under the project they were started in after a restart.
- `Remember` no longer saves instructions about the assistant's own behaviour.
- Empty project directories and repositories without commits can take errands.
- The Teams agent list shows model display names; model ids can no longer be edited after creation.
- A relative `working_directory` in `Bash` resolves against the session's working directory.
- Slash commands work the same in the Web Console and all message channels, and `/l0`–`/l3` are removed; see docs/slash-commands.md.
- `/cancel` lists running work and can cancel one item or all.
- `/myid` answers users who are not on the allowlist in WeChat, WeCom and Telegram.
- Scheduled task, errand and delegation prompts are no longer treated as commands.
- `/clear` and `/compact` are refused while the session is busy.
- Scheduled tasks can choose whether to send results to a message channel; new recurring tasks do not by default.

### Fixed

- Stopping a reply no longer loses its last words.

### 新增

- 习得规则：助手用 `ManageRule` 保存你的长期要求，每轮对话都生效。
- 差事：在侧边栏或通过 `manage_errands` 把工作清单交给智能体。
- 差事在工作时间内自动执行，各用独立的 git worktree 和分支。
- 发消息或按停止即可接手差事；在详情中可合并、推送或删除 worktree。
- 项目可设置 worktree 初始化命令。
- 差事调度员会分配新差事、回答智能体的问题，必要时才询问你。
- 定时任务可用 `sync_errands` 把其他清单的待办同步为差事，见 docs/zh/errands.md。
- 预览：通过 `p-<id>` 地址打开智能体运行的 dev server，见 docs/zh/preview.md。
- 输入框上方列出委派的智能体，新增的「Agents」标签显示实时流。

### 变更

- 差事调度员会把大的差事拆成独立部分，归在原差事下。
- 默认端口恢复为 57647；使用 57689 的地址和隧道需要修改。
- 控制台拒绝来自其他网站的修改类请求。
- 重启后，聊天会话仍显示在创建时所属的项目下。
- `Remember` 不再保存关于助手自身行为的要求。
- 空项目目录和没有提交的仓库可以承接差事。
- 团队的智能体列表显示模型名称；模型创建后不能再修改 ID。
- `Bash` 的相对 `working_directory` 以会话工作目录为准。
- 斜杠命令在 Web 控制台和各消息渠道中行为一致；移除 `/l0`–`/l3`，见 docs/zh/slash-commands.md。
- `/cancel` 会列出运行中的任务，可取消其中一项或全部。
- 微信、企业微信和 Telegram 中，不在白名单的用户也能使用 `/myid`。
- 定时任务、差事和委派的提示词不再被当作命令。
- 会话忙时拒绝 `/clear` 和 `/compact`。
- 定时任务可设置是否把结果推送到消息渠道；新建的周期任务默认不推送。

### 修复

- 停止回复时不再丢失最后几个字。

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
