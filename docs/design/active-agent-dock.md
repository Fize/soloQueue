# 对话页 · 活跃 Agent 坞（Agent Dock）+ Agents 检查器

> 状态：已实现 · 2026-12-21
> 范围：`web/` Web Console 对话页（`ChatPage`，团队会话）

## 0. 实现与方案的差异

| 方案 | 实现 | 原因 |
|---|---|---|
| Dock 在消息滚动区内 `sticky bottom` | 放在输入框区域（`chat-composer`）、输入框正上方 | 不与消息重叠，不干扰 `useStickToBottom` 与「返回最新」按钮 |
| <768px 回退为弹窗 | 只要检查器能打开（团队会话、非设计模式）就用检查器；弹窗只用于设计模式 | 现有应用在窄屏同样打开检查器，保持一致 |
| 通用助手（L1）同样有 Dock | L1 是独立页面 `AssistantPage`，卡片保留原有弹窗 | 不在本次范围 |
| 列表/详情可拖拽分隔 | 列表最高 40%，自行滚动 | 先保持简单 |
| 768–1023px 只显示 2 个芯片 | 统一按宽度计算（`visibleChipCount`） | 规则一致，覆盖所有宽度 |
| 检查器 300px 时标签放不下 | 宽度 <420px 时非当前标签只显示图标（带 tooltip） | 实测 Agents 标签被裁切 |

代码位置：`web/src/lib/delegations.ts`（汇总/排序/匹配流）、`hooks/useSessionDelegations.ts`、`components/chat/{AgentDock,AgentsInspector,AgentsDialog,DelegationStreamPane,delegationFocus}`。

## 1. 问题与目标

### 现状
- 委派卡片 `DelegationCard` 只出现在发起它的那条消息里。多轮、多 agent 时，卡片随对话被推到视口上方。
- 看实时流的唯一入口是：滚回去找到卡片 → 点击 → 弹出模态框 `Dialog` + `AgentStreamView`。
- 模态框会盖住对话，且一次只能看一个 agent；想换一个 agent，就得关掉再滚动去找。
- 底部的 "Team is collaborating and delegating, please wait..." 和 `AgentWorkingIndicator` 只说明“在忙”，不说明是谁在忙、有几个。

### 目标
| 目标 | 衡量 |
|---|---|
| 不滚动就知道当前有几个 agent 在跑、分别是谁、跑了多久 | 活跃数量始终在视口内可见 |
| 一次点击直接看到任一 agent 的实时流 | 从“想看”到“看到流”≤ 1 次点击，0 次滚动 |
| 看流时不丢对话上下文 | 主对话仍可见、可继续输入 |
| 需要时仍能定位回原卡片 | 卡片上提供“定位”，带高亮 |

### 用户场景
- **L1/L2 用户在桌面端（≥1024px）发起一个大任务**，leader 在多轮里委派 3–8 个 agent，用户边看主对话边抽查某个 agent 在做什么。最高频操作：**“现在谁在跑 → 点开看一眼 → 切到下一个”**。
- 次要：任务结束后回顾“这一轮到底派了哪些 agent、谁失败了”。

### 数据现成可用（无需后端改动）
- 实时流：`runtime.agent_streams`（`AgentStreamState`：`agent_id / request_id / dispatch_id / processing / started_at / error / segments`），已被 `useAgentStream` 使用。
- 本会话历史委派：消息 `segments` 中的 `tool_call`（`delegate_*`，带 `callId / agentInstanceId / dispatchId / done / error / durationMs`），可在前端汇总。
- 身份解析：`useDelegationIdentity`。

## 2. 竞品与模式参考

| 产品 | 模式 | 借鉴 / 规避 |
|---|---|---|
| Claude 桌面版 Code 页 | 消息下方固定的任务列表 + 子会话行，点击直接打开 | 借鉴“状态常驻在输入框上方” |
| VS Code 终端/调试 | 底部状态栏计数 + 侧栏面板 master-detail | 借鉴“计数 → 面板列表 → 详情”三级 |
| Slack 线程 | 线程在右侧面板打开，主频道不被遮挡 | 借鉴“侧栏代替模态框”；规避模态框遮挡 |
| GitHub Actions | 左侧 job 列表 + 右侧实时日志 | 借鉴 job 列表的状态排序（运行中置顶） |

