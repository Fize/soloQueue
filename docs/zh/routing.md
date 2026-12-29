# 模型选择

[English](../routing.md) | 简体中文

## 模型解析

配置服务按以下顺序解析默认模型。

1. `settings.yaml` 中的 `model_routes.default`，且其 Provider 与 Model 均已启用。
2. 否则，按配置顺序使用第一个已启用 Provider 下的第一个已启用 Model。

只有 Provider 和模型都启用时，配置引用才有效。空的或失效的 `model_routes.default` 仅视为自动选择偏好，不会造成启动错误。未单独选择模型的对话和定时任务使用默认模型。图片转写优先使用当前模型的 `vision: true`，否则使用第一个已启用的视觉模型。

会话可以覆盖该默认值。选择保存在会话的 `meta.json`（`model`）中，因此重启后仍有效，并对共享该会话的所有入口生效：Web 控制台、QQ、微信、企微和 Telegram。优先级为 会话选择 → 有效的 `model_routes.default` → 第一个已启用 Provider 的第一个已启用 Model。若所选模型的 Provider 或模型之后被禁用或删除，会回落到解析后的默认模型并记录一条警告，而不是让本轮失败。渠道桥接提供 `/model` 用于查看或修改（`/model <provider:model> [low|high|max]`、`/model auto`）；Web 控制台通过 `PUT /api/session/model`（L1）和 `PUT /api/session/l2/{id}/model`（L2）写入同一份状态。压缩使用解析后的默认模型。定时任务可保存自己的模型和强度（`provider_id`、`model_id`、`reasoning_effort`），未设置时使用解析后的默认模型，若同时设置了强度且该模型支持，则以其替代 `default_effort`；与会话不同，若所选模型之后被禁用或删除，该次执行会以 `model_unavailable` 失败，而不会改用其他模型。没人等待结果的工作（人格反思、对话摘要、资料助手）改用后台模型（见下文）。

团队 Agent 可以在模板 frontmatter 中配置自己的模型和思考强度（`model: provider:id`，可选 `reasoning_effort`）。通过 Web 控制台或 Agent 接口保存时，团队 Leader 必须配置模型；此前保存、未配置模型的 Leader 继续使用解析后的默认模型，Web 控制台会显示横幅提示，直到完成配置。成员可以留空 `model`（或使用 `inherit` 等非 `provider:id` 值），此时继承调度它的 Leader 的模型与强度。委派时使用目标自己的模型：Leader 不受 L1 会话选择影响，配置了模型的成员也不受 Leader 影响。在 L2 团队会话中，自动模式使用 Leader 的模型，每轮从当前模板读取；会话中显式选择的模型仍然优先。已配置的模型之后被禁用或删除时不会被替换：创建该 Agent 会失败，自动模式下的 L2 对话轮次会报错并说明原因。定时任务仍使用自己的模型选择。

## 思考强度与后台模型

`model_routes` 含两条相互独立的路由，各自带一个思考强度：

```yaml
model_routes:
  default: tencent:kimi-k3
  default_effort: high          # 空 = 由服务商决定，"off" = 不思考
  background: tencent:hy4-flash # 空 = 使用默认模型
  background_effort: ""         # 空 = 关闭思考
```

- **默认强度**作用于默认模型承担的所有对话：会话、智能体和使用默认模型的定时任务。会话里仍可用 `/model <provider:model> <强度>` 临时覆盖。留空保持原有行为：模型能思考就开启，强度由服务商决定。
- **后台模型**负责人格反思、对话摘要和资料助手。留空则使用默认模型。后台工作不会继承默认模型的强度：没有 `background_effort` 时思考保持关闭，这也是这些调用一贯的行为。
- 强度必须是该路由模型在 `thinking.reasoning_efforts` 里声明过的；保存其他值会被拒绝并返回 `400`，已保存的路由不变。手工编辑文件留下的失效值会被忽略，不会被发送。
- 两者都在每次调用时读取，修改后从下一轮或下一次调用起生效，无需重启。
- 后台调用发送的是服务商认识的模型名（`api_model`），而不是配置 ID。

删除 Provider 不会因为模型正在使用而拦截。Provider 及其名下全部模型会在一次配置写入中级联删除，下一次请求按上述规则回退。删除默认模型或 Provider 不会改写 `model_routes.default`；无法解析的陈旧偏好会被忽略。
