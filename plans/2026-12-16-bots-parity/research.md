# Research: how Orca runs bots, and what GOrca has today

Date: 2026-12-16. Orca source read: `stablyai/orca` @ `a642b9fd` (shallow clone in a temp dir, not vendored).
GOrca base: `origin/main` @ `0114793`.

## 1. Scale

Orca's bot feature is very large. Lines of code, not counting tests:

| Area | LOC |
| --- | --- |
| `src/main/bots` (runtime: controller, chats, items, work, groups, tools, look-around, tidy-up) | ~68.7k |
| `src/shared/bots` + `src/shared/bot-*` (schemas, contracts, copy) | ~28k+ |
| `src/main/connector-cloud` (Slack/GitHub/Linear/Discord through Orca Cloud) | ~11k |
| `src/main/automations` (event/once/bot automations) | ~10k |
| `src/main/telegram` + `src/main/lark` (local connectors) | ~13.4k |
| `src/cli/bots` | ~2.9k |
| `src/renderer/src/components/bots` (UI) | ~129k |

Copying all of it is not realistic. The plan ports Orca's behaviour (the record format, the CLI, the RPC shapes, and the rules the agent reads), not its code layout.

## 2. Where it runs in Orca

- Bots live in `OrcaRuntimeService` (`src/main/runtime/orca-runtime-bots.ts`). That runtime runs in the Electron main process **or** in `orcad`, the headless server (`src/main/orcad`). Electron is not required.
- The `daemon` (`src/main/daemon`) is only the PTY/terminal host plus a "tool relay front" for bot MCP tools. Bot logic does not run there.
- In GOrca, the matching place is `internal/orcadserver` (the `runtimeServer` inside `orcad`). Everything below goes there.

## 3. Data model

### Bot record (`src/shared/bots/bot-record-schemas.ts`)
Key fields: `id, name, hostId, folder (slug), folderWorkspaceId, agent, avatar*, paused, permissionMode, notifications{needsPermission,taskComplete,couldNotFinish}, members[] (who can ask, per connector), slack/slackApps, linear/linearWorkspaces, github, discordServers, telegramBots, larkApps, google, googleAccounts, hostMcpServers, skillProjects, chatSessionId, chatAgent, lookAround, tidyUp, itemsStale, firstRun, importedFrom, sharedFrom, templateId, createdAt, updatedAt` (plus sharing and offer fields).
Records are saved in the profile store (`store.saveBot`). A copy goes into the home folder as `bot.json`.

### Home folder (`src/main/bots/bot-home.ts`)
- Location: `<bots root>/<folder>`. The bots root is `~/.orca/bots` on a real profile and `<userData>/bots` on an isolated one. It is a folder workspace in a hidden "Bots" project group (`isBotsProjectGroup`).
- Files Orca generates and rewrites: `AGENTS.md` (identity and memory rules), `CLAUDE.md` (`@AGENTS.md`), `bot.json`.
- Files seeded once and then owned by the user: `SOUL.md` (who the bot is; its first paragraph is the "specialty" in `bot list`), `MEMORY.md` (one dated line per fact), `memory/<topic>.md`, `memory/journal/YYYY-MM.md` (Orca appends a line when an item closes), `skills/<name>/SKILL.md` (linked for every agent).
- Memory rule: a line may only be removed with `orca bot memory forget --fact`. Orca keeps the last-known MEMORY.md and puts back lines removed any other way (`bot-memory-record.ts`, `bot-turn-end-memory.ts`).

### Chats (`bot-chat-session.ts`, `bot-mail-chat.ts`)
- Every chat is a **structured (native) agent session** whose cwd is the bot's home. There is one ongoing **Home Chat** per person (the owner's; plus one per teammate when shared). Other chats come from `--chat new`, automation runs, threads, and group rooms.
- `bot new-chat` ends the Home Chat (its history stays) and starts a new one, which reads SOUL.md and MEMORY.md again.
- Mail for a closed chat goes to the Home Chat of the person it was for.

### Preamble (`bot-preamble.ts`)
Sent before a session's first message: name line, a "Tools" list (which command for which job), SOUL.md, MEMORY.md (quoted as data and capped by line count), and a "Rules" list. Main rules:
- Hand code work to a worker (`orchestration worker-start --worktree new-child --repo … --agent <own agent>`). Never clone repos inside the home.
- For anything later or recurring, use automations. Use events (`--on`) instead of polling, and `--once/--by` for waits and reminders.
- `NO_REPLY` as the whole final message means stay silent (`shared/bot-quiet-result.ts` defines a tolerant matcher).
- Every commitment gets an Item. Use Needs-you with `--ask/--option` for decisions and Waiting with `--note` when work waits on something external. Close with done or cancel.
- For a PR the bot follows itself, use `automations watch-pr` with a signed-off prompt allowing 2 fix attempts.
- To reach another bot, use `orchestration send --to bot:<name> [--chat new|<id>] [--item n]`.
- First-run rules ride each turn until the owner's first turn ends (`bot-first-run.ts`).
- A later "[Orca rules update]" message replaces the Tools and Rules sections.