## 3. 方案总览

三个部件，各管一件事：

```
┌ Header ───────────────────────────────────────── [⧉ Agents 3] [▣] ┐
│                                                  │ Inspector       │
│   对话流（委派卡片照旧内联）                       │ [文件][变更]    │
│                                                  │ [计划][Agents●3]│
│   … 卡片被推到上方，不需要再去找 …                │ ┌─────────────┐ │
│                                                  │ │● researcher │ │
│                                                  │ │● coder   ◀选│ │
│ ┌ Agent Dock（粘在输入框上方）──────────────────┐ │ │✓ reviewer   │ │
│ │ 3 个运行中 · [●researcher 1:12][●coder 0:40] │ │ ├─────────────┤ │
│ │            [✓reviewer 2.3s] [+2]       [⌄]   │ │ │ coder 实时流 │ │
│ └──────────────────────────────────────────────┘ │ │ …            │ │
│ [ 输入框 …………………………………………………………… ]         │ └─────────────┘ │
└──────────────────────────────────────────────────┴─────────────────┘
```

1. **Agent Dock**：输入框正上方的一条常驻条，列出本轮所有被委派的 agent（运行中置顶），解决“有几个、是谁”。
2. **Inspector · Agents 标签页**：右侧检查器新增第 5 个标签，master-detail：上方 agent 列表、下方选中 agent 的实时流，解决“直接看流、快速切换、不挡对话”。
3. **定位**：列表行 / Dock 芯片的次级操作“在对话中定位”，滚到原卡片并高亮 1.6s，解决“想看它是在哪句话里派出去的”。

**核心交互：点击 Dock 芯片 = 打开检查器并切到 Agents 标签、选中该 agent。** 不滚动，不弹模态框。

## 4. 信息架构

```
对话页
├── Header
│   └── Agents 计数按钮（仅当本会话有过委派时出现）→ 打开 Inspector·Agents
├── 对话流
│   ├── 消息 … DelegationCard（照旧；点击行为改为打开 Inspector·Agents）
│   └── Agent Dock（sticky，位于消息流底部、输入框之上）
│       ├── 摘要：「N 个运行中」/「本轮 M 个 agent 已完成」
│       ├── 芯片 × k（按状态排序，溢出折叠为 +n）
│       └── 折叠/展开
└── Inspector（右侧）
    └── 标签：文件 | 变更 | 计划 | 预览 | Agents(新)
        ├── 范围切换：本轮 / 本会话全部
        ├── Agent 列表（分组：运行中 → 失败 → 已完成）
        └── 详情：头部(名称/状态/耗时/定位/停止?) + 任务描述(折叠) + AgentStreamView
```

### 排序与命名
- 排序：运行中（按开始时间升序，先派出的在前，位置稳定）→ 失败/取消 → 已完成（按完成时间倒序）。
- 同名 agent 多次被派：名称后加序号 `coder #2`，序号按本会话内派出顺序。
- 名称复用 `DelegationCard.getTargetName()` 的逻辑（`delegate_x` → `x`，`_` → 空格），抽成共享函数。

### “本轮”与“本会话”
- **本轮** = 最近一条用户消息所触发的 request（含其多轮工具循环）。Dock 只展示本轮。
- **本会话** = 当前会话全部消息中的委派。Inspector 默认“本轮”，可切“全部”用于回顾。

## 5. 用户流程

### 主路径：看某个正在跑的 agent
1. 用户发消息 → leader 委派第一个 agent → Dock 从输入框上方滑出（高度 0 → 40px，160ms）。
2. 更多 agent 被派出 → 芯片依次追加，摘要更新为「3 个运行中」。
3. 用户点击 `coder` 芯片 →
   - Inspector 关闭时：打开 Inspector，切到 Agents 标签，选中 coder；
   - Inspector 已开在别的标签：切到 Agents，选中 coder；
   - 已在 Agents：只切换选中项。
4. 详情区显示 coder 实时流，自动跟随底部（沿用 `AgentStreamView` 的 scrollContainer 逻辑）。
5. 用户在列表里点 `researcher` → 详情即时切换，无需关闭任何东西。
6. 主对话仍可见，可继续输入（输入框被禁用与否与现状一致）。

