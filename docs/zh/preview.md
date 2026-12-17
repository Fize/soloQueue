# 预览

[English](../preview.md) | 简体中文

预览让 SoloQueue 所在机器上的 dev server 拥有一个与控制台并列的独立主机名。你可以在任何浏览器里打开 agent 正在做的页面，经隧道在手机上也能打开。

id 为 `abcd2345` 的预览，地址是把控制台主机名的最左一段换成 `p-abcd2345`：

| 控制台 | 预览 |
|---|---|
| `https://soloqueue.example.com` | `https://p-abcd2345.example.com` |
| `http://127.0.0.1:57647` | `http://p-abcd2345.localhost:57647` |

SoloQueue 只读取最左一段，所以更换控制台域名时 SoloQueue 无需改动。预览不会自动停止：它会一直运行，直到你或 agent 停止它、它的工作目录被删除，或 SoloQueue 退出。

## 启动预览

**在对话中。** 交互式 L1、L2 会话（包括差事会话）以及它们委派出去的 agent 都有 `Preview` 工具，直接说「把站点跑起来给我个预览」即可。这个工具会：

- 分配一个空闲端口，以 `$PORT` 传给命令；命令必须监听它，例如 `pnpm dev --port $PORT --strictPort`（Vite）、`pnpm next dev -p $PORT`、`python3 -m http.server $PORT`。命令写死端口时改用 `port` 参数；
- 在会话的工作目录中、以独立进程组运行命令，日志写入 `~/.soloqueue/logs/previews/<id>.log`；
- 端口可连接后返回；如果命令先退出，返回日志末尾。启动较慢的服务以 `starting` 状态返回，并在后台继续探测。

定时任务的运行中没有这个工具。

**手动登记。** Web Console 的 **预览** 页可以把一个已经在监听的端口映射成预览主机名。SoloQueue 只转发请求，不管理进程。手动登记的映射在重启后保留。

## 管理预览

- **预览** 页列出全部预览的状态、端口、命令和日志，并可停止。停止 agent 启动的预览会结束其整个进程组；停止手动登记的预览只移除映射。
- 聊天右侧面板的 **预览** 标签只列出当前对话启动的预览。
- 删除差事 worktree 前，会先停止在其中运行的预览。
- SoloQueue 退出时停止全部由它启动的预览，手动映射保留。

## 通过 Cloudflare 对外访问

SoloQueue 只监听 `127.0.0.1`，自身没有鉴权，这两件事由入口负责。使用 Cloudflare Tunnel 与 Access 时，一次性配置：

1. **Tunnel 路由。** 添加一条「已发布的应用程序」路由：子域 `*`、你的域名、服务 `http://localhost:57647`（与控制台相同）。
2. **DNS。** 路由通常会自动创建一条已代理的 `CNAME *` 记录，指向 `<tunnel-id>.cfargotunnel.com`；没有则手动添加。单独配置的子域名记录仍优先于通配记录。
3. **Access。** 在控制台的 Access 应用中把 `*.<你的域名>` 加为目标，让预览需要同样的登录。

Cloudflare 免费的 Universal SSL 证书只覆盖一级通配，因此预览使用 `p-<id>.example.com`，不用更深的层级。如果同一域名下还有其他公开站点，用更具体的 Bypass 应用把它们排除在通配 Access 之外。

其他入口同理：把 `*.<域名>` 转发到 SoloQueue，保留 `Host` 头并允许 WebSocket 升级。

## 安全

预览与控制台属于同一站点，浏览器会把入口的登录 cookie 发给两者：

- 转发给 dev server 前，SoloQueue 删除 `Cf-Access-Jwt-Assertion` 头和 `CF_Authorization` cookie，dev server 中的代码看不到对控制台有效的令牌。
- 控制台拒绝 `Origin` 既不是自身主机、也不是回环地址的修改类请求，预览主机上的页面无法操纵控制台。
- 任何 `p-*` 主机名的请求都不会进入控制台路由，无论是否已登记。

## 已知限制

- Vite 的 HMR 客户端默认连接 dev server 端口。经 HTTPS 443 访问时需设置 `server.hmr.clientPort: 443`。
- 写死 `http://localhost:<port>` 地址的应用在本机可用，经预览主机名则不可用；SoloQueue 不改写响应内容。
- Web Console 以 Vite 开发服务器运行时（`pnpm dev`，端口 5173），预览链接指向 Vite 端口，无法打开；请改用后端端口访问。
