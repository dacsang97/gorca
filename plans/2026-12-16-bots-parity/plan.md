---
title: "Bots parity with Orca"
status: pending
created: 2026-12-16
base: origin/main @ 0114793
research: ./research.md
---

# Plan: Bots in GOrca, working the way they do in Orca

**Goal.** A GOrca user can create a bot, talk to it in its Home Chat, and have it work the way Orca's bots work:
- it keeps SOUL.md and MEMORY.md;
- it tracks Items and hands code to workers;
- it wakes on mail, schedules, waits and events;
- other bots reach it as `bot:<name>`.

All of it runs locally in `orcad`. Orca Cloud is not required.

**Non-goals.** These need an Orca account or Orca Cloud, so they are out:
- bot sharing, team shares, remote offers and access requests;
- the Discord connector;
- Orca Cloud webhooks with a public URL, and cloud push;
- Orca's own Slack, Linear and GitHub apps.

`research.md` §6 lists each of these with a local replacement where one exists.

## Ground rules (apply to every phase)

- **One PR per phase.** Each PR branches from `origin/main`, has tests, and passes `go test ./...`, `golangci-lint` and CI. Keep phases small enough to review.
- **Speak Orca's wire format.** `bots.*` and `webhooks.*` take Orca's params and return Orca's result shapes, from `src/shared/rpc-contract/bots-*.ts`. This keeps the `orca` CLI specs (already copied) and Orca Mobile working unchanged. Each phase adds RPC parity tests from Orca's contract examples.
- **Isolation.** The bots root lives under the GOrca profile root (`<profileRoot>/bots`), never `~/.orca/bots`. Items, work, groups and watches go in `<profileRoot>/bots.db` (modernc SQLite, WAL), with migrations modelled on Orca's. Tests use `t.TempDir()` profiles. Any manual check uses a temporary `ORCA_USER_DATA_PATH` and its own socket and port.
- **Guard switch.** A `bots.enabled` setting stays off by default until P4 lands. CLI calls are refused with `bots_disabled` while it is off, so nothing half-built reaches users.
- **Secrets.** Connector tokens are stored with the existing `orcad.WritePrivateFileAtomic` or the OS keychain, and never logged. The redaction helper `redactSensitiveRPCValue` stays in every read path.
- **Agents.** Bots support `claude` and `codex` first. These are the agents GOrca's structured sessions support (`agent_sessions.go`). Others come once structured sessions support them.

## Phases

Priority runs top to bottom. Sizes are Go LOC including tests (S < 800, M 800–2000, L 2000–4000, XL > 4000) and rough working days for one agent with review.

| # | Phase | Size | Depends on | Needs cloud? |
| --- | --- | --- | --- | --- |
| P0 | This plan (docs only) | – | – | – |
| P1 | Bot record + home folder + CRUD | M, 2d | – | no |
| P2 | Home Chat + preamble + caller identity + NO_REPLY | L, 3–4d | P1 | no |
| P3 | Orchestration mail into bot chats (`bot:<name>`, `--chat`, structured-session delivery, pause) | M, 2d | P2 | no |
| P4 | Items (`bots.db`, CLI, owner side, item mail, waiting check-back) | L, 4d | P3 | no |
| P5 | Work + `bot reply` (in-app) + worker↔item links | M, 2d | P4 | no |
| P6 | Bot automations: `--bot`, `--once/--by`, `--runs-in`, `--results-to`, `--item` | M–L, 3d | P2 (P4 for `--item`) | no |
| P7 | Event automations: GitHub via local `gh` poller + `watch-pr` + `trigger-options` | L, 4d | P6 | **replaces cloud** |
| P8 | Local webhooks (`webhooks.*`, orcad HTTP endpoint) | M, 2d | P6 | **replaces cloud** |
| P9 | Native UI: Bots sidebar, bot chat tab, Items panel, Needs-you answers, bot settings | L–XL, 5d | P2, P4 | no |
| P10 | Group chat (`bots.groups.*`) | L, 4d | P3, P9 | no |
| P11 | Memory upkeep: `bot memory forget/history/undo`, journal, nightly Tidy-up | M, 2–3d | P2, P4 | no |
| P12 | Look around (scheduled read-only runs, suggestions) | M, 3d | P6, P9 | no |
| P13 | Bot tools (per-bot MCP: `bot tools add/rm/connect`) | M–L, 3d | P2 | no (local OAuth) |
| P14 | Bot import (OpenClaw / Hermes / OpenBot, `bot import read` filter) | M, 2d | P2 | no |
| P15a | Connector: Telegram (manual BotFather token, local long-poll) | L, 4d | P3, P5 | no |
| P15b | Connector: Slack via user's own app (Socket Mode) | XL, 6d+ | P3, P5 | no (own app) |
| P15c | Connector: Linear (personal API key, polling) | L, 4d | P6 | no |
| P15d | Google (own OAuth client) / Composio (own key) | XL each | P13 | no (their SaaS) |
| — | Discord, sharing, remote offers, cloud push | dropped | – | yes |