### 分支：想看它在对话里的位置
- 列表行 hover / Dock 芯片右键菜单（以及详情头部按钮）→「在对话中定位」→ 对话流平滑滚动到对应 `DelegationCard`，卡片外圈 `ring-2 ring-signal/40` 闪烁 1.6s 后淡出。
- 若该卡片所在消息被虚拟化/未加载（历史分页）：先触发加载，加载失败则 toast「该委派所在的消息尚未加载」。

### 分支：agent 完成 / 失败
- 芯片状态从 `●运行中` 变为 `✓ 2.3s` 或 `✕ 失败`，位置按排序规则下沉（过渡 200ms）。
- 详情区若正在看它：流保留，顶部状态条变化；不自动跳到别的 agent（尊重用户控制）。

### 分支：整轮结束
- request 结束后 Dock 折叠为单行摘要「本轮 5 个 agent · 4 完成 1 失败 · 查看」，点击打开 Inspector·Agents。
- 用户发送下一条消息时，摘要消失，新的一轮重新开始。

### 窄屏（<1024px）或设计模式（Inspector 被设计面板占用）
- 点击芯片回退为现有的 `Dialog` 模态框（复用 `DelegationCard` 的弹窗内容），模态框顶部加横向 agent 切换条，在模态框内切换，不必关闭。

## 6. 低保真线框

### 6.1 Agent Dock（展开，≤ 一行可放下）
```
┌───────────────────────────────────────────────────────────────────┐
│ ◉ 3 运行中 │ [● researcher  1:12] [● coder  0:40] [✓ reviewer 2.3s] │ ⌄ │
└───────────────────────────────────────────────────────────────────┘
```
### 6.2 Agent Dock（溢出）
```
│ ◉ 6 运行中 │ [● researcher 1:12] [● coder 0:40] [● tester 0:05] [+3] │ ⌄ │
```
`+3` 点击 = 打开 Inspector·Agents（完整列表），不在 Dock 里展开第二行，保持高度恒定。

### 6.3 Agent Dock（本轮结束，折叠）
```
│ ✓ 本轮 5 个 agent · 4 完成 · 1 失败                          查看 › │
```
### 6.4 Inspector · Agents
```
┌ 文件 变更 计划 预览 [Agents 3] ─────────────┐
│ 本轮 ▾                                       │
│ 运行中                                        │
│ ▌● coder         写 auth 中间件      0:40  ⌖ │ ← 选中（左侧 2px 竖条）
│  ● researcher    调研 OAuth 流程      1:12  ⌖ │
│ 失败                                          │
│  ✕ tester        跑 e2e              12.0s ⌖ │
│ 已完成                                        │
│  ✓ reviewer      审查 PR             2.3s  ⌖ │
├──────────────────────── 拖拽分隔 ────────────┤
│ coder · 运行中 0:40           [⌖ 定位]        │
│ ▸ 任务描述                                    │
│ ───────────────────────────────────────────  │
│ （AgentStreamView 实时流，自动跟随）          │
└──────────────────────────────────────────────┘
```

## 7. 交互状态

### Agent Dock
| 状态 | 表现 |
|---|---|
| 隐藏 | 本轮无任何委派 → 不渲染（高度 0，不占位） |
| 加载 | 委派已发出但 `agent_streams` 中尚无该 dispatch：芯片显示名称 + `…` 骨架计时，圆点灰色脉冲 |
| 正常 | 见 6.1；计时每秒更新（`started_at` 起算，`tabular-nums` 防抖动） |
| 悬停芯片 | 背景 `muted/60`，tooltip 显示任务描述首行（最多 80 字符，500ms 延迟） |
| 焦点 | `focus-visible:ring-2 ring-primary/20`；← → 在芯片间移动，Enter 打开，`Shift+Enter` 定位 |
| 选中 | 当前在 Inspector 中查看的芯片：边框 `signal/40` + 底部 2px 指示条 |
| 错误 | 芯片 `destructive` 配色 `✕`；摘要追加「· 1 失败」 |
| 断线 | `connectionStatus !== connected`：计时停走、圆点变灰，摘要后缀「· 连接中断」 |
| 边界 | 名称超 16 字符截断加 tooltip；>99 个显示 `99+`；单个 agent 同名多次加 `#n` |

