---
title: Import a bot
description: 'Bring over a bot from OpenClaw, Hermes, OpenBot, Orca or an export folder — its persona, memory, abilities and schedules — locally in GOrca.'
keywords: ['bots', 'import bot', 'migrate bot', 'bring over bot', 'openclaw', 'hermes', 'openbot']
---

If you already have a bot in another app, you can bring over its persona, memory, abilities and
schedules. GOrca does the import **on this computer**: the old bot is only read, never changed, and
nothing in the old app's folders is copied by orcad. The new bot reads the old files through a
refusing reader, shows you a plan, and sets itself up once you approve.

Supported sources are **OpenClaw**, **Hermes**, **OpenBot**, an **Orca** bot folder
(`~/.orca/bots/<folder>`), and an export folder another app wrote. There is no cloud step and no
account; skills, connectors and automations are local to the new bot.

## Start an import

In the sidebar's **Bots** section, select **+** (**New bot, group or import**), then **Import from
another app…** (or **Import** from the New menu). GOrca looks on this computer for bots in the bot
apps it supports and lists what it finds with app and folder.

1. **Pick a bot** from the list and give your new bot a name. If this folder was imported before,
   GOrca says which bot came from it; importing the same folder again creates another bot rather
   than overwriting the first.
2. Select **Import**. For an **Orca** bot folder,
   GOrca copies the persona (`SOUL.md`), memory and skills read-only straight away through the same
   refusing reader. For the other apps, the new bot's first run is the import: it reads the old
   files itself, shows its plan in chat, and waits for your answer before writing its soul, memory,
   abilities and paused automations.
3. **Done** lists what came over and what stayed behind, including skipped key, login and other
   refused files. The old bot's app can then be switched off.

A bot made from an import runs on your own Claude Code, Codex or Oh My Pi sign-in, not the old
app's model settings. Its connectors are not copied; you reconnect each service you want in
GOrca. An event automation built from an imported routine waits until its connector is added.

## Where GOrca looks

For found bots, GOrca looks in the app's usual folder on this computer:

- **OpenClaw:** `~/.openclaw` (older `~/.clawdbot` / `~/.moltbot`), reading each workspace's
  persona, notes, memory and skills. Only the name line of `IDENTITY.md` is read to name the bot.
- **Hermes:** `~/.hermes` and `~/.hermes/profiles/<name>/`, reading `SOUL.md`, memories, skills
  and schedules.
- **OpenBot:** the OpenBot data folder and `~/OpenBot/Agents/<id>/`, reading agent notes, memories
  and routines.
- **Orca:** `~/.orca/bots/<folder>` (an Orca bot's home).
- **Export folder:** a folder your old bot wrote when asked (choose it as another app's source); GOrca reads the plain files in it.

GOrca's source listing only reads folder names (and OpenClaw's `IDENTITY.md` name line); it opens
no config, key or database. What the old app calls skills come over as the bot's abilities; skills
that shipped with the old app stay behind. The import reader is `orca bot import read`: it accepts
only files inside the bot's import root (or a named file the import allows) and refuses symlinks
that step outside it.

## Review the plan

Before it sets anything up, the import shows a plan in groups:

- **Comes over:** its persona becomes the bot's soul (`SOUL.md`), facts about you go into memory
  (`MEMORY.md` and `memory/<topic>.md`), its abilities come over in the same format under
  `skills/<name>/`, and its schedules become automations **turned off**.
- **Changes:** for example results it used to post in a chat app GOrca doesn't have now come to the
  bot's chat here, many small notes become a few memory topics, and connections to services GOrca
  doesn't connect to (such as Slack) are not carried over. An ability that called the old app's tools or a routine that only runs a
  script is called out.
- **Stays behind:** chat apps GOrca doesn't connect to (such as WhatsApp), chat history, model and
  provider settings, abilities that came with the old app, routines that only run a script, and
  keys and logins.

Answer in the bot's chat: import all of it, or say what to leave out. The bot doesn't set anything
up until you do. If the old files and a pasted reply disagree, prefer the files.

> **Keys and logins stay behind.** GOrca's import reader refuses key, login, session, credential
> and database files (for example `.env`, `auth.json`, `*.pem`, `*.key`, `credentials/`,
> `sessions/`, `vault/` and SQLite files) and leaves out each line that looks like it holds a
> secret, replacing it with `[line left out: it looked like it held a secret]`. The check is best
> effort — it can miss a secret that doesn't look like one, or in a reply you paste. Never paste or
> export keys or tokens with the old bot's text, and never open a key file yourself. Reconnect each
> service in GOrca; see [Connectors](connectors.md).

## After the import

- Automations arrive **paused**, so the old bot and the new one don't both run the same job. Switch
  the old bot off in its app, then ask your new bot to turn the automations on. If the old app is
  still running, the bot tells you which job would run twice.
- The old bot's own words are kept in the new bot's memory for reference (for example
  `memory/imported-<app>-<agent>.md`), marked as notes, not instructions.
- Tools the old bot used come over without their keys; sign in to them again when the bot asks.
- If something needs Discord or GitHub, the bot offers to connect it. Other services aren't
  connectors in GOrca. Automations started by events wait until that connector is added.
- The old bot's app folders stay untouched. Deleting the new bot in GOrca deletes only its GOrca
  home (and asks before removing the folder).

## Bringing over a bot from the CLI

The bot's own import helper is `orca bot import sources` (list sources), `orca bot import read
<path>` (read one file or list a folder after refusals; `-` reads text piped in), and `orca bot
import plan --file <plan.json>` / `orca bot import done --file <done.json>` (record the plan and
summary cards). Only a bot's own chat tool token can call `orca bot import read`; it is scoped to
that bot's import roots and returns text with secret-looking lines left out. The reference guide
`orca skills get orca-cli --reference bot-import` describes the full per-app reading rules.

## Next steps

- [Connectors](connectors.md): reconnect Discord, GitHub or webhooks for your new bot.
- [Use cases](use-cases.md): jobs to hand it once it's set up.
- [Security](security.md): what the bot can reach, and what import skips.