### Items (SQLite, `bot-items-schema.ts`)
- `items(uid, number UNIQUE, owner_bot_id, chat_id, source, made_by, title, description, done_means, status CHECK planned|working|waiting|needs_you|done|canceled, question_event, close_note, version, last_event_id, last_activity_at, created_at, updated_at, closed_at, others_last_event_id, snoozed_until, wait_event, acts_for_accounts)`
- `item_links(item_uid, kind CHECK dispatch|pr|url|file|automation, ref, added_event)`
- `item_events(id, item_uid, kind, actor json, …, mail='owed')`. Owed mail is item mail that wakes the owning chat. Owner comments and answers move an item back to In progress.
- Behaviour: optimistic `--expected-version`. Closing is refused while a linked open PR, live worker, or active wait exists (`--force --reason`). An item left Waiting with nothing set to wake it gets a check-back after 3 days. Items go stale after `itemsStale` days.
- The database runs off the main thread (`db-worker`).

### Work (`bot-work-rows.ts`)
`bot_work(id, bot_id, source, external_id, generation, task_id, dispatch_id, host, asked_in_app, current, created_at, closed_at, close_reason)` records which worker or dispatch serves which conversation or thread. It backs `bot work list` and `bot work forget`.

### Groups (`bot-group-store-tables.ts`)
`bot_groups`, `bot_group_messages`, `bot_group_operations`, `bot_group_pending`, … A room has several bots. Each member serves a person's post in its own chat in its own home. Turns are reserved one at a time. A reply that mentions `@Name` wakes that member (`bot-group-mention-handoffs.ts`). Rooms can be stopped, have threads, and run automations.

## 4. How a bot is woken

A bot turn is always a turn submitted to one of its structured sessions. Sources:
1. The owner types in the chat (UI or mobile).
2. Orchestration mail to `bot:<name>`: a handoff or question from another bot or agent, worker reports (`worker_done`), or item mail. Mail goes to the target chat if it takes mail, otherwise to the Home Chat. A paused bot holds mail (`bot-paused-mail.ts`). After a restart, held mail is delivered (`bot-chat-restart-wake.ts`).
3. Automation runs: schedule, `--once --by` (reminder or deadline), and `--on` events. They run in a new chat, the making chat, the Home Chat, or `chat:<id>` (`--runs-in`). `--results-to` picks where the final message goes.
4. Connector events: a Slack mention or DM, a GitHub mention or review request, a Linear assignment, Telegram, Lark. These go to the thread's chat. The final message is posted back as the bot, and `bot reply` handles posting in the middle of a turn.
5. Background completion: Claude background tasks finishing after the turn start a later turn (`bot-background-completion-wakeup.ts`).
6. Look around (scheduled, read-only, produces suggestions) and Tidy-up (nightly memory cleanup with no tools). These are separate background runs, not chat turns.

At turn end (`bot-turn-ended.ts`), Orca settles the request (answered, or quiet via `NO_REPLY`), checks memory, closes finished task chats, and marks the group room unread.

## 5. Automations (`shared/automation-event-triggers.ts`, `cli/automations/*`)
- Event kinds: `slack: mentioned|message|reaction`; `github: issue_opened, pr_opened, pr_pushed, pr_merged, comment, review_comment, review, mentioned, review_requested, assigned, ci_failed, ci_passed, ci_finished, pr_conflicted, pr_closed, pr_ready, labeled, issue_closed, deploy_finished, security_alert, workflow_finished`; `linear: assigned, mentioned, issue_created, issue_moved`; `webhook: call`; `gmail: new_email`; `calendar: starting_soon`.
- Filters: `in=`, `subject=`, `from=`, `except=`, `label=`, `project=`, `on=mine`, `run=`, `contains=`.
- `--once` with `--by <ISO>` is a wait. With no `--by`, it wakes once after 7 days. With `--by` and no `--on`, it is a reminder.
- `watch-pr owner/repo#n` is a `--once` wait on `ci_finished` (or `ci_passed` + `ci_failed`), `pr_conflicted`, `pr_merged`, `pr_closed`, `review`, `review_comment` and `comment`, for that PR, with a 2 h deadline (`--for`/`--by`). Limits are in `bot-pr-watch-*` (3 CI/conflict cycles, 10 comment-only wakes, a 3-day inactivity cutoff).
- `trigger-options --bot` lists what this bot can use now, based on its connectors and its cloud's features.