### Inspector · Agents
| 状态 | 表现 |
|---|---|
| 空（本轮） | 「本轮还没有委派 agent」+ 次级按钮「查看本会话全部」 |
| 空（全部） | 「这个会话还没有委派过 agent。leader 委派任务后会在这里实时显示。」 |
| 加载 | 列表 3 行骨架；详情区沿用 `DelegationHistory` 的加载态 |
| 正常 | 见 6.4 |
| 无实时流 | 已完成且不在 `agent_streams` → 回退 `DelegationHistory`（与现弹窗一致） |
| 错误 | 详情顶部 `role="alert"` 显示 error 文本，流保留 |
| 选中项消失 | 不会发生（列表只增不减）；切“本轮/全部”时若选中项不在范围内，选中第一个运行中的，否则第一个 |
| 未选中 | 打开标签时默认选中最早开始的运行中 agent；没有运行中则选最近完成的 |

## 8. 视觉与开发标注

沿用现有 token（`signal / success / destructive / muted / border`）与 `DelegationCard` 的视觉语言，不新增颜色。

### Agent Dock
| 属性 | 值 |
|---|---|
| 位置 | 消息滚动容器内、`AgentWorkingIndicator` 之后；`position: sticky; bottom: 8px; z-index: 10`（与 `returnToLatest` 同层，`returnToLatest` 上移到 Dock 上方 8px） |
| 宽度 | 与消息列同宽：`max-width: messageMaxWidth`，水平居中 |
| 高度 | 40px（固定，单行） |
| 容器 | `rounded-[12px] border border-border/40 bg-card/95 backdrop-blur-sm shadow-sm`，内边距 `0 8px 0 12px` |
| 摘要 | `text-xs font-medium`，运行中数字 `text-signal`；与芯片间 1px `border-border/40` 竖分隔，左右各 8px |
| 芯片 | 高 28px，`rounded-full px-2.5 gap-1.5 text-[11px]`，间距 6px；圆点 6px；计时 `text-[10px] tabular-nums text-muted-foreground` |
| 芯片配色 | 运行中 `border-signal/20 bg-signal/5`；完成 `border-border/40 bg-transparent`；失败 `border-destructive/20 bg-destructive/5` |
| 溢出规则 | 用 ResizeObserver 计算可容纳数量，剩余折叠为 `+n` 芯片 |
| 动画 | 出现：高度 0→40px + opacity，160ms `ease-out`；新芯片 fade+translateY(4px)，150ms；重排 `layout` 过渡 200ms；`prefers-reduced-motion` 时全部取消 |
| 替换 | 删除现有 "Team is collaborating and delegating, please wait..." 行（信息被 Dock 覆盖） |

### Header 入口
| 属性 | 值 |
|---|---|
| 位置 | 右侧按钮组，`PanelRight` 按钮左侧 |
| 样式 | 与 `PanelRight` 相同 `p-1.5 rounded-md`；图标 `Users`(lucide) 16px；有运行中时右上角 6px `bg-signal` 圆点 + 数字 badge `text-[10px]` |
| 出现条件 | 本会话 ≥1 次委派 |

### Inspector · Agents
| 属性 | 值 |
|---|---|
| 标签 | 第 5 个，`InspectorTab` 增加 `'agents'`；标签上运行中数字 badge |
| 列表行 | 高 36px，`px-3 gap-2`；名称 `text-xs font-semibold`，任务 `text-[11px] text-muted-foreground/60 truncate`，耗时右对齐 |
| 选中行 | `bg-muted/50` + 左侧 2px `bg-signal` 竖条 |
| 分组标题 | `text-[10px] uppercase tracking-wide text-muted-foreground/60`，高 24px |
| 列表/详情分割 | 默认列表最高 40% 面板高度，可拖拽（最小 72px，最大 70%）；高度存入 `inspectorStateStore` |
| 详情头 | 高 40px，名称 + 状态 + 计时 + 「定位」按钮（`Crosshair` 14px） |
| 持久化 | `InspectorSessionState` 增加 `selectedAgentKey`（`dispatchId || callId`），与现有每会话状态一并存储 |

