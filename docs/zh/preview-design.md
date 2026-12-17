# 预览代理设计（草案）

> 状态：待确认。确认后实现，并补英文版 `docs/preview.md`。

## 目标

在手机或外网打开本机上的 dev server，效果等同于本机打开 `http://localhost:<port>`。预览是独立功能，不依赖差事：任何会话（L1、L2、差事会话）都能启动预览，也可以在 Web Console 手动登记；差事只是回收时机之一。

- 一次性配置 Cloudflare，之后新增预览无需改 Cloudflare。
- 换域名时 SoloQueue 零改动。
- 预览页面与 Web Console 隔离，不能借用控制台的登录态。

非目标：鉴权、TLS、公网暴露。这些仍由 Cloudflare Tunnel + Access 负责（AGENTS.md 关键约束 5）。

## 外部前提（一次性）

| 位置 | 配置 |
|---|---|
| DNS | `*.example.com` CNAME 指向 tunnel |
| Tunnel 公共主机名 | `*.example.com` → 与控制台相同的源（`127.0.0.1:57647`，即 SoloQueue 本身） |
| Access 应用 | 目标包含 `*.example.com`，策略与控制台相同 |
| nginx（若保留） | 透传 `Host`（已是 `proxy_set_header Host $host`）与 WebSocket 升级头 |

只用一级子域名：Cloudflare 免费 Universal SSL 不覆盖 `*.preview.example.com`。

## 路由规则

在 `Mux.ServeHTTP` 进入 chi 之前按 `Host` 分流，只看最左一段标签，不关心后面的域名：

1. 最左标签匹配 `p-<id>`（`id` 为 6～12 位小写字母数字）：
   - `id` 已登记 → 反向代理到 `http://127.0.0.1:<port>`；
   - 未登记或进程已退出 → 返回一个简单的 404 / 502 说明页。**绝不落到控制台路由**，保证控制台只在非预览主机上出现。
2. 其他 Host → 现有控制台、`/api`、`/ws`，行为不变。

本机访问 `http://p-<id>.localhost:<soloqueue端口>` 同样可用（浏览器把 `*.localhost` 解析到回环地址）。

## 预览从哪里来

### A. 托管进程（主要路径）

新增 agent 工具 `Preview`（名称待定），动作：

- `start`：参数 `command`、`working_directory`、可选 `name`。服务端分配空闲端口，以环境变量 `PORT` 注入；命令里可以直接写 `$PORT`（Vite 不读 `PORT`，需写成 `pnpm dev --port $PORT --strictPort`，工具描述里给出常见框架写法）。进程在独立进程组中启动，stdout/stderr 写入 `logs/previews/<id>.log`；等待 `localhost:<port>` 可连接（超时 60s，期间进程退出则立即失败并返回日志尾部）后登记映射，返回预览 id 与本机 URL。
- `stop`：结束进程组并注销映射。
- `list` / `logs`：查看当前预览与最近日志尾部。

dev server 自己写死端口时，`start` 也支持 `port` 参数：只启动命令、按该端口登记。

### B. 手动登记（补充路径）

Web Console 中填写「名称 + 本机端口」，登记一个已经在跑的服务。不负责进程生命周期，仅做映射。

## 生命周期与回收

| 事件 | 处理 |
|---|---|
| `stop` / 控制台点停止 | 杀进程组，注销 |
| 进程自行退出 | 状态置为 exited，保留日志，映射返回 502 说明页 |
| 工作目录被删除（例如差事 worktree 经 `Worktrees.Remove` 或 Runner 定期清理） | 停止工作目录位于其下的预览；按路径判断，errand 包通过回调通知，不依赖 preview 包 |
| 会话删除 | 不停止；预览保留，来源显示为已删除的会话 |
| SoloQueue 退出 | 停止全部托管进程 |
| 长时间无访问 | 不停止（不做空闲回收） |

持久化：托管预览只在内存中（进程随 SoloQueue 退出）；手动登记的映射存共享 SQLite，重启后保留。

## 工具可用范围

`Preview` 工具随 `BuildBase` 注册，由各构建点决定是否传入 `Previews`：

| 会话 / agent | 可用 | 说明 |
|---|---|---|
| L1 交互会话（Web Console、QQ、微信、企业微信、Telegram） | 是 | 渠道里拿到的链接需在浏览器中完成 Access 登录 |
| L2 会话（含差事会话） | 是 | 默认工作目录为会话目录，差事即其 worktree |
| L3 worker（L2 委派出去的 agent） | 是 | 工作目录随委派 |
| Skill fork | 视 skill 的 allowed-tools | 现有过滤逻辑不变 |
| 定时任务（cron）运行 | 否 | 无人值守的任务不应留下常驻进程；与 `ManageCron` 同样在 cron 构建中置空 |
| 差事 Dispatcher | 否 | 只有只读工具白名单 |

