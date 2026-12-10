# Task Routing

English | [简体中文](zh/routing.md)

This document describes how the current runtime classifies an interactive request and turns that classification into model parameters. Routing is a model-selection step; it does not itself decide whether work is delegated to another Agent.

## The routing path

```mermaid
flowchart TD
  Input[Session prompt + prior task type + context history]
  Local[High-precision local classifier]
  LLM[LLM classifier, when local rules are inconclusive]
  Fallback[Prior task type, otherwise general]
  Resolve[Resolve enabled model from settings]
  Override[Request-scoped model override]
  Agent[Agent executes with selected model]
  Input --> Local
  Local -->|strong unambiguous match| Resolve
  Local -->|no match / ambiguous| LLM
  LLM -->|valid JSON task type| Resolve
  LLM -->|error or invalid response| Fallback
  Fallback --> Resolve
  Resolve --> Override --> Agent
```

The interactive path starts in `Session.AskStream`. The session passes the new prompt, the previous task type, and its current context payload to the router. A successful decision is attached to that request's context as a model override. The Agent then uses the override for the request without changing the model configuration of unrelated requests.

## Task types are not difficulty levels

The classifier returns one of three task types:

| Type | Classification intent |
| --- | --- |
| `general` | Conversation, explanation, writing, translation, or summarization of supplied material. |
| `engineering` | Repository/code work, debugging, tests, databases, APIs, automation, deployment, or technical implementation. |
| `research` | External search, current information, source checking, comparisons, or citation-led work. |

The distinction is about the nature and source of the work, not how difficult it is or how much reasoning it needs. A local code/log investigation is engineering; seeking current external sources is research. Image presence does not create a separate task type.

## How routing evolved

SoloQueue initially explored choosing models by task difficulty. In practice, difficulty was hard to assess consistently and did not map cleanly to the right model. Routing by task type proved closer to everyday use: people tend to choose a model based on whether they are having a general conversation, doing engineering work, or researching external information. SoloQueue therefore classifies requests by task type and lets each type map to its own model.

Semantic classification still uses an LLM: local rules handle clear cases, while ambiguous requests go to the configured classifier model. We will follow JEV's progress and evaluate whether it is suitable for task classification; this remains a future consideration, not a current capability.

## Classification stages

### Local fast-track

`internal/router/fasttrack.go` is intentionally conservative. Strong signals include code blocks, stack traces, and shell/build commands. A file path is strong evidence only when paired with an engineering signal; a technical entity is paired with an action or defect signal. Explicit research or general-language patterns are also recognized.

The local classifier returns a result only when the evidence points clearly to one type. Overlapping signals and weak evidence return “not matched” so they can continue to semantic classification instead of forcing a brittle guess. The result records a source and reason code for observability.

### LLM fallback

When enabled and the local classifier does not decide, `internal/router/llm_classifier.go` sends a bounded request to the configured classifier model. It includes the current prompt, image-presence metadata, and at most six recent user/assistant messages, capped at 4,096 bytes. The classifier request uses a five-second timeout, temperature zero, a small output limit, disabled thinking, and JSON response mode.

Only a valid JSON response containing a supported task type is accepted. Provider errors, malformed JSON, or unsupported values fall back to the previous valid task type; if there is none, the result is `general`. Failures are logged with bounded response diagnostics and do not become the user-facing answer.

## Resolving a model

Classification and model selection are independent. `internal/router/router.go` returns the task type only; the configuration service resolves the one configured default model:

1. `model_routes.default` in `settings.yaml`, when its provider and model are enabled.
2. Otherwise, the first enabled model of the first enabled provider in configuration order.

A reference resolves only when both its provider and model are enabled. An empty or stale `model_routes.default` is treated as an automatic preference rather than a startup error. Conversations and the auxiliary classifier use that single model, and so do scheduled tasks that do not choose their own; the classifier call forces non-thinking mode. Image transcription uses the active model when it declares `vision: true`, otherwise the first enabled vision-capable model.

A session may override the default. The choice lives in the session's `meta.json` (`model`), so it survives restarts and applies to every entry point sharing that session: Web Console, QQ, WeChat, WeCom, and Telegram. Precedence is session selection → valid `model_routes.default` → first enabled model of the first enabled provider. A selection whose provider or model was later disabled or deleted degrades to the resolved default and logs a warning instead of failing the turn. Channel bridges expose `/model` to show or change it (`/model <provider:model> [low|high|max]`, `/model auto`); the Web Console writes the same state through `PUT /api/session/model` for L1 and `PUT /api/session/l2/{id}/model` for L2. Compaction and the classifier use the resolved default model. A scheduled task stores its own optional model and effort (`provider_id`, `model_id`, `reasoning_effort`); without one it runs on the resolved default, and its effort (when set and declared by that model) replaces `default_effort`. Unlike a session, a task whose chosen model was later disabled or deleted fails its run with `model_unavailable` instead of switching models. Work nobody is waiting on — persona reflection, conversation summaries and the profile helper — uses the background model instead (see below).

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

The task type travels as a label: it is stored for follow-up continuity, written to usage metrics, and published with the request events, but it never selects a model. `RouteDecision` no longer exists.

If classification fails, the session logs the error and continues without a task label; the turn still runs on the default model. If no enabled model resolves at startup, the runtime build fails instead of starting without a model.

## Runtime wiring and state

- `internal/runtime/build_agent.go` builds the default classifier and router from the current settings and LLM client.
- `internal/session/session.go` owns per-request classification, request-scoped model overrides, and previous-task continuity.
- Route state is kept with the live session. For persisted L2 sessions, the last task type is also merged into session metadata so a restart can retain follow-up context.
- Classifier provider/model changes can be applied through the router's update method without rebuilding the classifier abstraction.

Useful implementation and regression-test locations: [`internal/router`](../internal/router), [`internal/tasktype`](../internal/tasktype), [`internal/config`](../internal/config), and [`internal/session`](../internal/session).
