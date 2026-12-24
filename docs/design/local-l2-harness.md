# 本地 L2 harness：用 Claude Code、Codex、Pi 执行 L2

> 状态：里程碑 1–5 已实现（Claude Code、Codex、Pi 的原生 driver，通用 ACP driver 与 OpenCode、Antigravity CLI、CodeBuddy Code，界面）；ACP 为实验性 · 2026-12-24
> 范围：harness 与 SoloQueue 在同一台机器上。

## 1. 目标与边界

一个 Team 的 L2 可以选择由谁执行：SoloQueue 内置引擎，或本机已安装的 harness。选定后，直聊、L1 委派和差事都由它执行，用户看到的会话、进度、停止和历史保持一致。

| 第一期要做 | 第一期不做 |
|---|---|
| Claude Code、Codex、Pi | L1、L3、差事 Dispatcher 使用 harness |
| L2 直聊（多轮、重启后续接） | 同一会话中途更换 harness |
| L1 委派、L2 之间求助 | 定时任务（仍用内置引擎，界面需写明） |
| 差事（worktree、`report_errand`） | 逐次权限审批 |
| 内置 OpenCode、Antigravity CLI、CodeBuddy Code，其他 ACP harness 通过配置接入（实验性） | 代用户安装或登录 harness |

## 2. 核心决定

| 决定 | 选择 | 理由 |
|---|---|---|
| 接入位置 | 在 `Agent` 内替换执行循环，不新增一种 Agent | Session、Registry、Supervisor、看门狗和差事都依赖具体类型 `*agent.Agent`，替换循环改动最小 |
| Claude Code、Codex、Pi | 各写一个原生 driver | 直接运行用户的 CLI，不需要 Node 适配器；系统提示词、续接和用量都有原生支持 |
| 其他 harness | 一个通用 ACP driver | OpenCode、Gemini 等自带 ACP，不必逐个适配 |
| SoloQueue 能力 | 经 MCP 提供给 harness | 三家都支持 MCP，不必靠解析输出文本 |
| 上下文 | harness 自己管理和压缩 | SoloQueue 只保存显示用的记录，不向 harness 重发历史 |
| 配置位置 | Team leader 的 Agent 模板 | 与现有的 leader 模型配置一致 |
| 失败处理 | 不自动改用内置引擎，不自动重跑 | 文件可能已被修改；换引擎也会改变费用和行为 |

### 为什么前三家不走 ACP

三家 CLI 都没有内置 ACP，需要另装适配器：多一层进程和版本依赖，适配器还默认使用自带的 CLI 副本；`pi-acp` 不会把 MCP 服务器传给 Pi。代价是要维护三份协议解析。Multica 对这三家也使用原生协议，见第 3.2 节。

### 为什么不把 harness 当成一个模型

`LLMClient` 的约定是「返回工具调用，由 SoloQueue 执行」，而 harness 自己执行工具。套进 `LLMClient` 会让工具重复执行，或者看不到工具过程。

### 为什么不让 L2 用 Bash 调用 `claude -p`

这样不用开发，但多一层模型转述和费用，而且没有流式进度、可靠的停止和多轮续接。

## 3. 依据

### 3.1 里程碑 0：本机实测

2026-12-24 在 macOS 上，用临时 git worktree 测试。Codex 和 Pi 使用真实模型；当时 Claude CLI 未登录，表中结果来自真实的 `claude` 程序连接脚本化的假模型接口。登录后已用真实模型（Sonnet）在控制台补测直聊：写文件、停止长命令、重启后续接均正常。里程碑 2 完成后又补测了差事（从领取到提交、报告完成）、L1 委派、`Preview` 和 `Remember`，均正常。里程碑 3 完成后，用真实的 Codex 和 Pi 走通了差事、L1 委派、停止和重启后续接。