Web Console 的「预览」页和 `/api/previews` 不经过 agent，任何时候都可手动登记、停止。

## 安全

`p-*.example.com` 与控制台同属一个站点，浏览器会在两者间携带 SameSite=Lax 的 cookie，需要显式隔离：

1. **剥离 Access 凭据**：代理转发前删除 `Cf-Access-Jwt-Assertion` 头和 `CF_Authorization` cookie。控制台与预览共用一个 Access 应用（同一 AUD），令牌若被 dev server 里的代码拿到，可重放到控制台。
2. **控制台 Origin 校验**：对控制台主机上的非 GET/HEAD/OPTIONS 请求，`Origin` 存在且既非同 Host 也非回环时拒绝（403）。现有 CORS 只限制读取响应，不阻止 `text/plain` 等简单请求被发送；预览子域上线后这个跨子域 CSRF 才变得现实。`/ws` 已有同 Host 校验，无需改动。
3. 代理改写 `Host` 为 `localhost:<port>`，并设置 `X-Forwarded-Host` / `X-Forwarded-Proto`，避免 Vite 等 dev server 的 Host 白名单拒绝请求。拨号目标是 `localhost`，同时覆盖只监听 `::1` 的 dev server（macOS 上 Vite 的默认行为）。
4. 只代理到本机回环地址上由登记表给出的端口，不接受请求中指定的目标。

## 已知兼容问题

- **Vite HMR**：经 HTTPS 443 访问时，HMR 客户端默认连 dev server 端口，需 `server.hmr.clientPort: 443`。实现时验证；若常见，`Preview start` 可在返回结果中提示 agent 设置。
- **写死绝对 URL 的应用**（如 `http://localhost:3000/api`）在外网无法工作，这是应用自身问题，代理不改写响应体。

## Web Console

- 侧边栏或 errand / 会话详情中列出预览：名称、来源（errand / 会话 / 手动）、状态、外网链接、本机链接、停止按钮、日志尾部。
- 外网链接所需的主域由前端根据当前 `location.host` 推导（把最左标签替换为 `p-<id>`），后端不保存域名。

## 实现方案

分 5 步，每步一个提交，每步结束时 `go test ./...`（前端步骤加 `pnpm lint`、`pnpm test`）保持通过。

### 第 1 步：`internal/preview` 核心包

不依赖 server、session、errand，只依赖 `internal/infra/process`（复用现有进程组启动/结束，Windows 走 Job Object）。

```go
type Source string // "session" | "manual"

type Preview struct {
    ID, Name   string
    Source     Source
    OwnerID    string    // 启动它的会话 ID（telemetryctx.SessionID），手动为空
    WorkDir    string
    Command    string    // 手动登记为空
    Port       int
    Status     string    // starting | running | exited | stopped
    ExitCode   *int
    StartedAt, LastRequestAt time.Time
}

type Manager struct { ... }

func NewManager(opts Options) *Manager            // LogDir, Store(手动映射持久化), Logger
func (m *Manager) Start(ctx, StartRequest) (Preview, error) // 分配端口→启动→等就绪→登记
func (m *Manager) Register(name string, port int) (Preview, error) // 手动登记
func (m *Manager) Stop(id string) error
func (m *Manager) StopUnder(dir string)            // 工作目录被删除时，按路径前缀
func (m *Manager) List() []Preview
func (m *Manager) Logs(id string, tailBytes int) (string, error)
func (m *Manager) Shutdown()                       // 杀掉全部托管进程
func (m *Manager) Handler(id string) (http.Handler, bool) // 反向代理
func ParseHost(host string) (id string, ok bool)   // 只看最左标签 p-<id>
```

- id：8 位小写 base32 随机串。端口：`net.Listen("tcp", "127.0.0.1:0")` 取端口后关闭。
- 进程：`process.Command` 起 `/bin/sh -c`（Windows 用现有 shell 抽象），`process.Configure` 设进程组，环境变量追加 `PORT`；一个 goroutine `Wait` 并更新状态。
- 就绪探测：每 300ms 拨 `localhost:<port>`，60s 超时；进程先退出则返回 `ErrExited` 与日志尾部。
- 反向代理：`httputil.ReverseProxy`（`Rewrite` 钩子），目标 `http://localhost:<port>`，`FlushInterval: -1`（SSE/流式），自动支持 WebSocket 升级；剥离 `Cf-Access-Jwt-Assertion` 与 `CF_Authorization` cookie；更新 `LastRequestAt`。不可用时返回自带的简短 HTML 说明页（404 未登记 / 502 已退出 / 503 启动中）。
- 手动映射持久化：接口 `Store`，由第 2 步用 SQLite 实现；托管预览不落库。
- 测试：`ParseHost` 表驱动；用 `httptest` 起后端验证代理、凭据剥离、WebSocket；用一个短命令验证启动/就绪/退出/`StopUnder`/`Shutdown`。