## 6. Connectors and tools: local or cloud?

| Piece | Orca transport | Needs Orca Cloud or account? | GOrca option |
| --- | --- | --- | --- |
| GitHub events (all `github.*`, `watch-pr`) | Orca Cloud GitHub App plus a `connector-wake` worker; host long-polls `connector-poll-client` | **Yes** | **Replace**: local poller using the user's `gh` auth (`gh api`) for PR state, checks, reviews and comments. Repo-wide events (issue_opened, labeled, …) via polling `/repos/{r}/events` or `issues?since=`. Not real-time (30–120 s). |
| GitHub "act" (comment, review) | Bot uses `gh` as the owner | No | Same (`gh`). The bot's own GitHub identity is cloud-only, so drop it. |
| Slack (as the bot) | Orca Cloud Slack app | **Yes** | Later: the user's **own Slack app** over Socket Mode (bot + app tokens kept locally). Otherwise drop. |
| Linear events and the asks-as-bot agent session | Orca Cloud | **Yes** | Later: personal API key plus polling (`orca linear …` already works with a local key in Orca). |
| Discord | Orca Cloud | **Yes** | **Drop**. |
| Webhooks (`webhook.call`) | Orca Cloud public URL | **Yes** | **Replace**: an orcad HTTP endpoint (loopback, tailnet or LAN) with a per-hook secret. No public URL unless the user tunnels it. |
| Telegram | Local Bot API long polling. One-tap pairing uses the cloud once; `bots.telegram.connectToken` takes a manual token | Optional | Later: manual BotFather token plus local long polling. |
| Feishu/Lark | Local host | No (QR pairing goes through Lark) | Optional, low priority. |
| iMessage | Local macOS | No | Drop for now (permissions burden). |
| Google (Gmail, Calendar, Drive, Docs, Sheets) | The user's own Google OAuth client on this host ("no Orca Cloud involvement") | No | Later, large. |
| Composio | The owner's own Composio key; the relay adds headers | No (Composio's SaaS) | Later. |
| Bot MCP tools (`bot tools add/connect`) | Per-bot tools file in the home, given at launch (Claude `--mcp-config`, Codex thread config). Local relay front for OAuth/header injection | No | Port a simple version: per-bot `tools.json` and launch args. MCP OAuth is local. |
| Bot sharing, team shares, remote offers, access requests, `--on-client` paired bots | Orca account and Cloud | **Yes** | **Drop** (local-only GOrca). Paired-server bots could come later over GOrca's own pairing. |
| Push notifications for bots | Orca Cloud push | Yes | Reuse GOrca's existing `pushgateway` / mobile notifications if possible. Otherwise drop. |
| Bot import (OpenClaw, Hermes, OpenBot) | Local read-only file reads with secret filtering (`bot import read`) | No | Port. It is mostly a prompt plus a filtered reader. |
| Look around and Tidy-up | Local background structured runs | No | Port. |

## 7. GOrca today (scout)