| 检查项 | Claude Code 2.1.358 | Codex 0.178.0 | Pi 1.10.0 |
|---|---|---|---|
| 接口 | `claude -p`，双向 `stream-json` | `codex app-server`（experimental） | `pi --mode rpc` |
| 写文件、在 worktree 提交 | ✓ | ✓，`workspace-write` 下可用 | ✓ |
| 联网 | ✓ | 默认 DNS 失败；开启 `network_access` 后 ✓ | ✓ |
| 调用 SoloQueue MCP 工具 | ✓，需答复权限请求 | ✓，需答复 `mcpServer/elicitation/request` | ✓，需设 `exposure: "direct"` |
| Team 规则生效，续接后仍有效 | 已传入模型 | ✓ | ✓ |
| 新进程按 ID 续接 | ✓ | ✓ | ✓ |
| 由宿主答复权限请求 | ✓，`--permission-prompt-tool stdio` | ✓，沙箱外写入会请求提权 | 无权限请求 |
| 取消后本轮结束 | 0.1 秒 | 0.1 秒 | 0.1 秒 |
| 取消后命令也停止 | ✓ | **✗，命令继续运行** | ✓ |
| 关闭 stdin 后正常退出 | ✓ | ✓，并清理残留命令 | ✓ |
| SIGTERM 会清理正在运行的命令 | ✓ | ✓ | ✓ |
| 直接 SIGKILL 进程组 | **留下孤儿命令** | **留下孤儿命令** | **留下孤儿命令** |

其他发现：

- Claude 启动后台任务时先返回一个 `result`，任务完成后自动再跑一轮，返回第二个 `result`。
- Claude 登录失效时，`result` 的 `subtype` 仍是 `success`，但 `is_error` 为 `true`。必须以 `is_error` 判断成败。
- 用户的 Claude hook 会先改写命令，再检查禁止规则。例如 rtk 把 `curl` 改成 `rtk curl` 后，`Bash(curl *)` 的禁止规则失效，写成 `Bash(rtk curl *)` 才有效。这是用户配置的结果，SoloQueue 不处理。
- Codex 会把会话所在的仓库写入用户 `~/.codex/config.toml` 的信任列表。
- Pi 会加载用户的 Skill 和扩展。同样的小任务，Pi 因额外的待办操作用了 57 秒，Codex 用了 21 秒；两者模型不同，不能直接比较。
- 以环境变量标记查找进程不可行：测试中的 `/bin/zsh` 和 `/bin/sleep` 都读不到标记。

**OpenCode 2.6.7（`opencode acp`，2026-12-24 实测）**：握手声明支持 `session/load`、`session/resume`、`session/delete`，模型和思考强度通过 `configOptions` 提供；`session/new` 后可以切换模型和 effort。用真实模型走通了工具调用、子 Agent、停止、续接、图片和一次性会话删除，也验证了 SoloQueue 的 MCP 工具和跨团队委派。停止后 1.4 秒内结束，命令退出，会话还能继续。**Antigravity CLI 1.5.20（`agy acp`，2026-12-24 实测）与 CodeBuddy Code 2.191.6（`codebuddy --acp`，2026-12-24 实测）**：两者都已作为内置 ACP harness 显示在设置页，可填写路径、检测版本和模型列表；实测了初始化、`session/new`、模型/思考强度切换（`session/set_config_option`），未发送真实模型消息。两者都不支持 `session/delete`，所以委派任务等一次性会话暂时无法在对方存储中删除。

其他发现：

- OpenCode 2.3 起子 Agent 一律在后台运行，长命令也可能在 `session/prompt` 的响应之后继续。它们结束时 OpenCode 会唤醒模型，再给出真正的最终回答；ACP 没有额外的「本轮结束」信号，所以驱动要等后台子 Agent（`opencode/session/child_update`）和后台命令（`tool_call_update` 里的 shell PID）都结束，再用 OpenCode 私有的 `_session/steering` 探测模型是否仍在运行，静默 2 秒后才算结束。
- ACP 的 `mcpServers` 在 OpenCode 里只能给模型生成的脚本（Code Mode）使用，SoloQueue 无法把工具调用对应回具体工具；因此 OpenCode 改用进程级的 `OPENCODE_CONFIG_CONTENT` 注入 MCP 服务器，保留用户已有配置，密钥仍只放在环境变量里。
- OpenCode 一轮只在响应里上报一次用量（上下文大小），拿不到每一步的缓存命中，因此标记为缓存未知。

### 3.2 参考 Multica

