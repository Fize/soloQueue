# Model selection

English | [简体中文](zh/routing.md)

## Resolving a model

The configuration service resolves the default model in this order.

1. `model_routes.default` in `settings.yaml`, when its provider and model are enabled.
2. Otherwise, the first enabled model of the first enabled provider in configuration order.

A reference resolves only when both its provider and model are enabled. An empty or stale `model_routes.default` is treated as an automatic preference rather than a startup error. Conversations and scheduled tasks use this model unless they select another one. Image transcription uses the active model when it declares `vision: true`, otherwise the first enabled vision-capable model.

A session may override the default. The choice lives in the session's `meta.json` (`model`), so it survives restarts and applies to every entry point sharing that session: Web Console, QQ, WeChat, WeCom, and Telegram. Precedence is session selection → valid `model_routes.default` → first enabled model of the first enabled provider. A selection whose provider or model was later disabled or deleted degrades to the resolved default and logs a warning instead of failing the turn. Channel bridges expose `/model` to show or change it (`/model <provider:model> [low|high|max]`, `/model auto`); the Web Console writes the same state through `PUT /api/session/model` for L1 and `PUT /api/session/l2/{id}/model` for L2. Compaction uses the resolved default model. A scheduled task stores its own optional model and effort (`provider_id`, `model_id`, `reasoning_effort`); without one it runs on the resolved default, and its effort (when set and declared by that model) replaces `default_effort`. Unlike a session, a task whose chosen model was later disabled or deleted fails its run with `model_unavailable` instead of switching models. Work nobody is waiting on — persona reflection, conversation summaries and the profile helper — uses the background model instead (see below).

Team agents can carry their own model and reasoning effort in their template frontmatter (`model: provider:id`, optional `reasoning_effort`). A team leader must configure one when it is saved through the Web Console or the agents API; a leader saved before this existed keeps running on the resolved default, and the Web Console shows a banner until one is set. A member may leave `model` empty (or use a non-`provider:id` value such as `inherit`) to inherit the model and effort of the leader that dispatches it. Delegation applies the target's own model: a leader runs on its model under any L1 session choice, and a member with its own model keeps it under its leader's. In an L2 team session, auto mode runs on the leader's model, read from the current template each turn; an explicit session selection still wins. A configured model that is later disabled or deleted is not replaced: creating that agent fails, and an L2 turn in auto mode fails with the reason. Scheduled tasks keep their own model choice.

## Thinking effort and the background model

`model_routes` carries two independent routes, each with its own reasoning effort:

```yaml
model_routes:
  default: tencent:kimi-k3
  default_effort: high          # "" = the provider decides, "off" = do not think
  background: tencent:hy4-flash # empty = use the default model
  background_effort: ""         # "" = thinking off
```

- **Default effort** applies wherever the default model serves a turn: sessions, agents and scheduled tasks that follow the default model. A session can still override it with `/model <provider:model> <effort>`. An empty value keeps the previous behaviour: thinking on when the model can think, and the provider decides how hard.
- **Background model** serves persona reflection, conversation summaries and the profile helper. Leave it empty to use the default model. Background work never inherits the default model's effort: with no `background_effort`, thinking stays off, which is also what these calls always did.
- An effort must be one the route's model declares in `thinking.reasoning_efforts`; saving anything else is rejected with `400` and the stored routes are left unchanged. A stale value in a hand-edited file is ignored rather than sent.
- Both are read for every call, so a change applies from the next turn or call without a restart.
- Background calls send the provider's model name (`api_model`), not the config ID.

Deleting a provider does not block on model usage. The provider and every model owned by it are removed in one configuration write, and the next request uses the fallback resolution above. Deleting the default model or provider does not rewrite `model_routes.default`; the stale preference is ignored while it cannot resolve.