- **Orca profile import already brings bots over**: `profile/import.go:735` (`scrubMachineBoundSafeStorageBlobsTx`) copies the `bots` domain, after scrubbing machine-bound blobs. Old sessions come in through `importLegacySQLiteSessions` (`agent_sessions.go:636`). So an imported bot record can carry Orca's `chatSessionId`, `folderWorkspaceId` and a `folder` that points at `~/.orca/bots/<slug>`. Plan P1 normalizes these records to imported and paused, and never writes to Orca's home.
- **Session tool tokens**: `agentSessionManager.toolTokens` (`agent_sessions.go:450`) maps a `tt_…` token to its session, and sessions get `ORCA_AGENT_SESSION_TOOL_TOKEN`. That token, not the env session id or cwd, is the trusted way to tell which session is calling.
- **CLI launcher**: `cli_launcher.go:417` sets `ORCA_CLI_COMMAND` to the GOrca launcher for sessions. `orcacli/args.go:460` reads it.
- **Store**: `internal/orcadserver/profile/store.go` is the SQLite profile store with raw JSON domains (`ReadRawDomain` and `MutateDomains`). There is a `bots` domain already. `modernc.org/sqlite` (pure Go, `CGO_ENABLED=0`) is available for a separate `bots.db`.
- **Bots RPC**: `domains_misc_rpc.go:3355-3428` (`dispatchBotsDomain`). `bots.list`, `roster`, `create` and `delete` save free-form JSON. The rest return empty stubs, and the default case answers `ok` (silently). `dispatchWebhooksDomain` is stubbed. Routing is at `domains_misc_rpc.go:204`.
- **CLI**: `internal/orcacli/specs_gen.go` has every `bot …` command spec (copied from Orca), including `bot chats`, `bot item *`, `bot work`, `bot tools`, `bot import`, `bot google-setup`, and `bot composio`. `local_commands.go:338-381` refuses `automations trigger-options`, `watch-pr`, `--bot`, `--on` and `--once`.
- **Structured sessions**: `agent_sessions.go` (`agentSessionManager`) supports **claude** (stream-json) and **codex** (app-server) through a detached relay worker. It handles create, send, queued turns, turn end (`"result"` at ~3409), history, approvals and attachments. Sessions get `ORCA_AGENT_SESSION_ID` and `ORCA_WORKSPACE_ID` in their env, so the CLI can tell which session (and so which bot) is calling.
- **Automations**: `automations_*.go` covers schedules (preset, cron, RRULE), precheck, retention, and a structured chat run (`automations_exec_chat.go`). There are no events, `--once`, or bot targets yet.
- **Orchestration**: `orchestration_rpc.go` and `orchestration_workers.go` keep a JSON state file (`orchestration-state.json`). `--to` accepts `dispatch:` or a raw handle. Delivery (`orchestration_delivery.go:230`) **only types into `term_` terminals**. Any other mailbox stays "queued" forever. Bots need delivery into structured sessions as turns.
- **Workspaces**: folder workspaces and project groups exist (`folder_workspace_update.go`, `ProjectGroups`), so a bot home can be a folder workspace in a hidden group.
- **UI**: native GPU UI (`internal/ui`, mygo). It has `chatpane` (a structured chat view), a `sidebar` with projects and agents, and `automations`. It has **no bots UI**.
- **Mobile**: GOrca speaks Orca's RPC to Orca Mobile. If `bots.*` replies use Orca's shapes, the mobile Bots screens can work without a GOrca UI.

## 8. Takeaways

1. The lowest-risk core is: bot record, home folder, Home Chat (structured session), preamble, CLI caller identity, mail into structured sessions, items, work, and bot automations (schedule plus `--once`). None of it needs any cloud.
2. Events: GitHub through the local `gh` poller and webhooks through a local endpoint cover most of what bots wake on. Slack, Linear and Telegram are optional local-credential connectors. Discord, sharing and cloud push are out.
3. Keep the profile, bots root and `bots.db` separate from Orca's `~/.orca/bots`, so GOrca and Orca never write into the same bot home.

## 9. Orca Mobile: bots methods its screens call

This is a string match of `bots.*` method names in `stablyai/orca/mobile` against the runtime's RPC method list, done on 2026-12-16. A few may be i18n keys with the same names, so P1 verifies the list against a paired phone as part of its done-means (plan.md, P1 "Mobile check").

`bots.list, roster, agentChoices, create, update, delete, avatar.read, avatar.upload, chat.open, chat.reset, chatTree, chats, chats.open, chats.own, chats.search, session.start, request.outcome, sendRunAgain, kickoff.retry, activity, items.owner.list, items.owner.show, items.owner.comment, items.owner.status, items.owner.snooze, items.owner.opened, memory.edit, memory.forget, memory.history, memory.undo, tidyUp.get, tidyUp.now, tidyUp.undo, lookAround.lookNow, suggestions.start, suggestions.dismiss, upNext.seen, upNext.unseen, groups.create, groups.list, groups.read, groups.send, groups.stop, groups.newThread, groups.update, groups.delete, groups.reorder, groups.turnRows, tools.list, tools.add, tools.remove, tools.connect, tools.details, import.sources, takeOver, offer.answer, composio.apps, connect.start, slack.state, github.state, linear.state, access.list, access.decide, access.redeem, share.status, share.view`

Methods for dropped features (`access.*`, `share.*`, `offer.answer`, `connect.start`, `*.state`, `composio.apps`) keep **empty stubs of the right shape** for good, so mobile screens show "not connected" or "none" instead of an error.

## Decisions (settled 2026-12-16, replacing the earlier open questions)
- Bot homes live only under the GOrca profile (`<profileRoot>/bots`). Importing `~/.orca/bots` is optional, reads only, and copies files. Generated files and tools/credentials are not copied, and symlinks are not followed.
- Bots support claude and codex first.
- GitHub events come from a local `gh` poller. Webhooks are local only.
- No connectors in the core.
- CLI and Orca Mobile come before a native UI. RPC does not wait on UI.
- Dropped: Discord, sharing and team shares, remote offers, cloud push.