### 定位高亮
| 属性 | 值 |
|---|---|
| 锚点 | `DelegationCard` 根节点加 `data-delegation-key={dispatchId || callId}` |
| 滚动 | `scrollIntoView({ block: 'center', behavior: 'smooth' })`；同时暂停“跟随到底部”直到用户手动回到底部 |
| 高亮 | `ring-2 ring-signal/40`，1.6s 后 400ms 淡出 |

### 响应式
| 宽度 | 行为 |
|---|---|
| ≥1024px | 如上：芯片 → Inspector·Agents |
| 768–1023px | Dock 只显示摘要 + 最多 2 个芯片；点击打开 Inspector（覆盖式抽屉，沿用现有 Inspector 窄屏行为） |
| <768px | Dock 只显示摘要「◉ 3 运行中 ›」；点击打开全屏 Dialog，顶部横向 agent 切换条 |

## 9. 前端落地拆分

| 步骤 | 内容 | 主要文件 |
|---|---|---|
| 1 | 抽 `useSessionDelegations(sessionId, scope)`：从消息 segments + `agent_streams` 汇总委派列表（key、名称、任务、状态、开始/耗时、requestId、dispatchId） | `hooks/useSessionDelegations.ts`（新） |
| 2 | 抽 `DelegationStreamPane`：从 `DelegationCard` 的弹窗内容中拆出（流 / 历史 / 结果回退） | `DelegationCard.tsx` → `chat/DelegationStreamPane.tsx` |
| 3 | `InspectorTab` 加 `'agents'`，新 `AgentsInspector`（列表 + 详情） | `stores/inspectorStateStore.ts`、`chat/SessionInspectorPanel.tsx`、`ChatPage.tsx` |
| 4 | `AgentDock` 组件，替换 delegating 提示行 | `chat/AgentDock.tsx`（新）、`ChatPage.tsx` |
| 5 | `DelegationCard` 点击改为打开 Inspector·Agents（窄屏/设计模式保留弹窗）；加 `data-delegation-key` 与定位高亮 | `DelegationCard.tsx` |
| 6 | Header 计数入口；i18n 文案 | `ChatPage.tsx`、i18n 资源 |
| 7 | 测试：汇总排序、Dock 溢出、点击切换标签与选中、定位、窄屏回退 | 对应 `*.test.tsx` |

无需后端改动。

## 10. 设计决策

| 决策 | 依据 |
|---|---|
| 状态常驻在输入框上方，而不是顶部 header | 用户视线集中在消息流底部与输入框（最新内容所在）；Nielsen #1 系统状态可见 |
| 点击芯片打开侧栏而不是模态框 | 模态框遮挡对话、一次只能看一个；侧栏允许边看边对话、列表内切换。Nielsen #3 用户控制与自由、#7 灵活高效 |
| 复用 Inspector 而不是新开一栏 | 已有可调宽、按会话持久化的右侧面板；新增一栏会和设计模式/现有面板争夺宽度。规则：先复用再新建 |
| Dock 固定单行、溢出折叠 `+n` | 高度恒定，避免挤压消息区与跳动；完整列表交给 Inspector |
| 运行中置顶、按开始时间排序 | 位置稳定便于肌肉记忆，避免计时更新导致重排；参考 GitHub Actions job 列表 |
| 保留“定位”作为次级操作 | 委派的上下文（leader 为什么派它）仍有价值；但不作为主路径 |

### 已否决的备选
| 备选 | 否决原因 |
|---|---|
| 滚动条上的 agent 标记（minimap） | 可发现性低，标记小难点；仍需要滚动后再点卡片才能看流 |
| 把运行中的卡片 sticky 吸顶 | 多个 agent 时堆叠占据大量纵向空间，遮挡正文 |
| 消息里自动展开所有实时流 | 多流同时滚动信息过载，且仍随对话被推走 |
| 多个浮动小窗（画中画） | 窗口管理成本高，与 Inspector、设计模式布局冲突 |
| 只在 header 放下拉菜单 | 离视线焦点远，状态变化不易察觉；保留为次入口 |

## 11. 待确认
1. Dock 本轮结束后的摘要是否需要保留到下一条消息，还是 10s 后自动收起。（方案默认：保留到下一条消息）
2. Agents 详情头是否提供“停止该 agent”。现有 `/cancel` 已支持按任务取消，可后续接入；本方案不含。
