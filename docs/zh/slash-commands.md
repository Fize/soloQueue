# Slash Command

> English: [docs/slash-commands.md](../slash-commands.md)

所有交互入口（Web 控制台、QQ、微信、企业微信、Telegram）的斜杠命令都由 `internal/slashcmd` 统一解析、启用和执行。各入口只把消息转成 `slashcmd.Request`，再按返回的 `Result` 行事，**不得自行解析命令**。

---

## 一、使用规范

### 1. 什么会被系统拦截

一条消息只有**同时满足**以下条件，才会作为命令由系统处理，不会进入 LLM：

| # | 条件 | 反例（不拦截） |
|---|------|----------------|
| R1 | 去掉首尾空白后，第一个字符是 `/` | `请帮我 /clear` |
| R2 | 整条消息只有一行 | `/clear` 换行后再写一句 |
| R3 | 消息不带附件（图片、文件、语音） | 带一张图的 `/clear` |
| R4 | `/` 后到第一个空白为止的命令名在内置命令表中（大小写不敏感，含别名） | `/clearx`、`/my-skill` |
| R5 | 命令名之后要么什么都没有，要么是空白加参数 | `/model deepseek:v4 high` 符合 |

命中 R1–R5 的消息一定由系统回复，不会转发给 LLM：

- 命令在当前渠道未启用 → 回复 `/xxx is not available on this channel.`
- 参数不合法 → 回复 `Usage: …`
- 当前会话不具备条件（例如 `/init` 不在带项目目录的 L2 会话中）→ 回复原因

### 2. 什么会原样发给 LLM

- 不满足 R1–R3 的任何消息。
- 命令名不在内置命令表中的 `/xxx`。手动触发 Skill 就是这种写法：`/brand-identity-design 帮我做一套 VI` 会原样到达 LLM，由它调用 `Skill` 工具。
- **转义 `//命令名`**：单行消息以 `//` 开头、且紧跟一个内置命令名时，系统去掉一个 `/` 再发给 LLM。例如 `//clear 是做什么的？` 到达 LLM 时是 `/clear 是做什么的？`。`//` 后面不是命令名时（例如代码注释 `// TODO`）保持原样。

### 3. 不受影响的来源

只有用户从交互入口发出的消息才可能被拦截。定时任务、差事（Runner / Dispatcher）和 Agent 之间委派的提示词**永远**不会被当作命令：`Session.AskStream` 不解析文本，只认入口用 `session.WithControl` 显式标记的控制操作。

### 4. 内置命令

| 命令 | 别名 | 参数 | 功能 |
|------|------|------|------|
| `/help` | `/?` | 无 | 列出当前渠道已启用的命令（由注册表生成） |
| `/cancel` | | `[编号… \| ID… \| all]` | 列出或取消运行中的任务与委派，见第 5 节 |
| `/clear` | | 无 | 清空当前会话的对话历史 |
| `/compact` | | 无 | 压缩上下文窗口，不写入记忆 |
| `/model` | | `[show \| auto \| provider:model [effort]] [--yes]` | 查看或切换本会话的模型与思考强度 |
| `/init` | | 无 | 让 Agent 生成或更新项目的 `AGENTS.md`（仅限带项目目录的 L2 会话） |
| `/version` | | 无 | 显示版本号 |
| `/myid` | `/openid` | 无 | 返回发送者在该渠道的用户 ID（用于配置白名单）；Web 控制台不可用 |

`/myid` 是唯一在白名单检查**之前**处理的命令：不在白名单里的用户也能查到自己的 ID 交给管理员。它不会访问会话，也不会登记通知路由；白名单外用户的其他消息和命令仍会被丢弃。

会话忙时发送的 `/clear`、`/compact` 会被拒绝，而不是排队。Web 前端在运行中直接不发送这两个命令。

### 5. `/cancel`

```
/cancel            列出你可以取消的运行中任务（不取消任何东西）
/cancel 2          取消列表中编号 2 的任务及其全部子任务
/cancel 1 3        一次取消多个
/cancel d-dlg_3f   按 ID 前缀取消（r- 表示对话轮次，d- 表示委派；前缀至少 4 位且唯一）
/cancel all        取消你发起的全部对话轮次
```

列表示例：

```
Running tasks (numbers stay valid for 2 minutes; cancel with /cancel <number>):
1. [r-8c1e2a] Chat · running 3m12s · "帮我把登录流程重构成…"
   2. [d-dlg_d7] Delegate → backend-team · coding · running 2m40s
      3. [d-dlg_a0] Help → reviewer · review-auth · running 41s
   4. [d-dlg_5b] Delegate → frontend-team · ui-login · cancelling
1 task(s) started elsewhere are running (not listed).
Use /cancel all to cancel everything you started.
```

