---
title: Bots quickstart
description: 'Create a bot in GOrca, give it a job, put it on a schedule, and decide who can ask it.'
keywords: ['bots', 'gorca bots', 'ai teammate', 'bot quickstart']
---

A bot takes jobs from its chat, from connected services (Telegram, Slack, Discord, GitHub, Linear),
from a schedule, or from a webhook. GOrca bots are **local-first**: the bot runs on a computer you
choose (this one, or a computer paired with GOrca) using your own Claude Code, Codex or Oh My Pi
sign-in, and keeps its home folder on that computer. There is no Orca Cloud account or relay —
connectors talk to services directly from the bot's computer with credentials you supply. See
[Connectors](connectors.md) for the local transport table.

Each bot has a name, a purpose, a memory, and automations, and lives in a folder on one computer.

## Before you start

- GOrca running on this computer, with its `orcad` runtime.
- An agent installed and signed in on the computer where the bot will live: **Claude Code**,
  **Codex** or **Oh My Pi** (`omp`). The bot's work counts against that agent's plan.
- Bots turned on in GOrca. Bots are **off by default** in GOrca: open **Settings → Bots** and turn
  on **Enable bots**.
- To reach the bot from Telegram, Slack, Discord, GitHub or Linear: add a connector to the bot and
  supply your own token or app (see [Connectors](connectors.md)). Chat, schedules and Google work
  without any connector.

> Turning bots off in **Settings → Bots** hides them and stops new messages, automation runs and
> event deliveries. Their folders, memory and chats stay where they are.

## Create a bot

1. In the sidebar's **Bots** section (or the Bots entry in the left app rail), select **+**
   (**New bot, group or import**), then **New bot**. To start from a template instead, pick
   **Browse templates** to open the **Bot templates** dialog: search or filter by category, select a
   template to see what it does and what it comes with, then **Use template…** (or double-click).
   The dialog also has **Blank bot** and **From a link** (a template link or id, or a bot config).
2. Give it a **Name** and, optionally, a picture: pick one of the mascots (**Mascots**) or upload
   your own (**Choose picture**; PNG, JPEG or WebP, up to 2 MB, cropped square when saved). New bots
   and templates use mascot avatars everywhere the bot appears.
3. In **Purpose** (*Who it is and what it does*), describe its job in a sentence. This is optional;
   you can also tell it in its first chat.