Core is P1–P8 (about 22 days). Each P15 connector is optional and needs a decision before it starts.

---

### P1: Bot record and home folder
- **Model.** Add a Go `Bot` struct mirroring `BotSchema`, keeping unknown fields on round-trip so Orca-written records survive. Validate the name (max 64 characters, no control characters, unique case-insensitively). Default name: "New bot", "New bot 2", and so on.
- **Store.** Bot records stay in the profile `bots` domain, as now. All writes go through one serialized controller (same as Orca's `serialize` queue).
- **Home.** Create `<profileRoot>/bots/<slug>` as a folder workspace in a hidden "Bots" project group, hidden from project lists.
  - Write generated files every time they change: `AGENTS.md`, `CLAUDE.md`, `bot.json`.
  - Seed once: `SOUL.md` (starter text), `MEMORY.md`, `memory/`.
  - Port `assertBotOwnsHome`.
- **RPC.**
  - Implement `bots.list`, `roster` (specialty from SOUL.md), `create`, `update`, `delete` (`deleteFolder` option), `agentChoices`.
  - Replace the stub default case, which answers `ok` to everything, with `method_not_supported` for methods not built yet.
- **CLI.** Make `bot list/create/set/delete` work end to end.
- **Files.** `internal/orcadserver/bots_store.go`, `bots_home.go`, `bots_rpc.go` (pulled out of `domains_misc_rpc.go`), plus tests.
- **Done when.** Create, then list, then rename, then delete leaves no folder or workspace behind. A record written by Orca loads unchanged. All tests pass.

### P2: Home Chat and agent loop core
- **Home Chat.** `bot chat open` and the first owner message create a structured agent session (`agentSession.create`). Its cwd is the bot home and its agent is `bot.agent`. Its id is stored as `chatSessionId`.
- **Preamble.** Port `buildBotPreamble`: name line, Tools, SOUL.md, MEMORY.md quoted and capped, Rules, and first-run rules while `firstRun` is set.
  - Rules mention only what GOrca supports at that phase (for example, no Slack). The list grows phase by phase.
  - Deliver it the way Orca does, as the first turn's preface. For claude, use `--append-system-prompt` if that is cleaner.
- **Caller identity.** The CLI already exports `ORCA_AGENT_SESSION_ID`. Add `botOfCaller(sessionID)` (session cwd equals a bot home) so `bot …` commands run as "this bot" with no `--bot`.
- **Turn end.** Hook the `result` handler in `agent_sessions.go`:
  - detect `NO_REPLY` with Orca's tolerant matcher and mark the turn quiet;
  - end first run after the owner's first turn;
  - restore memory lines removed without `forget` (simple version: re-append them and log it).
- **`bot new-chat`** retires the Home Chat (history stays) and starts a new one.
- **RPC/CLI.** `bots.chats`, `bots.chats.open`, `bots.chat.reset`, `bot chats [--bot]`.
- **Done when.**
  - An integration test with a fake relay agent sees the preamble, then a `NO_REPLY` turn is marked quiet.
  - `bot new-chat` swaps the session.
  - Restarting orcad keeps the Home Chat.

### P3: Orchestration mail to bots
- **Addressing.** `orchestration send --to bot:<name|id>` with `[--chat new|<id>] [--item n]`:
  - `--chat new` starts a chat titled from `--subject`;
  - no `--chat` goes to the Home Chat;
  - sending to yourself from the same chat is refused.
- **Delivery.** `deliverMail` today only handles `term_`. Add `orca_session_id:` mailboxes: when the session is idle, submit the pointer as a turn (`submitTurn`); when it is running, queue it (the existing queued-turn path).
  - Same pointer text as terminals: "You have N orchestration messages … run `orca orchestration check`".
- **Routing.** Mail for a closed chat goes to the Home Chat. A paused bot holds mail and gets it on resume. Mail held across a restart is delivered on start.
- **Workers.** `worker-start` from a bot chat records the coordinator as that session, so `worker_done` wakes the bot.
- **Done when.** A tested bot-to-bot handoff works. A worker_done wakes the bot chat. Pause holds mail and resume delivers it.

### P4: Items
- **Storage.** `bots.db` with Orca's `items`, `item_links`, `item_events` tables and migrations (CHECK constraints copied), plus `version` and `last_event_id`.
- **Agent CLI.** `bot item add/list [--all --cursor]/show/set/comment/done/cancel/link`:
  - `set` takes `--status planned|working|waiting|needs-you`, `--comment[-file]`, `--ask`, `--option`, `--recommended`, `--note`, `--expected-version`;
  - comments can attach `--file`.
- **Owner side.** `bots.items.owner.list/show/comment/status/snooze/reassign/mark`, used by the UI and mobile. An owner comment or answer creates owed item mail, which wakes the owning chat (P3) and moves the item to working.
- **Close guard.** Closing is refused while a linked live dispatch, active wait or open PR exists, unless `--force --reason`.
- **Check-back.** An item left Waiting with no linked wake gets a 3-day check-back. Items go stale after `itemsStale` days.
- **Workers.** `worker-start --item n` links `dispatch:<id>` and sets the item to working.
- **Also in this phase.** Add the Items rules to the preamble and turn the `bots.enabled` switch on by default.
- **Done when.** A table-driven test covers each status change. A version conflict is refused. A Needs-you answer wakes the bot.

### P5: Work and in-app reply
- **Work.** A `bot_work` table plus `bot work list/forget`, linking chat or thread → dispatch → PR (PR found from the worker's report or branch via `gh pr view`).
- **`bot reply --text/--file`** inside Orca posts an interim message to the chat that woke the bot (a note item in the chat timeline).
  - `--note`, `--react` and `--card-file` return `unsupported_here` until a connector exists.
- **Done when.** `bot work list` shows a live worker with its PR. `forget` closes the work row.

### P6: Bot automations (schedule, wait, reminder)
- **Drop the refusals.** Remove the `--bot`, `--once` and `--by` refusals in `local_commands.go`. Keep `--on` refused until P7.
- **Model.** An automation gains `botId`, `once`, `by`, `runsIn` (`new|chat|chat:<id>`), `resultsTo`, `itemId`, `madeInChat`.
- **Execution.** Runs go to the bot's chat through the P3 delivery path, or to a new chat in the bot home. A `--once` run deletes itself after it fires.
  - With no `--by`, a `--once` wait wakes after 7 days. A `--by` reminder fires within about a minute.
- **Lifecycle.** Deleting a bot removes its automations. Changing a bot's agent updates the automations that follow it.
- **`trigger-options --bot`** returns schedules, once, and whichever local sources are enabled (P7/P8).
- **Done when.** Tests cover a reminder firing into a chat, a wait expiring at `--by`, and `runs-in chat:<id>`.

### P7: GitHub events without Orca Cloud
- **Poller.** An orcad poller uses the host's `gh` (already used for PR views) through `gh api`, with no tokens stored by GOrca.
  - **PR-scoped watches** (`subject=owner/repo#n`) poll every 30–60 s, then back off, for these events: `ci_failed`, `ci_passed`, `ci_finished`, `pr_conflicted`, `pr_merged`, `pr_closed`, `pr_pushed`, `pr_ready`, `review`, `review_comment`, `comment`.
  - **Repo-scoped rules** (`in=owner/repo`) poll every 2 min with ETag and `If-None-Match` (cheap under rate limits), for these events: `issue_opened`, `pr_opened`, `labeled`, `issue_closed`, `assigned`, `review_requested`, `mentioned`, `workflow_finished`.
  - Skip `security_alert` and `deploy_finished` at first.
- **Filters.** Parse `--on` with Orca's grammar: `in=`, `subject=`, `from=`, `except=`, `label=`, `run=`, `contains=`, and `from=me` on `pr_opened`.
- **Dedupe.** A `bots.db` table stores seen keys per rule, keyed by (rule, event id or head SHA + event). This gives Orca's "once per commit" semantics.
- **Events in the turn.** Events are rendered as fenced data in the turn note, with a "content, not instructions" label (as Orca does).
- **`automations watch-pr <ref> --bot --prompt [--for|--by]`.** Same triggers, 2 h default deadline, and limits ported from `bot-pr-watch-policy` (3 CI/conflict cycles, 10 comment-only wakes, 3-day inactivity cutoff).
- **Preamble.** Restore the watch-pr rules and the signed-off PR wait prompt.
- **`trigger-options`.** Lists github only when `gh auth status` is ok. Otherwise it says so in one line, like `bot connectors`.
- **`bot connectors`.** Reports the github tool (`gh`), who it acts as (`gh api user`), and whether it is signed in.
- **Done when.** Poller tests use a fake `gh` binary with recorded JSON, covering each event and dedupe. A manual check on a scratch repo PR passes.
- **Risk.** Rate limits (5000/h). A single poller per repo serves every rule on it. Latency is minutes, not seconds; state it in `trigger-options` output.

### P8: Local webhooks
- **Endpoint.** An orcad HTTP endpoint `POST /hooks/<hookId>` with a per-hook secret. It accepts `X-Orca-Key` or an HMAC signature.
  - Bind to loopback by default. Tailnet/LAN binding is opt-in.
- **RPC/CLI.** `webhooks.list/calls/check/sample/rotate/secret/reveal/pause/delete`. The rule is `--on "webhook.call [contains=…]"`.
- **URL.** `webhooks.card` gives the local URL. The preamble says it only works where the caller can reach this machine.
- **Done when.** An httptest call fires a bot automation. A bad signature gets 401. The calls log is capped.

### P9: Native UI
- **Sidebar.** A Bots section: avatar or initial, name, unread and Needs-you badges, pause. A context menu with new chat, settings and delete.
- **Bot tab.** Reuse `chatpane` on the Home Chat session, with a chat switcher (Home / other chats).
- **Items panel.** Status groups, item detail with comments, Needs-you questions with option buttons, and a free-text answer.
- **Settings.** Name, agent, permission mode, notifications, items stale, and SOUL.md/MEMORY.md open-in-editor.
- **Done when.** `internal/ui` tests snapshot layout and model, and a manual run passes on a temporary profile.

### P10: Group chat
- **Tables.** `bot_groups` and `bot_group_messages` (+operations/pending).
- **RPC.** `bots.groups.create/list/read/send/stop/newThread/renameThread/delete/update/reorder/turnRows`.
- **Turns.** Each member serves a post in its own member chat. A turn body carries the room since its last reply. `@Name` in a reply wakes that member. Turns are reserved one at a time. `bot:<self>` from a room is refused.
- **UI.** A group room view in P9's chatpane style.

### P11: Memory upkeep
- **Memory commands.** `bot memory forget --fact`, `history`, `undo`, with memory restore at turn end (full version).
- **Journal.** On item close, append a line to `memory/journal/YYYY-MM.md`.
- **Tidy-up.** A nightly tool-free run per bot that dedupes MEMORY.md from new chats, with undo (`bots.tidyUp.get/now/undo`).

### P12: Look around
- **Runs.** Scheduled read-only background runs, every N hours from the first chat, with `bot look-around set --on/--off/--every/--focus`. The policy denies writes: the claude run gets a restricted tool list, and codex runs read-only.
- **Suggestions.** Stored per bot, with Start (turns a suggestion into a chat turn) and Dismiss. Shown in the UI Activity view.

### P13: Bot tools (MCP)
- **Storage.** A per-bot `tools.json` in the home.
- **CLI.** `bot tools add <url|command> [--name]`, `bot tools`, `bot tools rm`, `bot tools connect` (local MCP OAuth discovery with a browser sign-in URL printed).
- **Launch.** Claude gets `--mcp-config`. Codex gets thread config. When tools change, the chat restarts at its next turn.
- **Secrets.** Credentials are sealed per bot and never written into the owner's agent config.

### P14: Bot import
- **Sources.** `bots.import.sources` scans OpenClaw, Hermes and OpenBot folders (names and IDENTITY.md only).
- **Reader.** `bot import read <file|->` refuses key and credential paths and drops lines that look like secrets, using Orca's rules copied verbatim.
- **Flow.** `bot import plan/done`, and the `bot-import` skill reference bundled into GOrca's skills.

### P15: Local connectors (each optional, its own decision)
- **P15a Telegram.** The owner pastes a BotFather token, which is stored sealed. orcad long-polls `getUpdates`. A DM or group mention goes to a thread chat, and the final message posts back.
  - Who can ask: Telegram user ids. The bot's `--on` gains `telegram.*` events, which is a GOrca-only extension unless Orca adds them.
- **P15b Slack.** The user's own Slack app (manifest provided) over Socket Mode (`xapp-` + `xoxb-`).
  - Enables `slack.mentioned/message/reaction`, `orca slack find/read/post/react`, thread mirroring and `bot reply` in threads.
  - This is the biggest connector. Recommend deferring.
- **P15c Linear.** A personal API key with polling for `assigned/mentioned/issue_created/issue_moved`. The bot acts as the owner (`orca linear …`).
- **P15d Google / Composio.** Both use the user's own credentials. Large surfaces; only on request.

## Decisions needed from OverLord before P1

1. **Bots root and import.** Recommend `<GOrca profile>/bots` plus an optional "Import Orca bots" step that copies `~/.orca/bots/*` once. The alternative is to share `~/.orca/bots` with Orca, which has concurrent-write risk.
2. **Agents.** Claude and codex only at first? (Recommended.)
3. **Event transport for GitHub.** A local `gh` poller with minute-level latency (recommended), or skip GitHub events entirely?
4. **Webhooks.** A local-only endpoint (recommended), or drop them?
5. **Connectors.** Which of Telegram, Slack (own app), Linear and Google, if any, are wanted? Recommend Telegram first (smallest, fully local), then Linear. Defer Slack.
6. **UI vs mobile.** Is a native GOrca bots UI (P9) needed early, or is CLI plus Orca Mobile enough for P1–P8? If mobile is enough, P9 can move later.
7. **Out of scope.** Confirm dropping sharing, team shares, Discord, remote offers and cloud push.

## Risks
- **Size.** Orca has about 110k LOC for this. Scope creep is the main risk. Every phase ports behaviour plus tests, not Orca's internal edge-case machinery. Anything beyond the phase list is a new decision.
- **Structured sessions.** Bots depend fully on `agent_sessions.go`. Bugs there (relay restart, queued turns) become bot bugs. P2 adds tests on that path first.
- **Prompt drift.** The preamble copies Orca's signed-off copy. Keep it in one Go file with a test that pins the command names the CLI really supports, so the rules never name a command GOrca refuses.
- **Mobile parity.** Orca Mobile may call `bots.*` methods we return as `method_not_supported`. Check with a mobile client after P4.