- **编号**只对你最近一次 `/cancel` 的列表有效，有效期 2 分钟，且只对同一会话、同一发起者有效。过期或任务已结束时，系统会提示重新列出，不会猜测目标。
- **取消对话轮次**：取消它和它下面的全部委派，效果等同于停止按钮。
- **取消委派**：只取消这个委派及其后代。同级委派和上层对话继续运行，上层 Agent 会收到「委派已取消」的工具结果。
- **可见范围**：只列出你在这个入口发起的对话轮次及其下属委派。其他浏览器标签页、其他渠道用户、差事 Runner 发起的任务只计数，不列出。
- `/cancel all` 不会清空排队中的消息。
- Web 控制台的停止按钮行为不变。

---

## 二、实现说明

### 6. 代码结构

```
Web WS (server/chat_ws.go) ─┐
QQ (channel/qq/handler.go) ─┼─ slashcmd.Request ─▶ slashcmd.Handle ─▶ Result
TextBridge (channel/bridge.go: 微信 / 企业微信 / Telegram) ─┘
```

| 文件 | 内容 |
|------|------|
| `internal/slashcmd/slashcmd.go` | 解析规则 R1–R5 与转义、`Request` / `Result` / `Target`、`Handle`、`IsCommand`、`Name` |
| `internal/slashcmd/commands.go` | 命令注册与 `/help` 生成 |
| `internal/slashcmd/policy.go` | 渠道启用表 |
| `internal/slashcmd/cancel.go` | `/cancel` 列表、编号缓存（2 分钟）与按编号 / ID / all 取消 |
| `internal/session/work.go` | `Session.Work`（轮次 + 委派树快照）、`CancelDispatch`、`InitPrompt`、`RunOwner` |
| `internal/session/channel_slash.go` | 渠道适配器的 `SlashTarget(ctx)`，按渠道调用方绑定 owner |
| `internal/server/slash_web.go` | Web 客户端的 `Target`、`GET /api/commands?channel=web` |
| `web/src/lib/slashCommands.ts` | 前端镜像的拦截判断，命令列表从 `/api/commands` 读取 |

`Result.Kind` 的含义：

| Kind | 入口的处理 |
|------|------------|
| `Reply` | 把 `Text` 回复给用户 |
| `PassThrough` | 把 `Text` 发给 LLM（转义时已去掉一个 `/`） |
| `Substitute` | 用 `Text` 替代原消息发给 LLM（`/init`） |
| `Control` | 由入口执行会话控制。Web 的 `Target` 不提供 `Clear` / `Compact`，于是 `/clear`、`/compact` 返回 `Control`，入口用 `session.WithControl` 走 `AskStream`，保留请求生命周期和 transcript |

### 7. 渠道启用表

```go
// internal/slashcmd/policy.go —— 不在表中的 (命令, 渠道) 一律启用
var disabled = map[string]map[Channel]bool{
	"myid": {ChannelWeb: true},
}
```

启用表只管策略。会话能否执行由 `Target` 在运行时判断：字段为 nil 表示不支持，函数返回 error 表示当前会话不满足条件。新增渠道只要加一个 `Channel` 常量，就默认获得全部命令。

### 8. `/cancel` 的数据与归属

- **对话轮次**：`Session.activeCancels`。每个轮次注册时记录 `owner`、`requestID`、预览（前 40 个字符）和开始时间（`describeActiveRun`）。
- **委派**：`dispatch.Manager.List()` 中状态为 running 的记录。顶层委派按 `RequestID` 挂到对应轮次下，后代按 `ParentID` 组成树；`Phase == "cancelling"` 显示为 cancelling。
- **owner**：渠道消息用 `ChannelRequestOwner(ctx)`（渠道 + 账号 + 会话 + 用户），Web 用 `client.ownerID`。
- **执行取消**：每次取消前都重新取一次 `Work` 快照，只有仍在快照中（即仍在运行，且归属调用方）的条目才会被取消。轮次在渠道侧走 `CancelRunOwned`，在 Web 侧走请求注册表的 `CancelAndWaitOwned`（同时刷新 watchdog 并 finalize）；委派走 `dispatch.Manager.Cancel`。

### 9. 新增命令

1. 在 `internal/slashcmd/commands.go` 中 `register` 一个 `Spec`。
2. 如需会话能力，在 `Target` 中加一个函数字段，并在 `session/channel_slash.go` 和 `server/slash_web.go` 中实现。
3. 如有渠道不应启用，在 `policy.go` 中登记。
4. `TestHelpMatchesPolicy` 会检查每个渠道的 `/help` 与启用表是否一致。