### 第 2 步：接入 server 与启动流程

- `internal/server/server.go`
  - 新 `MuxOption`：`WithPreviews(*preview.Manager)`。
  - `Mux.ServeHTTP`：先 `preview.ParseHost(r.Host)`，命中则交给 `previews.Handler`，**未命中的 `p-*` 也在这里返回说明页**，不进 chi。
  - 新中间件 `sameOriginWriteGuard`，挂在 chi 上：非 GET/HEAD/OPTIONS 且 `Origin` 非空、非同 Host、非回环 → 403。
- `internal/server/preview_handlers.go`（新）：`GET /api/previews`、`POST /api/previews`（手动登记 name+port）、`DELETE /api/previews/{id}`、`GET /api/previews/{id}/logs`。状态变化通过现有 WebSocket hub 广播一个 `preview_changed` 事件，前端据此刷新。
- `internal/infra/db/db.go`：schema 30，表 `previews(id TEXT PRIMARY KEY, name TEXT, port INTEGER, created_at INTEGER)`，只存手动登记。
- `cmd/soloqueue/cli/commands.go`（`serveCmd`）：创建 `preview.NewManager`（LogDir=`logs/previews`），`defer previews.Shutdown()`，传给 `NewMux` 与 `toolsCfg.Previews`。
- 回收挂钩（errand 不依赖 preview，靠回调）：
  - `errand.Worktrees` 新增 `SetOnRemoved(func(path string))`，`Remove` 成功后调用；`commands.go` 里接到 `previews.StopUnder`。
- 测试：`p-*` 不进控制台路由；Origin 守卫的放行/拒绝矩阵；`/api/previews` 增删查。

### 第 3 步：`Preview` agent 工具

- `internal/agenttools/tools/preview.go`（新），`Config` 新增 `Previews *preview.Manager`，在 `BuildBase` 中非 nil 时注册。可用范围见下表「工具可用范围」。`session/builder.go` 的 cron 构建（`isCronBuild`）与 `errand_dispatch.go` 把 `Previews` 置为 nil。
- 参数：`action`（start/stop/list/logs）、`command`、`working_directory`（缺省为会话工作目录，相对路径按其解析）、`name`、`id`、`port`（命令自带固定端口时）。
- `start` 的 OwnerID 取 `telemetryctx.FromContext(ctx).SessionID`；返回 `{id, host_label: "p-<id>", local_url: "http://p-<id>.localhost:57647", status, log_tail}`，并说明外网地址是把控制台域名的最左标签换成 `p-<id>`。
- 描述中写明：必须用 `$PORT`、常见框架写法（Vite / Next / `python -m http.server $PORT`）、HMR 经 443 时的 `clientPort` 提示、用完调用 `stop`。
- 测试：用假 Manager 接口验证参数解析、OwnerID 透传、工作目录解析。

### 第 4 步：Web Console

- `web/src/lib/api/preview-api.ts`：上述 4 个接口。
- `web/src/stores/previewStore.ts`：列表 + 订阅 `preview_changed`。
- `web/src/lib/preview.ts`：`previewURL(id, location)`——把当前 host 最左标签换成 `p-<id>`；当前是 `127.0.0.1` 时用 `p-<id>.localhost`。
- 页面：侧边栏新增「预览」页（`PreviewsPage.tsx`）：列表、打开、停止、日志、手动登记表单；聊天页右侧面板新增 `SessionPreviewPanel.tsx`，只显示当前会话的预览（与现有 Changes / Files / Plan 面板并列）。
- `i18n.ts` 中英文文案；对应 `*.test.tsx`。

### 第 5 步：文档

- `docs/preview.md`、`docs/zh/preview.md`：使用方式与 Cloudflare 一次性配置（DNS 通配、Tunnel 通配路由、Access 通配目标）。
- `AGENTS.md`：目录说明加 `internal/preview/`；关键约束补一条「`p-*` 主机永不进入控制台路由」。
- 本草案在实现完成后删除，由上面两份文档替代。

## 待确认

1. 预览 id 前缀 `p-` 是否可以（会占用 `p-*` 这一类子域名）。
2. 首期是否同时做托管进程（A）与手动登记（B），还是先只做 A。
