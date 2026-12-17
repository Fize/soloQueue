# Slash commands

> 中文：[docs/zh/slash-commands.md](zh/slash-commands.md)

Slash commands from every interactive ingress (Web Console, QQ, WeChat, WeCom, Telegram) are parsed, enabled and executed in one place, `internal/slashcmd`. An ingress turns a message into a `slashcmd.Request` and acts on the returned `Result`; it must not parse commands itself.

## Rules

A message is handled by the system, and never sent to the model, only when **all** of these hold:

| # | Rule | Not a command |
|---|------|---------------|
| R1 | After trimming, it starts with `/` | `please /clear` |
| R2 | It is a single line | `/clear` followed by another line |
| R3 | It has no attachments (image, file, voice) | `/clear` with an image |
| R4 | The name up to the first whitespace is a registered command or alias (case-insensitive) | `/clearx`, `/my-skill` |
| R5 | The name is followed by nothing or by whitespace and arguments | |

A matched message is always answered by the system: a command disabled on the channel replies that it is not available, bad arguments reply with the usage, and a session that cannot run the command (for example `/init` outside an L2 project session) replies with the reason.

Everything else goes to the model unchanged, including `/skill-name …`, which is how skills are invoked by hand. To send a command name to the model as text, double the slash: `//clear what does it do?` reaches the model as `/clear what does it do?`. A `//` not followed by a command name (a code comment such as `// TODO`) is left alone.

Only user messages from interactive ingresses are intercepted. Scheduled task, errand and delegation prompts are never commands: `Session.AskStream` does not parse text and only runs a control operation that an ingress marked with `session.WithControl`.

## Commands

| Command | Alias | Arguments | Effect |
|---------|-------|-----------|--------|
| `/help` | `/?` | | Commands enabled on this channel |
| `/cancel` | | `[<number>… \| <id>… \| all]` | List or cancel running work (below) |
| `/clear` | | | Clear the session's dialogue history |
| `/compact` | | | Compact the context window (no memory save) |
| `/model` | | `[show \| auto \| provider:model [effort]] [--yes]` | View or switch the session's model and thinking effort |
| `/init` | | | Have the agent create or update `AGENTS.md` (L2 sessions with a project directory) |
| `/version` | | | Version number |
| `/myid` | `/openid` | | Your user ID on the channel, for allowlists; disabled in the Web Console |

`/myid` is the only command answered **before** the allowlist check, so a user who is not allowed yet can learn the ID to give an administrator. It touches no session and registers no notification route; every other message or command from such a user is still dropped.

`/clear` and `/compact` are refused while the session is busy rather than queued.

## `/cancel`

```
/cancel            list the running work you can cancel (cancels nothing)
/cancel 2          cancel item 2 of your last list and everything under it
/cancel 1 3        cancel several
/cancel d-dlg_3f   cancel by ID prefix (r- conversation, d- delegation; at least 4 characters, unique)
/cancel all        cancel every conversation you started
```

- Numbers refer to your most recent `/cancel` list in the same session, for 2 minutes. An expired list or a finished task is reported instead of guessed.
- Cancelling a conversation cancels its delegations too, like the Stop button. Cancelling a delegation stops it and its children only; sibling delegations and the conversation continue, and the agent receives a cancelled tool result.
- You see only conversations you started from this ingress and their delegations. Work started from another browser tab, another channel user or the errand Runner is counted, not listed.
- `/cancel all` does not drop queued messages. The Web Console Stop button is unchanged.

## Code

| File | Role |
|------|------|
| `internal/slashcmd/slashcmd.go` | Rules, `Request` / `Result` / `Target`, `Handle`, `IsCommand`, `Name` |
| `internal/slashcmd/commands.go` | Command registry and `/help` |
| `internal/slashcmd/policy.go` | Per-channel enable table (everything absent is enabled) |
| `internal/slashcmd/cancel.go` | `/cancel` listing, number cache, cancellation |
| `internal/session/work.go` | `Session.Work`, `CancelDispatch`, `InitPrompt`, `RunOwner` |
| `internal/session/channel_slash.go` | `SlashTarget(ctx)` for channel adapters |
| `internal/server/slash_web.go` | Web client `Target`, `GET /api/commands?channel=web` |
| `web/src/lib/slashCommands.ts` | Frontend mirror of the rules; the list comes from `/api/commands` |

To add a command, `register` a `Spec` in `commands.go`, add any session capability as a `Target` field implemented in `session/channel_slash.go` and `server/slash_web.go`, and list channels that must not offer it in `policy.go`. `TestHelpMatchesPolicy` checks `/help` against the table for every channel.