4. Check the line that says where it runs: which computer and agent. The agent picker comes from
   the choices this GOrca runtime offers; the permission mode picker lists the modes that agent
   supports (see [Security](security.md#permissions)). Model and reasoning effort can be set in the
   bot's **Settings** tab after it is created.
5. Select **Create**. Nothing is created until you do — the home folder is made only when you
   confirm.

Templates come with a purpose, and some with abilities, connectors and schedules. Their schedules
start **turned off**; turn them on from the bot's **Automations** tab once you have told it which
repo or channel to use. A template's connector names are suggestions, not connections. Its skills are
copied into the new bot's home folder; you can untick any of them before **Create**.

On a wide window every bot page has a **Settings panel** on the right (toggle it with the panel
button at the top right). It shows the bot's picture, name and share button, then grouped rows —
Agent, Permissions (with **Active**), Computer and Project, Memory upkeep, Soul and memory, Access
(Connectors, Who can ask, Tools, Skills, Sharing) and Notifications. Select a row to open that
section in the panel, and **Back to settings** to return. The same controls are on the **Settings**
tab, which is what the panel button opens on narrow windows.

### Where it runs

A bot stays on the computer you pick. On a single-computer setup that is this computer (`hostId:
local`). When you pair another computer with GOrca, the New bot dialog and the bot's Settings offer
a **Computers** picker so the bot can live on a paired host; the bot's page shows a **runs on** line
and an outage state when that host is offline. Bots are managed from a desktop that has been granted
access to the host (see [Security](security.md#where-a-bot-runs-and-where-its-data-stays)).

## Change its launch settings

Use the agent picker in a bot's **Chat** (Home Chat) to change its agent. After you confirm, the
conversation continues with the new agent and the choice becomes the bot's default for automations
and new chats. Its conversation, memory, skills, tools and items stay available; other existing
chats keep their agent.

New chats inherit the bot's default agent and permission mode unless you choose otherwise when
starting the chat. GOrca validates the choices per agent and never silently upgrades a stored mode.

## Give it a first job

A newly created bot opens a first-run screen and greets you. Answer with one real task, for example:

- "Every morning, summarize what changed in acme/web and what needs my review."
- "When CI fails on a pull request, tell me if it's flaky or real."

The bot looks at what that task needs, does one small piece of it right away and shows you the
result. It then writes down what it's for in its `SOUL.md`, so later chats start from the same place.
It keeps lasting facts in `MEMORY.md` and `memory/`, so you can start a new chat for each job
without repeating yourself.

For code changes, the bot hands the work to a worker: an agent session in its own new workspace (a
git worktree) under the bot, not in your checkout. Workers appear under the bot in the sidebar, and
their pull requests come back to the bot.

## Talk to it

Select the bot in the sidebar to open its **Chat** tab and ask it anything. The **Chats** tab lists
past chats, search, workers and unseen/new state; in any normal GOrca chat, type `@` to mention a
bot and bring it into the conversation. **Hand to bot…** from a normal chat hands context to a bot;
you can also **Reset chat** from Home or the Chats tab to end the current conversation and start a
fresh Home Chat that reloads `SOUL.md` and `MEMORY.md`.

By default, a follow-up you send to a busy bot joins/steers its current turn. To wait until it
finishes instead, turn on **Queue follow-ups while a bot works** in **Settings → Bots**; this also
applies to posts answering a busy bot in a group room.

On macOS/Linux, local bot chats are owned by `orcad`, so a chat that was running keeps its session
across a GOrca desktop restart. A restart of `orcad` itself cancels in-flight waits; those appear as
cancelled waits and can be retried with the chat's retry/send-again controls.

When the bot needs you — for a decision, a sign-in or an approval — it says so, and the request
waits under **Needs you** on the bot's page until you answer. Pick one of the replies it suggests,
or answer in your own words. Items waiting on something external, such as CI, a review or a deploy,
show **Waiting** with the reason.

## Reassign an item

In an open item, use **Assignee** to assign it to yourself or another bot **on the same host**. The
item keeps its links, comments and status. Reassigning to a bot wakes it with the handoff; assigning
it to yourself does not wake a bot.

## Work together in a group

A bot group is a room of several bots (plus threads: more rooms with the same bots). Create one
with **+ → New group**: members need distinct names, and at least one member must live on the
computer hosting the group. In the room, post a message and mention bots with `@`; each member's
final message is posted back to the room, and members can hand a post to another member by
mentioning them in a reply. The room also has reply modes (**Who answers your messages**), **Stop
room**, group items, an approval dock and room links.

A group can include bots from paired computers. Mention a remote bot in the group to send it a
question on its own computer; its answer appears under your post. Post from the hosting computer's
GOrca window. Phones and paired windows can read the group, but cannot post to a group with remote
members. Images in the post do not reach remote members, and stopping the room does not stop their
work. If the paired computer needs an update before its bot can be added, GOrca asks you to update
it first.

An automation created from a group room can run in that room. Its member can mention other members
in the room as it works; if that member leaves the room, the run is refused.

## Put it on a schedule

Ask the bot in chat to do something on a schedule ("every weekday at 9") or when something happens
("when a pull request is opened in acme/web"). It sets up the automation and tells you where it runs
and where the results go. The automation appears in the bot's **Automations** tab (and under **All
automations**), where you can pause/resume it, inspect next run, run history, results-to and
precheck, or run it now.

Schedules can be hourly, daily, weekdays, weekly, cron or RRULE; a reminder or wait can run once.
The events a bot can start on depend on the connectors you added and the local services GOrca polls.
See [Connectors](connectors.md) and [Use cases](use-cases.md).

> A bot works while the computer it lives on is awake and online. GOrca has no cloud relay: if the
> host is asleep, outbound connector loops pause and webhooks cannot reach the local listener. For
> an always-available bot, put it on a paired computer you keep awake. Requests for a bot on a
> paired host whose host is offline are held by the pairing transport (bounded, up to a day) until
> that host returns.

## Step in

A bot's work stays in GOrca, so you can pick it up at any point:

- **A worker's workspace:** select the worker under the bot in the sidebar (or in **Activity**).
  You get its worktree with the editor, terminal and browser, where the worker left off.
- **A conversation from a connector:** it has its own chat under the bot, and the reply goes back
  in the thread, issue or DM where it was asked. The Slack, GitHub, Linear and Telegram cards show
  a **How to ask** line.
- **Its pull requests:** review them like any other. They come from a worker's branch, not from your
  checkout.

## Reach it from Telegram, Slack, Discord, GitHub or Linear

Add a connector from the bot's **Connectors** tab. Then people ask it where they already work:

- **Telegram:** send the bot a direct message, or add it to a group and mention it (forum topics
  work too). Connected with a `@BotFather` token through Bot API long polling.
- **Slack:** mention `@bot-name` in a channel, or send it a direct message. Each bot is its own
  Slack app created from your workspace App Configuration Token; events arrive over Socket Mode.
- **Discord:** mention `@<bot name>` (or `@<bot name> <handle>`) in a channel, or send it a direct
  message. Connected with your own Discord bot token over the gateway.
- **GitHub:** mention the bot on an issue or pull request, as the bot's **How to ask** line shows
  (`@orca-bots <handle>` or `@<bot name>`). GOrca's local poller uses your `gh` sign-in.
- **Linear:** mention `@Orca <handle>` on an issue, or add the label `bot:<handle>`. GOrca polls
  Linear with your personal API key.
- **Google:** not a place to ask; it lets the bot work in Gmail, Calendar, Drive, Docs and Sheets as
  you, using your own Google Cloud app, and can start automations on new mail or upcoming events.

See [Connectors](connectors.md) for setup steps, limits and the local-first transport adaptation
table.

## Decide who can ask

By default, only you can ask your bot. To let teammates ask it from a connector, add them under
**Who can ask** in the bot's Settings (person id plus connector, for example a Slack user id or a
GitHub numeric id). Their requests run on your access, on your bot's computer, so add only people
you would trust at your keyboard. When someone who isn't on the list asks, the connector replies
with a note to ask you — privately on Slack, publicly on GitHub and Linear — and the request waits
for your decision under **Asking for access**.

Before you add anyone, read [Security](security.md). Consider keeping the bot on **Ask for
approval**, GOrca's default permission mode (see [Permissions](security.md#permissions)).

## What runs without you asking

Besides your asks and automations, a bot can do two small jobs on its own. Both use your agent's
plan:

- **Look around:** when turned on, a few times a day a bot on a supported agent reads what's waiting
  for you in your projects and lists next steps under **Suggestions** / **Up next**. It is
  read-only: it cannot post or change files, because its run is launched read-only and its tool token
  is refused every non-read RPC. By default it is off for new bots; when enabled its schedule is
  every 4 hours from 8 AM to 8 PM on weekdays. Change how often, or turn it off, under **Look
  around** in the bot's settings. (Local look-around currently runs on Claude Code only.)
- **Memory upkeep (tidy-up):** by default, after a day with new chats, a bot tidies its memory that
  night after 3 AM, when it isn't paused or busy. A run missed while the computer was asleep can
  catch up once it wakes. You can review the changes and restore `MEMORY.md` with **Undo** when
  available. Switch it to once a week, or turn it off, under **Memory upkeep** in the bot's
  settings.

## Bring over a bot you already have

If you run a bot in another bot app, select **+** in the **Bots** section, then **New bot** →
**Import from another app…**, or choose **Import** from the New menu. GOrca looks on this computer
for bots in OpenClaw, Hermes and OpenBot, and for Orca bot folders, shows you a plan, and sets the
new bot up once you approve. Import reads the old bot read-only, skips key and login files, leaves
out secret-looking lines, and you reconnect each service in GOrca. See [Import a bot](import.md).

## Next steps

- [Use cases](use-cases.md): jobs to hand a bot, step by step.
- [Connectors](connectors.md): reach your bot from Telegram, Slack, Discord, GitHub and Linear, and
  let it work in Google or other apps, with the local transport differences spelled out.
- [Import a bot](import.md): bring over a bot you already have in another app.
- [Security](security.md): what a bot can reach, who can ask it, and where its data stays.
