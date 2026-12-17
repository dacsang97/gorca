# Slack cards

GOrca local-first: the local Slack connector replies as plain text in the thread or DM that woke the bot, through the bot's own Slack app (configured by its owner with a Slack App Configuration Token and Socket Mode; no Orca Cloud or relay). Slack Block Kit cards are **not supported** by this CLI build yet: `ORCA bot reply --card-file` returns `unsupported_here`, proactive `ORCA slack post` commands are not wired, and the same applies to `--note`, `--react`, `--choice` and `--leave-thread`. Do not try those flags.

## How to answer in Slack

- Put the answer in your final message. The runtime posts the final message of the turn back to the Slack thread (or DM) where you were asked via `chat.postMessage`; make the whole message only `NO_REPLY` when nothing should be posted.
- For a short progress note before the final message while a long job runs, use `ORCA bot reply --text '...'`, which posts into your Orca chat (plain text only).
- Keep secrets and tokens out of replies. Never print a Slack token or signing secret.
- For a visual today, describe the key numbers or table in concise plain text or Markdown instead of a card; offer to save a report file in your home when the owner needs a full breakdown.

## When cards become available

If a future GOrca build supports card replies, it will explain the schema in this guide. Until then, treat a request for a Slack card as a request for a clear text summary and say plainly that GOrca sends Slack replies as text.
