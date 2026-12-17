---
title: "Bots parity with Orca"
status: pending
created: 2026-12-16
revised: 2026-12-16 (review of PR #171 at b69f3f5)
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

## Decisions (settled by OverLord on 2026-12-16)

1. **Bot homes** live under the GOrca profile only, at `<profileRoot>/bots`. Importing `~/.orca/bots` is optional, reads only, and copies files (P1).
2. **Agents.** Bots support claude and codex first.
3. **GitHub events** come from a local `gh` poller, with latency of a minute or more (P7).
4. **Webhooks** are local only (P8).
5. **No connector is in the core.** Telegram, Slack, Linear and Google stay optional (P15), each needing its own decision.
6. **CLI and Orca Mobile come before a native UI.** Bot RPC is built independently of the UI (P9 is UI only).
7. **Dropped:** Discord, bot sharing and team shares, remote offers, and cloud push.

## Ground rules (apply to every phase)

- **One PR per phase.** Each PR branches from `origin/main`, has tests, and passes `go test ./...`, `golangci-lint` and CI.
- **Speak Orca's wire format.** `bots.*` and `webhooks.*` take Orca's params and return Orca's result shapes, from `src/shared/rpc-contract/bots-*.ts`. Each phase adds parity tests for the methods it builds.
- **Mobile parity from P1** (review #4):
  - P1 freezes the list of methods Orca Mobile's Bots screens call (research.md §9) into a Go table.
  - **Read** methods (list, show, read, state, history, …) get an **empty result with the right shape** until their phase lands.
  - **Write** methods in the table that are not built yet (`groups.send`, `memory.forget/edit`, `tools.add`, `suggestions.start`, …) return an RPC **error** `not_supported_yet` (Orca's error envelope, so mobile shows its failure copy). They never return `{"ok":true}`, which would pretend a write happened.
  - P1 has a test that every listed read method returns its shape and every listed write method returns `not_supported_yet`.
  - Unknown `bots.*` methods outside the tables refuse too (`bots_disabled` while off, else `not_supported_yet`), never `ok`; a test checks every mobile-allowed `bots.*` method in the RPC catalog is in a table.
- **`bots.enabled` guard** at the **RPC layer** (review #4):
  - It is off by default.
  - While it is off, every write (`bots.create/update/delete`, chat, items and the rest) returns `bots_disabled`. Reads return empty lists.
  - P1 also stops `bots.create` from storing free-form JSON: it validates against `BotSchema` and drops unknown top-level keys from client input.
  - It stays off by default until P9 (bots UI) and the Orca Mobile check (decided 2026-12-16).
- **Isolation:**
  - Bots root at `<profileRoot>/bots`; items, work, groups and watches in `<profileRoot>/bots.db` (modernc SQLite, WAL).
  - Unit and integration tests use `t.TempDir()` profiles and a **fake relay agent** (a Go test binary that speaks claude stream-json and codex app-server).
  - Manual checks use a temporary `ORCA_USER_DATA_PATH`, a temporary `CLAUDE_CONFIG_DIR` and `CODEX_HOME` (review #11), and their own socket and port.
  - A CI test pins the env of a bot session: `ORCA_CLI_COMMAND` must point at the GOrca launcher (`<UserDataRoot>/cli/bin`, `cli_launcher.go:417`), never at an Orca install.
- **Never write into Orca's data.** No code path writes to `~/.orca/**`. Tests that import an Orca profile use a fake `~/.orca` in a tempdir and check that **no byte changed** (hash every file before and after).
- **Secrets.** Connector and tool tokens are stored with `orcad.WritePrivateFileAtomic` or the OS keychain, and never logged. `redactSensitiveRPCValue` stays in every read path.
- **Preamble honesty** (review #10):
  - The preamble only names commands GOrca supports at that phase.
  - A "pin command names" test runs from P2 on. It parses every `` `orca …` `` in the preamble and fails if the command isn't in `specs_gen.go` or is refused in `local_commands.go`.
  - Each later phase adds its own rules (for example the watch-pr rules in P7 and the connectors rule only when `bot connectors` works).

## Phases

Sizes are Go LOC including tests (S < 800, M 800–2000, L 2000–4000, XL > 4000). Days are for one agent with review, **with padding stated** (review #14): base estimate plus padding.

| # | Phase | Size | Days (base + pad) | Depends on |
| --- | --- | --- | --- | --- |
| P0 | This plan (docs only) | – | – | – |
| P1 | Bot record, home, CRUD, **Orca import safety**, mobile stubs, RPC guard | M–L | 2.5 + 1 | – |
| P2 | Home Chat, shared preamble path, tool-token caller identity, unattended permissions, NO_REPLY, turn-end settlement | L | 4 + 2 | P1 |
| P3 | Mail to bots: `bot:<name>`, `--chat`, atomic delivery into structured sessions, inline mail, pause | M | 2 + 1 | P2 |
| P4 | Items: `bots.db`, CLI, owner side, idempotent item mail, check-back (bots stay off by default) | L | 4 + 1.5 | P3 |
| P5 | Work, in-app `bot reply`, worker↔item links, `worktree ps` bot column | M | 2 + 0.5 | P4 |
| P6 | Bot automations: `--bot`, `--once/--by`, `--runs-in`, `--results-to`, `--item` | M–L | 3 + 1 | **P3** (P4 for `--item`) |
| P7 | GitHub events via local `gh` (GraphQL per PR + notifications) with author filter; `watch-pr`, `trigger-options` | L | 4 + 2.5 | P6 |
| P8 | Local webhooks (separate listener, HMAC with replay protection) | M | 2 + 1 | P6 |
| P9 | Native UI (UI only, on top of existing RPC) | L–XL | 5 + 2 | P2, P4 |
| P10 | Group chat RPC and runtime (UI view lands with or after P9) | L | 4 + 1.5 | P3 |
| P11 | Memory upkeep: forget/history/undo, journal, nightly Tidy-up | M | 2.5 + 1 | P2, P4 |
| P12 | Look around RPC and runtime (suggestions shown in P9 or mobile) | M | 3 + 1 | P6 |
| P13 | Bot tools (per-bot MCP) | M–L | 3 + 1 | P2 |
| P14 | Bot import from OpenClaw / Hermes / OpenBot | M | 2 + 0.5 | P2 |
| P15a–d | Optional connectors (Telegram, Slack own-app, Linear, Google/Composio) | L–XL each | separate decision | P3, P5, P6 |

The core is P1–P8: about **23.5 base days plus 10.5 padding, so about 34 days**. The padding is largest in P2 (structured-session edge cases: relay restart, compaction, approvals) and P7 (GitHub API shape, rate limits, dedupe).

---

### P1: Bot record, home, CRUD, and import safety (review #1, #4)

**Record.**
- Add a Go `Bot` struct mirroring `BotSchema` that keeps unknown fields on round-trip.
- Name rules: at most 64 characters, no control characters, unique case-insensitively. The default name is "New bot", then "New bot 2", and so on.
- All writes go through one serialized controller.

**Already imported Orca records.** Profile import already copies the `bots` domain (`profile/import.go:735`, `scrubMachineBoundSafeStorageBlobsTx`) and old sessions (`importLegacySQLiteSessions`). GOrca stamps `homeOrigin: "gorca"` on every bot it creates or imports. On load, a record counts as **imported from Orca** only when it has **no such marker and** its home does not sit directly in `<profileRoot>/bots` (its `folderWorkspaceId` names no folder workspace there). So an Orca record or an older GOrca stub record (no marker, no home) is normalized. A marked GOrca bot that lost its folder workspace is **not** normalized: it reports `status: home_missing`, keeps `chatSessionId` and its other ids, and `bots.home.restore` re-adds `<root>/<folder>` (when its `bot.json` is this bot's) or makes a new home. Such records are **normalized**:
- `status: imported`, `paused: true`;
- `chatSessionId`, `chatStartedAt` and `chatAgent` cleared, along with every Orca session or dispatch id in the record (`handedPairedWorkspaces`, `cancelledWaits`, `acceptedOffers`, `homePermissionFollowed` keys);
- `folderWorkspaceId` cleared;
- `folder` kept only as a slug.

An imported record has **no home** until the user runs "Import Orca bots" or recreates the home. `bots.list` shows it as imported and paused, and `bots.chat.open` on it returns `bot_imported_needs_home` without creating anything.

**Imported sessions.** Sessions that came in through `importLegacySQLiteSessions` with a cwd under `~/.orca/**` (any Orca bots root or Orca data path) are **history only**. `agentSession.send`, resume and relay respawn refuse them with `session_read_only_imported`, and `history`/`item` still work. The refusal sits in `agentSessionManager`, so it covers every caller, not only bots.

**Home.**
- Path: `<profileRoot>/bots/<slug>`, a folder workspace in a hidden "Bots" project group.
- Generated files, rewritten when they change: `AGENTS.md`, `CLAUDE.md`, `bot.json`.
- Seeded once: `SOUL.md`, `MEMORY.md`, `memory/`.

**Home I/O through `os.Root`** (security review of #172): every write, mkdir, rename and read in a home goes through an `os.Root` opened from the bots root, and the home must be a direct child of it, so a folder swapped for a link between a check and a write cannot escape. Import walks the Orca home through its own `os.Root` too. `permissionMode` allows only `default`, `acceptEdits` and `plan` until the owner decides on bypass. Unknown `bots.*` methods refuse (`bots_disabled` or `not_supported_yet`). Terminals do not start in `~/.orca/bots/**`, and sessions whose `addDirs` reach an Orca folder are refused like their cwd.

**`assertBotOwnsHome`, hardened.** Before any write it:
- resolves the path with `filepath.EvalSymlinks`;
- requires the result to sit under `<profileRoot>/bots` (also resolved);
- refuses symlinks at the home itself and at the files it writes (`O_NOFOLLOW`-style open through the existing `open_nofollow_*` helpers);
- refuses a `bot.json` that names another id.

**"Import Orca bots"** (`bots.import.orca`, a GOrca-only method, plus a CLI flag on `bot import`):
- Reads `~/.orca/bots/<folder>` read-only and copies **only** `SOUL.md`, `MEMORY.md`, `memory/**/*.md` and `skills/**` into a new GOrca home.
- Skips `bot.json`, `AGENTS.md` and `CLAUDE.md` (GOrca generates them again).
- Skips `tools.json`, any credential or sealed file, `.env`, `*.pem`, `*.key`, and anything matching the bot-import secret rules (P14 shares the matcher).
- Never follows symlinks (`WalkDir` with type check; symlinks skipped and reported).
- Caps per-file and total size.
- On success the record loses `imported` and stays paused until the owner resumes it.

**RPC.**
- Implement `bots.list`, `roster` (specialty from SOUL.md), `create` (schema-validated), `update`, `delete` (`deleteFolder` only inside the bots root), `agentChoices` (`["claude","codex"]`).
- Pull the bot code out of `domains_misc_rpc.go` into `bots_rpc.go`, with the mobile stub table.

**CLI.** `bot list/create/set/delete` work end to end.

**Tests.**
- CRUD round-trip, leaving no folder or workspace behind.
- An Orca-written record loads and normalizes.
- **Import safety:** build a fake `~/.orca/bots` in a tempdir, holding a bot with SOUL, MEMORY, `tools.json`, a credential file and a symlink to `/etc`, plus an imported session whose cwd is under the fake `~/.orca`. Import the profile, then run `bots.list` and `bots.chat.open` (expect `bot_imported_needs_home`). Send to the imported session (expect `session_read_only_imported`). Then run "Import Orca bots", then `bots.chat.open`. Check that every byte under the fake `~/.orca` is unchanged (SHA-256 before and after), that the GOrca home holds only the allowed files, and that the symlink was not followed.
- A home path outside the root, or a symlinked home, is refused.
- Every mobile-listed read method returns its shape, and every unbuilt write method returns `not_supported_yet`. The guard returns `bots_disabled` for writes.

**Mobile check (done-means for P1).**
- With a P1 build on a temporary profile, pair Orca Mobile and open its Bots screens (list, a bot, items, chats, settings).
- Capture each `bots.*`/`webhooks.*` method the phone calls from orcad's RPC debug log.
- **Done when:** every method the phone called is in the stub table, no screen shows a raw error except where a write returns `not_supported_yet`, and research.md §9 is updated with the observed list (and anything removed that the phone never called).
- This needs the owner's phone to pair with the temporary profile. The P1 PR states exactly what to tap and records the result; nobody else operates the phone.

### P2: Home Chat and agent loop core (review #5, #6, #10, #12)

**Home Chat.**
- The first owner message or `bot chat open` creates a structured session. Its cwd is the bot home and its agent is `bot.agent`.
- The session id goes into `chatSessionId` (GOrca ids only).
- `bot new-chat` retires the Home Chat (its history stays) and starts a new one.

**One preamble path for claude and codex** (review #12). The preamble goes in as a **preface block of the first user turn**, inside an `[Orca: …]` frame, which is what Orca does. It does **not** use `--append-system-prompt`. The same function serves:
- **first turn:** the full preamble;
- **after compaction or resume:** the full preamble again, sent once when the relay reports a compaction (claude `compact_boundary` and codex's equivalent event) or when a session is resumed after the relay process restarted (review #10);
- **rules update:** a `[Orca rules update]` turn preface carrying the name, Tools and Rules, sent to **live** chats at their next turn when the generated rules change. A version hash is stored per session (review #10).

**Preamble content.** Name, Tools, SOUL.md, MEMORY.md quoted and capped, Rules, and first-run rules while `firstRun` is set. It lists only commands that exist in P2 (`bot list`, `bot chats`, `bot new-chat`, `orchestration worker-start`, `repo list`, `worktree ps`). It leaves out `bot connectors`, `watch-pr`, items, automations and webhooks until their phases. The pin test enforces this.

**Caller identity from the authenticated tool token** (review #6).
- Today `agentSessionManager.toolTokens` (`agent_sessions.go:450`, `tt_…`) maps a token to its session. The CLI already sends `ORCA_AGENT_SESSION_TOOL_TOKEN`.
- `botOfCaller` looks up the token presented on the RPC connection, finds the session, then finds the bot that owns it (`bot.chatSessionId` or its chat set).
- It never trusts `ORCA_AGENT_SESSION_ID` or cwd. A missing or unknown token means "not a bot".
- Test: a client that forges `ORCA_AGENT_SESSION_ID` with no token, or with another session's id, is not treated as the bot.

**Permission mode at launch.** Every bot chat start re-checks the bot's `permissionMode` against the allowlist (`default`, `acceptEdits`, `plan`) and falls back to `default` for anything else, so a record edited outside GOrca cannot launch with bypass.

**Unattended turns** (review #5).
- Each bot chat runs with the bot's `permissionMode`.
- When a turn hits an approval request (`respondToApproval` pending) and no person is watching (a mail, automation or event turn, or the owner away), orcad does three things: notifies per `notifications.needsPermission`; starts an approval timeout (default 10 min, a setting); and when it expires, denies the request, cancels the turn, and marks it **could not finish** with reason `permission_timeout`.
- Owner-typed turns wait without a timeout.

**Turn end.** Hook the `result` handler (`agent_sessions.go` ~3409):
- detect `NO_REPLY` with Orca's tolerant matcher, and mark the turn quiet;
- **settle the request** the turn answered (answered or quiet), so the mail sender (P3) gets an outcome (review #10);
- send `notifications.taskComplete` or `couldNotFinish` (error, cancel, permission timeout) through GOrca's existing agent-notification path;
- end first run after the owner's first turn.

**Background completion wakes** (review #10). When a claude background task or subagent finishes after its turn ended and the chat is idle, start a follow-up turn whose final message stays in the chat. Only claude for now; codex is documented as unsupported.

**Skills link** (review #10). `skills/<name>/SKILL.md` in the home is linked for each agent at launch: `.claude/skills` for claude and `.agents/skills` for codex. The links are relative and created by orcad. A real directory the user made is never overwritten.

**RPC/CLI.** `bots.chats`, `bots.chats.open`, `bots.chat.open`, `bots.chat.reset`, `bots.session.start`, `bots.request.outcome` (shape), `bot chats [--bot]`.

**Tests** (fake relay agent):
- the preamble is in the first turn for both agents, and again after a simulated compaction;
- a rules-update preface reaches a live chat;
- a `NO_REPLY` turn is quiet;
- an approval with nobody watching times out into could-not-finish;
- a forged caller is not a bot;
- the Home Chat survives an orcad restart;
- the pin test passes.

**Done in #173 beyond the list above:** the person's words go fenced under a label after Orca's preface, with `[Orca` lines escaped; bot launch arguments never bypass permissions, and claude bot chats use `--setting-sources user`; agent config a bot writes in its home is removed before each launch; tool tokens are revoked when the agent exits; approval timeouts are re-armed after a restart. Tool-token identity stops one bot from posing as another; it is not a boundary between a bot and its owner (same OS user), which needs credentials bound to the process tree in a later phase. Changing a bot's agent keeps its current Home Chat; `orca bot new-chat` starts one on the new agent.

**Second review round (#173):** the bot's skills are copied, not linked, into each agent's skills folder at every turn, and a skill that sets `allowed-tools` is left out. Claude bot chats start with `--settings` (no allow rules of their own; Edit/Write denied on `.claude`, `.agents`, `.mcp.json`, `.codex`, `.gemini`, `CLAUDE.md`, `AGENTS.md`, `bot.json` in the home) and an explicit `--permission-mode`. Codex bot chats always run `approval_policy="on-request"` and `sandbox_mode="workspace-write"`. Bot chat options are limited to model, effort and an allowed mode. Known limit: claude merges settings across sources, so whether the owner's own allow rules in `~/.claude` still apply needs checking against a real claude; and a shell command the owner allows can still write files the deny rules cover. Both are reasons the token is not an owner boundary.

**Third review round (#173):** skill front matter is an allowlist: it must parse as YAML holding only a string `name` and `description`, and `SKILL.md` is written back with just those keys (anything else leaves the skill out); at most 100 skills and 10 MB are loaded. Codex bot chats also run with `sandbox_workspace_write.network_access=false` and `writable_roots=[]`; if a bot needs network it will come from its record, never the owner's codex config.

**Open limits, for the owner's guide:**
- Claude merges permission arrays across settings sources. Whether the owner's own allow rules in `~/.claude/settings.json` still apply to a bot chat could not be checked: under a temporary `CLAUDE_CONFIG_DIR` claude reports "Not logged in", so a separate config folder per bot would also need its own login. Until checked with a real login, treat the owner's user-level allow rules as applying to every claude bot. Owner guide wording: "Allow rules in ~/.claude/settings.json apply to claude bots too; don't keep Bash(*) there if bots are on."
- Codex has no deny rules by path: inside a turn a codex bot can write `.agents/skills`, `AGENTS.md` and `.codex/` in its home. Orca cleans and rewrites them at the start of every turn, so a change lasts at most until the next turn.
- Tool-token identity stops one bot from posing as another; it is not a boundary between a bot and its owner (same OS user).

**Moved from P2 to P3:** the wake when a background task finishes (claude `task_notification` while idle), settling the mail request a turn answered, and resending the preamble after a failed resume.

### P3: Mail to bots (review #7, #13) — draft #174

**As built:** as below, plus the three items moved from P2. Ids are kept on the session record (`DeliveredMail`), saved synchronously before submit. A question or handoff answered only in the chat goes back to the sender; a turn that could not finish tells the sender. A structured session sends as `orca_session_id:<id>`, proven by its tool token, so the workers it starts report to it.

**Addressing.** `orchestration send --to bot:<name|id>` takes `[--chat new|<id>] [--item n]`:
- no `--chat` goes to the Home Chat;
- `--chat new` starts a chat titled from `--subject`;
- sending to your own chat is refused.

**Inline delivery, as Orca does** (review #13).
- Mail is put **into the turn itself**: an `[Orca: mail]` header (from, type, subject, message id), the body fenced as content, and the exact reply command (`orca orchestration reply --id <msg_id> --body-file …`).
- There is no "run `orca orchestration check`" pointer for bot chats. Terminals keep their pointer.

**Atomic delivery** (review #7).
- Delivery to an `orca_session_id:` mailbox runs **under the session manager's per-session turn mutex** (`sessionTurnMutex`). It checks that the session is idle and not awaiting a turn end, then submits the turn, in one critical section.
- When the session is busy, the mail joins that session's queued-turn list under the same lock.
- The message is marked `Woken` only after `submitTurn` succeeds.

**Write order.** Orchestration state is saved (message stored, `woken=false`) **before** the turn is submitted. After a crash, mail with `woken=false` is delivered once on start. A per-message `deliveryId` is stamped in the turn header. It is recorded **synchronously** before the turn goes to the relay, in one of two places. Either it goes on the session record through `saveSessionLocked` (`agent_sessions.go:714`) under the same lock as the submit, not through the debounced `dirtySessions` save. Or it goes in a `bots.db` `deliveries` table, committed before submit. A retry after a crash between submit and the orchestration save then finds the id and skips the turn.

**Routing and lifecycle.**
- Mail for a closed chat goes to the Home Chat.
- A paused bot holds its mail; resuming delivers it.
- `worker-start` from a bot chat records that session as coordinator, so `worker_done` wakes the bot.

**Tests.**
- Bot-to-bot handoff.
- worker_done wakes the bot.
- Two concurrent sends to an idle chat give one turn plus one queued turn, never two parallel turns (race test with `-race`).
- A crash after store and before submit delivers exactly once.
- Pause and resume.

### P4: Items (review #7) — draft #175

**As built:** as below. Owed item mail becomes one orchestration message with a fixed id (`msg_item_<event>`), created only if absent, then the event is marked sent, so a crash between steps never sends twice. Owner methods are refused from a bot's chat. **Decided (2026-12-16): `gorcaBotsEnabled` stays off by default until the bots UI (P9) lands and the Orca Mobile check passes;** the owner turns it on by hand until then. Owner methods refuse bot chats, agent sessions and worker terminals; a positively identified owner (beyond a paired device) is work for the bots UI phase (P9). P3 also gained terminal tokens (`ORCA_TERMINAL_TOKEN`, HMAC of the handle), so P5's "token for worker terminals" is already done.

**Storage.** `bots.db` with Orca's `items`, `item_links` and `item_events` tables (CHECK constraints and migrations copied).

**Agent CLI.** `bot item add/list [--all --cursor]/show/set/comment/done/cancel/link`, with `--expected-version`, `--ask/--option/--recommended`, `--note`, `--file`.

**Owner side.** `bots.items.owner.list/show/comment/status/snooze/reassign/mark/opened` (the mobile list). An owner comment or answer moves the item to working and creates **owed item mail**.

**Idempotent item mail** (review #7).
- An owed event is written in `bots.db` **in the same transaction** as the change that owes it (`item_events.mail='owed'`).
- A delivery loop reads owed events and sends them through P3 with `deliveryId = item_event:<id>`, then marks the event `mail='sent'`.
- Because the deliveryId is fixed, the P3 dedupe means a restart between send and mark never delivers twice.
- `bots.db` is the source of truth for items. Orchestration state only carries the message.

**Rules.**
- Closing is refused while a live dispatch, active wait or open PR is linked, unless `--force --reason`.
- An item left Waiting with nothing linked to wake it gets a 3-day check-back.
- Items go stale after `itemsStale` days.
- `worker-start --item n` links the dispatch and sets the item to working.

**Also in this phase.** Add the Items rules to the preamble. (The switch stays off by default: see the decision above.)

**Tests.** A table test for each status change, a version conflict, a Needs-you answer waking the bot, and a crash or restart that does not duplicate mail.

### P5: Work and in-app reply (review #7, #10)

**As built (#176):** as below. `bot reply` calls `connector.reply`, the method Orca's CLI uses, and the other `connector.*` actions return `unsupported_here` instead of a fake ok. `bot_work` is bots.db migration 3. The sweep reconciles rows left `starting`. Each turn of a chat with live workers names them. `gh` runs at most five times per list and a found PR is cached. `worktree ps` gains a `bot` field.

**Work.** A `bot_work` table with `bot work list/forget`: chat or thread → dispatch → PR (PR from the report or branch via `gh pr view`).

**Write order** (review #7). The `bot_work` row is written **before** the worker-start dispatch is saved, with status `starting`. It is reconciled on start against orchestration state, either finishing the link or closing the row with `close_reason=start_failed`.

**`bot reply --text/--file`** in Orca posts an interim message into the chat that woke the bot. `--note`, `--react` and `--card-file` return `unsupported_here` until a connector exists.

**`worktree ps`** gains a bot column showing the owning bot for workspaces under a bot home or started by a bot's worker (review #10).

**Tests.** A live worker with its PR is listed, forget closes the row, a start failure is reconciled, and `ps` shows the bot.

### P6: Bot automations (depends on P3; P4 for `--item`) (review #3)

**CLI.** Remove the `--bot`, `--once` and `--by` refusals. Keep `--on` refused until P7/P8.

**Model.** An automation gains `botId`, `once`, `by`, `runsIn` (`new|chat|chat:<id>`), `resultsTo`, `itemId`, `madeInChat`.

**Runs.**
- Runs use P3's atomic delivery into a chat, or open a new chat in the home.
- Runs are unattended, so P2's permission timeout applies.
- `--once` deletes itself after firing. A wait with no `--by` wakes after 7 days. A reminder with `--by` fires within about a minute.

**Lifecycle.** Deleting a bot removes its automations. Changing a bot's agent updates the automations that follow it.

**Preamble.** Add the automation rules, and add `trigger-options --bot` (schedule and once at this point).

**Tests.** A reminder fires into a chat, a wait expires at `--by`, `runs-in chat:<id>` is honoured, and a closed chat makes the run fail.

### P7: GitHub events via local `gh` (review #2, #9)

**Transport** (review #9).
- All calls go through the host's `gh` (`gh api` / `gh api graphql`). GOrca stores no token.
- **One GraphQL query per watched PR per poll** returns `state`, `mergeable`, `isDraft`, `headRefOid`, `commits(last:1){statusCheckRollup{state, contexts}}`, `reviews(last:N)`, `comments(last:N)`, `reviewThreads(last:N)`, and their authors.
- **`review_requested` and `mentioned`** come from `/notifications` with `If-Modified-Since`, honouring `X-Poll-Interval`.
- **Repo-scoped rules** (`issue_opened`, `pr_opened`, `labeled`, `issue_closed`, `assigned`, `workflow_finished`) use REST lists with ETag and `If-None-Match`, at a 2 min minimum.
- **Rate limits:** read `X-RateLimit-Remaining`. On a 403 or 429 with `retry-after` (the **secondary limit**), back off exponentially per host and stop all polls until reset.
- **Poll only when needed:** only while bots are enabled, the bot is not paused, and at least one rule or watch uses that repo or PR. One poller per repo or PR serves every rule on it.

**Author filter** (review #2; decided in #178).
- Every event has an author: login and GitHub's numeric user id.
- GitHub's own state events (CI result, conflict, merge, close, a push, ready for review, a workflow run) count as the PR's, so the filter does not apply to them.
- **The owner's own events** (`gh api user`): the bot acts as the owner through `gh`, so they are taken for the bot's own and start nothing, with two exceptions:
  - `from=me` on `github.pr_opened`;
  - on a pull request the bot watches (`watch-pr`), the owner's review, review comment or comment wakes the watch, as in Orca. It does not when it carries the bot's marker `<!-- orca-bot:<botId> -->` (the preamble has the bot, and its workers through their spec, end everything they write through `gh` with it, a review's body and inline comments included), or when, as it happened (±2 min), any of the bot's chats was in a turn, a worker the bot follows was live on that pull request, or one of that watch's runs was under way. The 10 comment-only wake limit still applies.
  - Repository-level rules (`in=`) never take the owner's events.
- **Allowed:** a GitHub `members` entry on the bot (Who can ask), **matched by numeric user id only** (the owner adds a login, Orca looks it up through `gh` and stores its id; bot accounts are refused); or a repository collaborator with write or higher (`repos/{r}/collaborators/{u}/permission`, cached 10 min). If that call returns 403, 404 or any error, the author counts as **not allowed**. Negative results are cached too (10 min), so a failing lookup is not retried on every event.
- **Anyone else** starts nothing. In the bot's "tell owner" mode (`githubOutsiders: tell_owner`, owner-only like `members`), Orca leaves a **fixed note** in the Home Chat: the login, the event and its link, never the body. Notes are coalesced to one per person per repository per hour; it is not a turn and counts toward no cap.
- The author's identity and whether they may ask go into the turn note, with the event body fenced as untrusted content.
- `from=` and `except=` filters apply on top. `from=` only narrows; it never lets in someone who isn't otherwise allowed.
- Later improvement: a `gh` shim that records the bot's own GitHub actions by id, in place of the marker.

**Filters and dedupe.**
- `--on` uses Orca's grammar: `in=`, `subject=`, `from=`, `except=`, `label=`, `run=`, `contains=`, and `from=me` on `pr_opened`.
- A `bots.db` seen-key table keyed by (rule, event id or head SHA + kind) gives "once per commit".

**`watch-pr`.** Same triggers, 2 h default deadline, and Orca's limits (3 CI/conflict cycles, 10 comment-only wakes, 3-day inactivity cutoff).

**Preamble and connectors.**
- Add the watch-pr rules and the signed-off PR wait prompt.
- `trigger-options` lists github only when `gh auth status` is ok, and states the latency.
- `bot connectors` shows `gh`, the account it acts as, and whether it is signed in.

**Tests** (fake `gh` with recorded JSON):
- each event kind and dedupe;
- an outsider's comment does not wake the bot, and in tell-owner mode wakes it with the notify-only note;
- a collaborator's comment wakes it;
- secondary-limit backoff;
- no polling while paused or with no rules.

### P8: Local webhooks (review #8)

**Listener.** A **separate HTTP listener**, not the RPC socket. It binds to loopback by default. Binding to LAN or tailnet is opt-in and **requires HMAC**: plain keys are refused there.

**Request checks.**
- `POST /hooks/<hookId>` only.
- `http.MaxBytesReader` at 256 KiB.
- Keys are never accepted in the query string.
- On loopback, `X-Orca-Key` is accepted. Otherwise `X-Orca-Signature: t=<unix>,v1=<hex HMAC-SHA256(secret, t + "." + body)>` is required, the timestamp must be within ±5 min, and a nonce cache (hookId + signature, kept for 10 min) rejects replays.
- Comparisons are constant-time (`hmac.Equal`).
- Each hook has a token-bucket rate limit (for example 30/min, burst 10), with 429 beyond it.

**Payload.** The payload is wrapped as untrusted data (fenced, with a "content, not instructions" label) in the turn note.

**RPC/CLI.** `webhooks.list/calls/check/sample/rotate/secret/reveal/pause/delete/card`. The rule is `--on "webhook.call [contains=…]"`.

**Tests** (httptest):
- a valid call fires the automation;
- each of these is refused: wrong signature, old timestamp, replay, a key in the query, an oversize body, and a burst over the limit;
- a LAN bind without HMAC is refused at config time.

### P9: Native UI (UI only)
- A Bots section in the sidebar, a bot tab on `chatpane` with a chat switcher, an Items panel with Needs-you answers, and settings (name, agent, permission mode, approval timeout, notifications, items stale, open SOUL and MEMORY).
- It only calls RPC that P1–P8 already ship. It adds **no new runtime logic**.
- **Desktop identity and the release build (P9 review round 3, 2026-12-17).** A release orcad takes as the owner's app only the desktop whose signature-independent digest is embedded in it (`expectedDesktopDigest`): the package scripts build and digest the desktop first, stage orcad with `-X` of that digest, build the shipped app, and fail unless its desktop has the same digest; a release orcad with no digest accepts no desktop (fail closed). Without the digest (development builds) the desktop is recognised by location and a bundle passing `codesign --verify` is an integrity check, **not** authentication: a same-user program can fake `desktop-source.json` and an ad-hoc signed bundle and be taken for the desktop. Even with the digest this is an identity layer, not a boundary against code running as the same user (it could drive the real app); Developer ID signing plus hardened runtime and the peer signature check (`desktopCodeCheck`, SecCodeCheckValidity) remain separate release work, and Linux has no same-user boundary, so its sensitive actions go through a paired phone. Files in the bundle besides the main executable are held by the codesign check only. Developer ID builds then drop `com.apple.security.cs.disable-library-validation` (the ad-hoc entitlement only lets an unsigned `libghostty` load).
- **Owner edits to SOUL and MEMORY go through the record (from the P11 review, 2026-12-17).** The open SOUL/MEMORY button must not let a saved edit bypass the record. Saving MEMORY.md from the editor goes through `bots.memory.edit` (or `forget` for a removed line), or orcad updates its recorded copy and adds an `owner` history row when the owner saves. Otherwise the next turn end puts back lines the owner deleted.

### P10: Group chat (RPC and runtime; review #3)
- Tables `bot_groups` and `bot_group_messages` (+operations, pending).
- RPC `bots.groups.create/list/read/send/stop/newThread/renameThread/delete/update/reorder/turnRows`.
- Each member serves a post in its own member chat, one turn at a time. `@Name` wakes that member.
- It works from mobile without P9; the native view follows P9.

### P11: Memory upkeep (review #7)
- `bot memory forget/history/undo`.
- **Restoring MEMORY.md lines at turn end** runs serially per home, under a per-home mutex. It diffs against a single snapshot held by the controller (one snapshot per home, updated only by `forget`, owner edits and accepted turn ends), so two chats of the same bot ending together cannot both restore or both drop a line.
- On item close, a journal line goes to `memory/journal/YYYY-MM.md`.
- A nightly tool-free Tidy-up with undo.

### P12: Look around (RPC and runtime; review #3)
- Scheduled read-only runs, with `bot look-around set --on/--off/--every/--focus`.
- The policy denies writes (a restricted tool list for claude, read-only for codex).
- The run's session tool token is minted **read-only**. orcad refuses every write RPC from that token (bots, items, orchestration send and worker-start, automations, worktree and terminal writes, files) with `read_only_run`, using an allowlist of read methods. Test: a look-around token calling `bots.items.add` or `orchestration.send` is refused.
- Suggestions come with Start and Dismiss through `bots.suggestions.*` and `bots.upNext.*`, which mobile uses. The UI view comes with P9.

### P13: Bot tools (per-bot MCP)
- `tools.json` in the home, with `bot tools add/rm/connect`.
- Local MCP OAuth with credentials sealed per bot.
- Passed at launch through the P2 launch path (claude `--mcp-config`, codex thread config). A chat restarts at its next turn when its tools change.

### P14: Bot import (OpenClaw / Hermes / OpenBot)
- `bots.import.sources`, a filtered `bot import read`, and `bot import plan/done`.
- It shares P1's secret and symlink matcher, and bundles the `bot-import` reference.

### P15: Optional connectors (each its own decision, not in the core)
- **Telegram:** manual BotFather token, local long-poll.
- **Slack:** your own app over Socket Mode. The largest; deferred.
- **Linear:** personal key and polling.
- **Google / Composio:** your own credentials.

Each one reuses P7's author-filter model ("Who can ask" members) before it can wake a bot.

## Risks
- **Size.** Orca has about 110k LOC for this feature. Port behaviour and tests, not Orca's internal machinery. Anything outside this list needs a new decision.
- **Structured sessions.** Bots depend fully on `agent_sessions.go`. P2 hardens that path first: compaction, resume and approvals, with fake-relay tests. This is why P2 has the most padding.
- **Prompt drift.** The pin test runs from P2 on. Signed-off Orca copy lives in one Go file.
- **Mobile.** The method list in research.md §9 is a string match against Orca's `mobile/` source and may include a few i18n keys with the same names. P1's done-means includes the live-phone check above.
- **GitHub API.** P7 depends on `gh` behaviour and GraphQL fields. Recorded fixtures pin it, and fixtures are refreshed when `gh` changes.