[Multica](https://github.com/multica-ai/multica) 的 Go daemon 已支持二十多种本地 harness。以下结论来自阅读提交 `75449ef` 的源码，没有运行：

| Multica 的做法 | 本方案 |
|---|---|
| 统一的 `Backend.Execute`，返回消息流和唯一的最终结果 | 采用，对应 `Driver` 和 `Conversation` |
| Claude、Codex、Pi 用原生协议；Kimi、Kiro、Hermes 等用 ACP | 采用 |
| 结束的 Claude、Codex 进程保留 15 分钟供续聊，最多 8 个 | 采用，见第 7 节 |
| 只有确认续接被拒绝、且没有执行过工具，才自动新建会话重试 | 采用，见第 7 节 |
| 静默上限从 5 分钟调到 30 分钟，再到 2 小时，因为误杀过正常任务 | 放宽看门狗，见第 7 节 |
| 只杀进程组不够：Claude 的 Bash 会为每条命令新建进程组 | 实测三家都是如此；先 SIGTERM，见第 7 节 |
| 自动同意权限；Claude 使用 `bypassPermissions` | 自动同意，但不绕过用户的禁止规则 |
| 禁用 `AskUserQuestion`，因为无界面时会得到空回答 | 采用 |
| 把规则写进工作目录的 `CLAUDE.md`、`AGENTS.md` | **不采用**：直聊的工作目录是用户的项目，改用启动参数 |
| 让 harness 通过 shell 调用 `multica` CLI 汇报 | **不采用**：改用 MCP，不受 shell 沙箱断网影响 |

Multica 的许可证在 Apache 2.0 之外另有附加条件，所以只参考设计，不复制代码。

## 4. 总体结构

```text
直聊 / 差事 ─> Session ─┐
                        ├─> Agent（mailbox、取消、看门狗、事件）
L1 delegate ─> Adapter ─┘        │
                        ┌────────┴─────────┐
                  内置 streamLoop      harness Runner
                                           │ stdio
                              ┌────────────┴───────────┐
                 原生 driver（三个）             ACP driver
                              │                        │
                    claude / codex / pi         opencode、gemini 等
                              └──────────┬─────────────┘
                                         │ MCP（stdio）
                              soloqueue __internal_harness_mcp
                                         │ 127.0.0.1 + token
                                    SoloQueue 工具
```

### 4.1 执行引擎

直聊和委派分别经过 `runOnceStreamWithHistory` 和 `AskStream`。两处都会分流到 harness，定时任务除外；mailbox、取消、恢复和事件转发都沿用原有代码。

```go
// internal/harness：Agent 调用它执行一轮。直聊和差事由 Session 实现，委派由 internal/agent/harness_task.go 实现
type Engine interface {
    Name() string
    RunTurn(ctx context.Context, turn Turn, sink func(Event)) (Result, error)
}

// 每个 harness 实现一个 driver
type Driver interface {
    Open(ctx context.Context, spec SessionSpec, procs *Processes) (Conversation, error) // 新建或续接
    Check(ctx context.Context, path string, procs *Processes) ([]Model, error)          // 确认已登录，列出模型
}

type Conversation interface {
    Prompt(ctx context.Context, in Input, sink func(Event)) (Result, error) // 取消 ctx 即停止本轮
    Alive() bool
    Close() error
}
```

`Check` 只握手和查询，不发送消息，不消耗额度。`drivers.Check` 在此之上查找程序、读取 `--version`，得出状态：可用、未安装、未登录或检测失败。

### 4.2 会话 ID 必须绑定对话，不能绑定 Agent

`LocateIdleInWorkDir` 可能让 L1 的委派复用一个空闲的 L2 直聊 Agent。内置引擎没有问题，因为委派走 `AskStream`，不带直聊历史。但如果 harness 会话挂在 Agent 上，委派内容就会混进用户的聊天。

| 入口 | harness 会话 |
|---|---|
| `AskStreamWithHistory`（直聊、差事） | 持久会话，ID 存在该 L2 会话的 `meta.json` |
| `AskStream`（委派、求助） | 每次新建，结束即关闭，不写入 `meta.json`，Claude 也不保存它（`--no-session-persistence`） |

`SessionMeta` 新增：

```json
"harness": {"id": "claude", "external_session_id": "…", "model": "opus", "effort": "high"}
```

`harness.id` 在创建会话时确定。以后修改 Team 配置只影响新会话；已有会话（包括没有此字段的旧会话）按原来的方式继续。

`/clear`、回退和删除消息会改变可见历史，而 harness 无法同步修改自己的上下文，所以都会丢弃 `external_session_id`。下一条消息新建外部会话，并附上最近的可见对话（最多 40 KB）；`/clear` 之后没有内容可附。

## 5. 对话与事件

### 5.1 事件映射

| harness 事件 | SoloQueue 事件 |
|---|---|
| 文本、思考增量 | `ContentDeltaEvent`、`ReasoningDeltaEvent` |
| 工具开始、结束 | `ToolExecStartEvent`、`ToolExecDoneEvent` |
| 工具之后又开始输出 | `IterationDoneEvent`，`Iter` 加一 |
| 本轮结束 | `DoneEvent` |
| 协议错误、进程退出 | `ErrorEvent` |

- 工具名尽量映射为现有的 `Bash`、`Read`、`Edit`、`Write`、`Grep`，以复用界面；无法识别时保留原名。
- 每一步都要像内置引擎的 `postIteration` 一样，把助手消息、工具调用和结果写入 `ContextWindow`。timeline 由它的 push hook 写入，不写就会在刷新后丢失历史。
- harness 内部的子 Agent 只作为普通工具显示，不登记为 SoloQueue 的 L3。

**何时算结束**，各家不同，判断错会截断回答：

| Harness | 结束信号 |
|---|---|
| Claude Code | `result`，且没有仍在运行的后台任务。后台任务完成后会再产生一个 `result`，以最后一个为准 |
| Codex | `turn/completed`。其他线程（子 Agent）的通知只算活动 |
| Pi | `agent_settled`。`agent_end` 之后仍可能重试或压缩 |
| ACP / OpenCode | 通用 CLI 是 `session/prompt` 的响应；OpenCode 在后台子 Agent 或命令结束后还会唤醒模型再答一轮，驱动等后台工作结束且模型静默后才算结束 |

写入 prompt 和读取输出必须并行，否则两边的管道都写满时会死锁。

Codex 不标明一次模型调用从哪里开始，由 driver 推断：每次用量上报，以及工具之后的文本，都开始新的一步。

### 5.2 上下文窗口

使用 harness 时，`ContextWindow` 只是显示记录：

- 不配置 Compactor，也不做溢出检查。否则 SoloQueue 会花钱压缩一份没人使用的历史，甚至误报溢出。
- 用量显示采用 harness 上报的数值；没有上报就显示「未知」，不估算。
- `/compact` 和切换模型明确提示不支持。

代价：长期记忆目前会从压缩总结中提取内容，harness 会话没有这条途径，只能靠模型主动调用 `Remember`。

### 5.3 忙碌时的新消息

第一期统一处理：消息留在现有的 pending 队列，本轮结束后作为下一轮发送。内置引擎会在工具调用之间插入消息，这里做不到，界面应显示「将在本轮结束后处理」。Codex（`turn/steer`）和 Pi（`steer`）支持中途插话，以后可按能力开启；Claude 没有对应请求，Multica 用 hook 绕行，暂不考虑。

## 6. 提示词与 SoloQueue 工具

### 6.1 提示词

不能直接发送现有的 L2 系统提示词，它描述的是 SoloQueue 自己的工具和 L3 委派规则。为 harness 单独组装一份：

1. 名称和运行方式：回复给用户，还是完成一次委派任务。
2. 当前工作目录；差事再加上工作区和提交要求。
3. 可用的 SoloQueue MCP 工具及使用时机。

不发送负责人模板的正文：它为协调团队成员而写（如「把任务分给成员」），而 harness 无法调用成员。需要 harness 遵守的规则应写在项目的 `AGENTS.md` / `CLAUDE.md` 或 CLI 自己的配置中。

不发送 `AGENTS.md` 和 `CLAUDE.md`，由 harness 自己读取。传入方式：

| Harness | 方式 |
|---|---|
| Claude Code、Pi | `--append-system-prompt` |
| Codex | `thread/start` 的 `developerInstructions` |
| ACP | 没有标准字段，放在首轮消息开头 |

负责人模板之外，Assistant 为某次委派附带的专用说明仍会发送。

提示词要求 harness 等后台任务完成后再结束回复，且不要把服务留在后台运行；需要服务时用 `Preview`。

Team 配置的 Skill 和 `mcp_servers` 第一期不传给 harness，它使用自己的配置。Team 设置页须写明这一点。

### 6.2 MCP 工具

隐藏子命令 `soloqueue __internal_harness_mcp` 作为 stdio MCP 服务器由 harness 启动。它只在 harness 和主进程之间转发数据，协议和工具都在主进程中处理（`internal/harness/mcpbridge`）。工具直接使用该 Agent 已注册的实例，因此记忆范围、差事绑定等限制与内置引擎相同。选 stdio 是因为各家都支持；ACP 也只强制要求 stdio，HTTP 是可选能力。

| 工具 | 直聊 | 委派 | 差事 |
|---|---|---|---|
| `RecallMemory`、`Remember` | 按现有 `MemoryPolicy` | 按现有 `MemoryPolicy` | 按现有 `MemoryPolicy` |
| `Preview` | ✓ | ✓ | ✓ |
| `report_errand` | | | ✓ |
| `delegate`（其他 Team） | ✓ | 仅由其他 Team 发起时 | ✓ |

- **不提供** Bash、Read、Edit 等工具，harness 自带。
- **不提供**自己的成员：Team 内部的分工由 harness 自带的子 Agent 完成。`delegate` 只能找其他 Team，见 6.3。
- 每个会话或委派任务一个随机 token，经环境变量传入，不出现在命令行中；会话关闭或任务结束即失效。服务只监听 `127.0.0.1`。
- 差事 ID、工作目录和记忆范围由服务端按 token 确定，不接受模型传入。
- 调用必须对应一个正在执行的轮次，并使用该轮次的 `ctx`；否则拒绝。

注册方式都不修改用户的配置文件：

| Harness | 方式 |
|---|---|
| Claude Code | `--mcp-config` |
| Codex | `thread/start` 的 `config` |
| Pi | 用 `--extension` 加载一个临时生成的小扩展，密钥仍只在环境变量中；调用 `pi.registerMcpServer`，并设 `exposure: "direct"`；需要 Pi 0.99.0 以上 |
| ACP | 通用 CLI 用 `session/new` 的 `mcpServers`；OpenCode 改用 `OPENCODE_CONFIG_CONTENT` 注入（ACP 的 MCP 只在其 Code Mode 脚本中可用），保留用户配置，密钥仍经环境变量传递 |

### 6.3 委派给其他 Team

harness 通过 MCP 工具 `delegate` 委派给其他 Team 的负责人，等待并取回最终回复。它复用内置引擎的委派工具，所以会话中的委派卡片、停止、循环检查和最多两层的限制都相同。与内置引擎的区别：

- 只能选择其他 Team，不提供自己的成员和动态 Worker。
- 对方使用自己的模型，不继承 harness 的模型。
- 委派记录要对上 harness 上报的工具调用。MCP 请求不带调用 ID，因此按工具名和参数匹配（`harness.ClaimCall`）。
- 三家 CLI 的工具时限都设为 2 小时。其他 SoloQueue 工具由工具桥限制为 10 分钟。

`harness.cross_team` 控制本 Team 与其他 Team 是否互相可见，双向生效，只对使用本机引擎的 Team 有意义：

- 省略（默认打开）：双方都能看到对方并互相委派，无论对方用内置引擎还是本机引擎。
- `false`：本 Team 看不到其他 Team，不提供 `delegate`；其他 Team 的提示词不列出它，委派给它会被拒绝。
- 已打开的会话从下一轮起按新设置执行；内置引擎的提示词在新会话中才更新列表，但旧会话委派给已隐藏的 Team 同样会被拒绝。
- Assistant 不受影响，始终可以委派给每个 Team。

与内置引擎相同，Assistant 新建的委派任务不能继续向外委派。

## 7. 进程、取消与恢复

| 场景 | 处理 |
|---|---|
| 启动 | 首次发消息时启动；独立进程组，工作目录为会话目录 |
| 空闲 | 直聊进程保留 15 分钟，全局最多 8 个，超出时关闭最久未用的；下次按 ID 续接。模型、目录或提示词有变时不复用 |
| 用户停止 | 发送协议取消，5 秒内未结束则按下文清理。Codex 取消后总是关闭进程，否则命令会继续运行；OpenCode 有后台任务时直接关闭进程（取消不会结束后台任务）；下次按 ID 续接 |
| harness 崩溃 | 本轮报错并提示文件可能已改；下一轮续接，不自动重跑 |
| SoloQueue 正常退出 | 关闭全部 harness |
| SoloQueue 崩溃后残留 | 在 `<工作目录>/harness/processes/` 记录 PID 和启动时间，下次启动核对两者后再清理，避免误杀 |
| 续接被明确拒绝 | 本轮还没执行过工具时，新建会话并附上最近的可见对话，同时在聊天中说明部分上下文已丢失；否则报错 |
| 断网、限流、登录失效 | 报错并保留会话 ID，不当作续接失败 |

**清理顺序**：

1. 先记录 harness 的全部后代进程及其进程组。父进程退出后，这层关系就查不到了。
2. 关闭 stdin 并发送 SIGTERM，等待最多 5 秒。三家都会自行清理正在运行的命令。
3. 仍有残留时，核对 PID 和启动时间，再对记录中的进程发送 SIGKILL。

不能一开始就对进程组发送 SIGKILL：命令在各自的进程组里，会变成孤儿。harness 自己崩溃时同样会留下孤儿，所以运行期间每次工具开始后都要更新后代记录。主动脱离父进程的程序仍可能遗漏。

**看门狗**：现有默认值是 15 分钟无进展即中止，对 harness 偏短。每轮登记一个操作，静默上限 30 分钟；每个工具调用再登记一个子操作，上限 2 小时。两者都用现有的 `runwatch.Policy.OrphanIdle` 设置，不改内置引擎的默认值。只有文本、思考和工具事件算进展，进程存活不算。

**并发**：不增加新的目录锁。现在两个 L2 也可能同时修改同一目录，差事已用 worktree 隔离。

## 8. 权限与账号

### 8.1 权限

内置 L2 目前没有逐次审批。第一期保持同样的信任级别：收到权限请求时自动同意这一次。

- 不写入长期授权，不使用 `bypassPermissions` 等跳过权限的模式。
- 用户在 harness 中配置的禁止规则仍然有效。
- Claude 用 `--disallowedTools AskUserQuestion` 关闭提问工具；其他 harness 的提问请求返回拒绝。提示词要求它直接在回复中提问，差事则使用 `report_errand(blocked)`。
- Codex 的权限请求只同意当前这次或本轮；MCP 请求只同意工具调用的确认，其他表单一律拒绝。
- Pi 没有内置的权限确认，会直接执行。扩展弹出的对话框一律按取消答复。是否信任项目沿用用户在 Pi 中的决定。
- ACP 的权限请求只选择 `allow_once`，不选择长期授权；其他请求返回取消。
- Antigravity CLI 的登录命令是 `agy acp --login`；CodeBuddy Code 运行 `codebuddy` 后在交互界面登录。
- 首次启用时提示：harness 以当前用户的权限运行，工作目录不是沙箱。

**Codex 沙箱**：使用 `workspace-write`、`network_access: true` 和 `on-request`。实测可以在 worktree 中提交，也能联网，不需要完全访问。Multica 因 openai/codex#10390 在 macOS 上改用完全访问，但 0.178.0 没有重现这个联网问题。

写工作目录以外的位置时，Codex 会请求提权。第一期自动同意，所以沙箱主要用来留下记录，不能当作安全边界。

**信任列表**：Codex 会为差事的仓库写入信任记录。SoloQueue 不修改用户的 Codex 配置，首次启用时说明这一点。

### 8.2 账号与环境变量

- 只启动用户自行安装并登录的原版 CLI。SoloQueue 不提供登录入口，不读取或保存凭据。Anthropic 的条款禁止第三方经手 Claude 登录凭据。
- 未登录时，提示用户在终端运行相应的登录命令。Codex 在发送消息前先查询登录状态，否则要经过多次重试才会报错。
- 如果环境中有 `ANTHROPIC_API_KEY` 等变量，harness 可能改用 API 计费。检测到时在设置页提示，不静默删除。
- 启动时移除 `CLAUDECODE`、`OPENCODE_SESSION_ID` 等内部变量，避免 harness 误以为自己是嵌套运行。自定义 ACP CLI 没有已知的登录命令，未登录时只报告协议错误。
- 用量记录 harness 上报的 token，单独标注来源，不按 SoloQueue 的价格表计算费用。

## 9. 配置与界面

全局配置放在 `settings.yaml`，都可省略：

```yaml
harnesses:
  claude:
    path: /opt/homebrew/bin/claude   # 默认从 PATH 查找
  codex: {}
  pi: {}
  opencode: {}                       # 内置，实验性；可填写 path
  agy: {}                            # 内置 Antigravity CLI，实验性；可填写 path
  codebuddy: {}                      # 内置 CodeBuddy Code，实验性；可填写 path
  custom:                            # 自定义 ACP harness（实验性）
    type: acp
    command: [custom, --acp]
```

只有内置的六个引擎可以在「设置 → 本机引擎」中修改程序路径；在 `settings.yaml` 添加的 ACP CLI 显示启动命令，只能在那里修改。

Team leader 模板：

```yaml
is_leader: true
model: tencent:deepseek-v4.1-flash-th   # 内置引擎使用，保留
harness:
  id: claude        # 省略即为内置引擎
  model: opus       # 省略则使用 harness 默认值
  effort: high
  cross_team: false   # 与其他 Team 互不可见；省略即互相可见
```

harness 的模型和 effort 不使用 SoloQueue 的 `provider:id`，两者不能混用。只有 leader 模板可设置 `harness`，其他模板中的设置会被忽略并记录警告。

SoloQueue 从服务进程的 PATH 查找 CLI。以服务方式启动时 PATH 可能不同于终端，找不到时提示填写 `path`。

| 界面 | 改动 |
|---|---|
| 设置 → 本机引擎 | 状态、版本、程序位置、可用模型、重新检测；可填写内置引擎的程序路径；OpenCode、Antigravity CLI、CodeBuddy Code 标为实验性；`settings.yaml` 添加的 CLI 只显示启动命令 |
| Team 设置 → 负责人 | 执行引擎、模型、effort 选择，列表来自检测结果；「跨团队委派」开关（双向）；选了本机引擎后，内置模型可留空 |
| 会话 | 输入框下方的模型选择器换成引擎标识，显示引擎、模型和 effort |
| 委派详情 | Agent 运行期间显示引擎名 |

会话创建后，引擎、模型和 effort 只读，要修改就新建会话。还没有消息的会话跟随 Team 当前的选择。

| 接口 | 用途 |
|---|---|
| `GET /api/harnesses` | 引擎列表、配置的路径、会改变计费方式的环境变量名 |
| `PUT /api/harnesses/{id}` | 设置程序路径，空值恢复自动查找；路径无效时拒绝 |
| `POST /api/harnesses/{id}/check` | 检测；可用结果缓存 10 分钟，`?refresh=1` 重新检测 |

## 10. 代码改动

| 位置 | 改动 |
|---|---|
| `internal/harness/`（新） | 接口、检测、进程管理、事件映射、假 driver |
| `internal/harness/{claude,codex,pi}/`（新） | 三个原生 driver；Pi 另带 MCP 扩展 |
| `internal/harness/wire/`（新） | 三个 driver 共用的 JSON 行进程、请求应答、停止和一轮的事件状态 |
| `internal/harness/harnesstest/`、`drivers/`（新） | 假 CLI，以及三家共用的行为测试 |
| `internal/harness/acp/`（新） | 通用 ACP driver；OpenCode 的后台任务等待和 MCP 配置注入；Antigravity CLI、CodeBuddy Code 的内置定义 |
| `internal/harness/mcpbridge/`（新） | 工具桥和 token |
| `internal/agent/{stream,harness_turn}.go` | 分流到 `harness.Engine`，记录每一步 |
| `internal/agent/factory.go` | 模板字段；按 harness 组装提示词，跳过 LLM 模型解析 |
| `internal/prompt/`、`internal/team/store/` | 两处 `AgentFrontmatter` 都要加字段，否则界面保存时会丢失 |
| `internal/session/builder.go` | `BuildL2` 按 meta 选引擎；不配置 Compactor；定时任务清除 harness |
| `internal/session/` 其他 | meta 字段、`/clear`、`/compact`、续接 |
| `internal/config/`、`internal/server/`、`web/` | 配置、状态 API 和界面 |
| `cmd/soloqueue/main.go` | `__internal_harness_mcp` 子命令 |

L1 委派时会复制 leader 模板并设 `IsLeader=false`，所以运行时应判断 `Harness` 字段，不能判断 `IsLeader`。任务分类、会话命名等后台工作仍使用 SoloQueue 的模型，因此仍需配置一个默认模型。

不需要修改数据库 schema。

## 11. 实施顺序

| 里程碑 | 内容 | 完成标准 |
|---|---|---|
| 0. 验证 | 已完成，见 3.1 | 三家都能对话、调用工具、停止和续接 |
| 1. Claude 直聊 | 已完成：引擎分流、Claude driver、历史、停止、续接 | 重启后能继续对话；停止后无残留进程 |
| 2. 委派与差事 | 已完成：一次性会话、MCP 工具 | 一个差事能从领取做到提交并报告完成 |
| 3. Codex 与 Pi | 已完成：两个原生 driver | 三家通过同一套行为测试 |
| 4. 界面 | 已完成：设置页、Team 选择、会话标识、文档 | 不改文件即可启用 |
| 5. ACP | 已完成：通用 driver，验证 OpenCode | 标为实验性；用真实 OpenCode 走通直聊、工具、停止和重启续接 |

已知限制：

- 定时任务仍使用内置引擎，即使 Team 已配置 harness。
- ACP 和 OpenCode 仍为实验性：只支持协议 v1；自定义 ACP CLI 只按协议标准能力工作，未逐个实测，版本和登录状态无法预检。OpenCode 的后台任务判断依赖其当前扩展事件和 `_session/steering` 行为，版本变化可能导致本轮提前结束。
- 委派任务没有 `Remember` 和 `RecallMemory`，与内置引擎相同。
- 委派结束后，详情中不再显示引擎名。
- 使用 harness 的 Team 不调用自己的成员，内部分工由 harness 自带的子 Agent 完成。
- 委派给其他 Team 时，一次最多等待 2 小时。
- Claude 在后台启动不会退出的服务时，本轮不会结束，需要手动停止。提示词已要求避免，但不能保证。
- Codex 每次停止后都要重新启动进程，下一轮会稍慢。
- Pi 低于 0.99.0 时无法接入 SoloQueue 工具，会报错并提示升级。
- 停止时尚未完成的工具调用不写入历史，刷新后看不到。
- 不显示生成速度：CLI 会分批输出文字，从外部无法测准。
- 执行详情中的「LLM 调用」只统计 SoloQueue 自己的请求（如任务分类），不含 harness 的调用；harness 的用量只计入会话，不进入使用统计页。

## 12. 验收标准

1. 未配置 harness 的 Team，行为和提示词与现在完全一致。
2. 直聊连续三轮有上下文，重启 SoloQueue 后仍能继续。
3. L1 委派复用空闲的直聊 Agent 时，两边的 harness 上下文互不可见。
4. 停止后 15 秒内，正在执行的命令全部退出，三家都要测。
5. 工具执行中进程被杀，本轮明确失败，不自动重跑，历史保留。
6. 差事能提交并报告完成；其 token 不能操作其他差事，轮次结束后调用被拒绝。
7. 长对话不会触发 SoloQueue 的压缩或溢出错误。
8. 修改 Team 的 harness 后，旧会话仍用原来的引擎。
9. harness 未安装、未登录或版本过低时，提示具体原因和处理命令。
10. Claude 启动后台任务时，最终回答是后台任务完成后的内容，不会提前结束。
11. 单个工具静默运行 1 小时不会被中止。

自动测试为每种协议准备一个脚本化的假进程，不依赖真实账号。发布前再手动走一遍真实 harness。

## 13. 待确认

| 问题 | 建议 |
|---|---|
| 是否接受自动同意权限请求 | 接受。与内置 L2 一致，差事也需要无人值守 |
| 首个 harness | Claude Code，随后 Codex 和 Pi |
| 定时任务是否第一期支持 | 不支持，稳定后再加 `SubmitCronResult` |

## 参考

- [Multica 的 agent 实现](https://github.com/multica-ai/multica/tree/main/server/pkg/agent)
- [ACP 会话建立](https://agentclientprotocol.com/protocol/session-setup)
- [pi-acp](https://github.com/svkozak/pi-acp)
- [Claude Code 条款与认证](https://code.claude.com/docs/en/legal-and-compliance)
- Pi RPC 文档随 Pi 安装，见其 `docs/rpc.md`
