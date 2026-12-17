---
title: Bot connectors
description: 'Reach your bot from Telegram, Slack, Discord, GitHub and Linear, start automations, and let it work in your Google account — local-first in GOrca.'
keywords:
  [
    'bots',
    'connectors',
    'slack bot',
    'discord bot',
    'github bot',
    'linear bot',
    'telegram bot',
    'google',
    'gmail',
    'webhooks',
    'composio',
    'mcp'
  ]
---

Connectors do three things: let people ask your bot from Telegram, Slack, Discord, GitHub and
Linear; start its automations when something happens there or when a webhook is called; and let it
work in your other apps, such as Google.

GOrca is **local-first** and has no Orca Cloud service. Every connector runs on the computer that
hosts the bot (or its paired host) and talks to the service directly using credentials you supply.
There is no Orca Cloud sign-in, no relay and no Orca-hosted app identity. Add a connector from the
bot's **Connectors** tab (**Add connector**), or ask the bot to connect something: it shows a
**Connect** card in its chat, and nothing connects until you finish it in **Connectors**.

## Transport adaptation: Orca Cloud → GOrca local

| Orca mechanism | GOrca local replacement |
| --- | --- |
| Orca Cloud sign-in gates Slack/Discord/GitHub/Linear/webhooks | No account or sign-in. Turn a connector on/off per bot, or **Pause** the bot. Turning bots off in **Settings → Bots** stops new work. |
| Orca Cloud relay carries requests to the computer | Outbound connections from the bot's computer: GitHub `gh` polling, Linear API-key polling, Slack Socket Mode, Telegram Bot API long polling, Discord gateway websocket, Google local polling. Webhooks use a local listener (reachable through your tailnet, tunnel or TLS reverse proxy if you need the internet). |
| Orca-hosted identities (Slack bot app, Discord Orca app, GitHub/Linear app replies, Lark app) | Your own credentials/apps: Slack App Configuration Token (`xoxe-`) creates one app per bot, Telegram `@BotFather` token, your Discord bot token, your `gh` sign-in, your Linear personal API key, your own Google Cloud OAuth app, your own Composio key. |
| Cloud holds requests up to 1 day while the computer sleeps | While the host is offline, outbound loops and the local webhook listener do not run; nothing waits in a cloud queue. A request for a bot on a **paired host** that is offline is held by the pairing transport (bounded, up to a day) until that host returns. |
| Cloud-hosted requests and context thread retention | Requests, connector cursors, access grants, share records and the webhook call log live under orcad's profile on the bot's computer; webhook call bodies are kept up to 7 days locally. |
| Cloud-hosted share links | Local sanitized snapshot file under the profile (`bot-shares/<shareId>/<versionId>.json`, mode `0600`) with a `file://` URL. Anyone who can read that file can copy the bot. See [Security](security.md#secrets). |
| Orca-hosted GitHub app replies | Replies are posted with your `gh` sign-in as you, with a hidden bot marker so the bot's own comment does not wake it again. |
| Lark connector | **Deferred** in GOrca (decision D4): the connector RPCs answer `not_supported_yet`; no Lark transport is installed. |
| Windows/WSL bot setup cards | **Not applicable** in GOrca: bots run on GOrca's own host and paired GOrca hosts, with no WSL setup flow. |
| GitHub organization IP allow list | **Not applicable** to GOrca's `gh` polling, which connects outbound from your computer; no GOrca address needs to be allowed. |

## At a glance

| Connector | How people ask the bot | Who the bot acts as | How it reaches the service |
| --- | --- | --- | --- |
| Telegram | Send it a direct message, or mention it in a group or forum topic | The bot, as its own Telegram bot | Bot API long polling from the bot's computer |
| Slack | Mention `@bot-name` in a channel, or send it a direct message | The bot, as its own Slack app | Socket Mode websocket from the bot's computer |
| Discord | Mention `@<bot name>` (or `@<bot name> <handle>`) in a channel, or send it a direct message | The bot, with its own name and picture through your bot token | Gateway websocket + Discord REST API from the bot's computer |
| GitHub | Mention the bot on an issue or pull request, as its **How to ask** line shows | You: replies and other work use your `gh` sign-in on the bot's computer | `gh` polling of issues, pull requests, notifications and runs (a minute or more late) |
| Linear | Mention `@Orca <handle>` on an issue, or add the label `bot:<handle>` | You: replies and updates use your Linear personal API key | Linear GraphQL API polling from the bot's computer |
| Google | Not a place to ask; it can start automations on new mail and upcoming events | You, in Gmail, Calendar, Drive, Docs and Sheets | Local OAuth with your own Google Cloud app; direct Google API calls and polling |
| Webhooks | Any tool or script calls the bot's URL | Starts an automation; no identity of its own | Local webhook listener on the bot's computer |
| Composio | Ask the bot in chat to use one of your connected apps | You, through your own Composio account | Composio API directly from the bot's computer with your key |

`<handle>` is the bot's short name, shown in its **How to ask** line. Connector cards also show
status, diagnostics (redacted; tokens are never echoed), **How to ask**, a **Try it** button where
supported, and **Remove connector**.

## Who the bot acts as

A bot always works on its own computer, with your files, commands and accounts there. On top of
that:

- **Telegram:** the bot posts and replies as its own Telegram bot.
- **Slack:** the bot posts and reacts as itself, through its own Slack app.
- **Discord:** the bot replies as itself through the Discord bot token you supplied.
- **GitHub:** everything uses your `gh` sign-in on the bot's computer. Replies end with a hidden
  bot marker so the bot does not wake on its own comments.
- **Linear:** reads and writes use your personal API key; replies go to the issue as you.
- **Google:** the bot uses your Gmail, Calendar, Drive, Docs and Sheets as you.
- **Composio:** app sign-ins are held by Composio; GOrca keeps your Composio key sealed and never
  gives the key to the bot.

When GOrca can tell that someone other than you asked for the work, it adds a line such as
`asked by Maya via Scout` to the text of new comments, Gmail drafts, new calendar events that have
a description, and Docs comments the bot writes. The same attribution metadata is recorded on
inbound connector events. If GOrca can't tell who asked, it adds nothing. To see what a bot can
reach and change it, see [Security](security.md).

## How a request reaches your computer

For Telegram, Slack, Discord, GitHub, Linear, Google and Composio, the bot's computer connects
**out** to the service and picks up new requests or events; nothing has to reach in. There is no
cloud relay. While the computer is asleep or offline, loops do not run and requests are not queued
by GOrca. A request for a bot on a paired host that is offline is held by the pairing transport
(bounded, up to a day) and delivered when that host returns. A bot answers in the thread, direct
message, issue or pull request where it was asked when the service allows replies.

Webhooks are the inbound exception: they call a listener on the bot's computer. By default the
listener binds to `127.0.0.1:0` (loopback, an ephemeral port shown on the webhook card). To receive
calls from another machine, move it to a tailnet address or to another address you explicitly
confirm, or put a TLS reverse proxy/tunnel in front of a loopback listener. Off loopback, calls
must be signed; plain keys are accepted only on loopback. See [Webhooks](#webhooks).

Every inbound connector request passes the **Who can ask** gate before it reaches the bot; requests
from people who are not on the list become an **Asking for access** request for you to review or
decline, with a private note on Slack and a public reply on GitHub and Linear.

## Telegram

Open **Connectors → Add connector → Telegram**. Either choose **Connect with BotFather** (opens
Telegram's BotFather to create a new bot) or paste a `@BotFather` token
(`<numbers>:<secret>`). The token is stored sealed in `botsecret` and is never shown again. Updates
arrive by **Bot API long polling** from the bot's computer. If the bot already has a webhook set in
Telegram, GOrca offers to clear it before connecting (`clearWebhookAndConnect`). There is no Orca
Cloud sign-in.

Send the bot a direct message, or add it to a group and mention it. Replies in the same chain
continue the conversation; a forum topic starts and continues its own conversation. By default,
only the bot's Telegram owner can ask it questions or approve actions; use **Who can ask** on the
connector to add people who have messaged the bot — approvals remain owner-only. Your owner is
claimed with a claim code sent in a direct message.

If group privacy is still on, turn it off in `@BotFather` with `/setprivacy` or make the bot a
group admin. Remove and re-add the bot to groups it joined before privacy was disabled, then
select **Check privacy** on the connector card. If another app is polling the same bot, stop it and
select **Retry**. Use **Export diagnostics** for a redacted report.

## Slack

Each bot gets its own Slack app, so people see it as `@bot-name` and can mention it in a channel or
DM it. There is no Orca-hosted Slack app and no Orca Cloud relay; your computer keeps a **Socket
Mode** connection open to Slack using the app's app-level token.

1. In the bot's **Connectors** tab, add **Slack** and paste a Slack **App Configuration Token**
   (`xoxe-…`). In Slack app settings, find **Your App Configuration Tokens** and choose **Generate
   Token**, select the workspace, then copy the **Refresh Token** that starts with `xoxe-`.
2. Select **Save token**. GOrca stores it sealed on this computer. Select **Set up app** to create a
   Slack app for this bot with its own name and manifest (Socket Mode enabled). If you already have
   an app you want this bot to use, supply its app id, bot token, app-level token (`xapp-…`) and
   signing secret instead (adopt app).
3. Approve/install the app in Slack as yourself. If your workspace needs an admin to approve new
   apps, the bot joins once they do. The app needs both its bot token (`xoxb-…`) and app-level token
   (`xapp-…`) for Socket Mode; the connector card reports `reconnecting` with diagnostics if Socket
   Mode cannot open.

Messages mention `@bot-name` or arrive as DMs. Replies go back in the same thread via
`chat.postMessage` as plain text. **Forget workspace token** deletes the stored configuration
token; bots already in Slack stay there and new bots need a new token. **Remove connector** stops
new work from Slack; it does not delete the app in Slack. Your workspace may need an admin to
approve the bot's app.

## Discord

Each bot answers in Discord channels, threads and direct messages using your own Discord bot token.
Mention `@<bot name>` in a channel (or `@<bot name> <handle>` to pick a bot directly), or reply in a
thread on a bot message; direct messages reply in the DM conversation. Follow-ups inside a thread
continue the conversation. The bot's computer keeps a **gateway websocket** open and replies through
the Discord REST API. There is no Orca-hosted Discord app, no Orca Cloud sign-in and no Orca server
cap; Discord's own limits still apply.

1. Create a bot application in the Discord Developer Portal, invite it to the servers you want, and
   copy its **bot token**.
2. In the bot's **Connectors** tab, add **Discord**, paste the **Discord bot token** and select
   **Connect**. The token is stored sealed and is not shown again.
3. Use **Add to Discord** for an install link, **Add**/**Join** a server, or **Disconnect** to stop
   work from a server. The connector lists the servers the token can see.

By default only you can ask the bot. Add people or Discord **roles** under **Who can ask** on the
connector card (roles use member kind `role`); approvals remain owner-only. You can choose your
personal default bot per server and for direct messages. Removing the connector stops new work and
clears its Discord servers, people and roles.

## GitHub

1. On the bot's computer, sign in with the GitHub CLI: `gh auth login` (or check that `gh` is
   already signed in). In the bot's **Connectors** tab, add **GitHub** and select **Link GitHub
   (gh)**; **Check GitHub** shows the account and installations `gh` can see.
2. Select **Turn on** for your bot. There is no Orca app to install and no Orca Cloud relay; GOrca
   polls GitHub locally with `gh` on the bot's computer.

People mention the bot on an issue or pull request as its **How to ask** line shows:
`@orca-bots <handle>` (or `@<bot name>`). GOrca's poller watches the owner's notifications for
mentions and review requests, and polls issues, pull requests, comments, reviews and workflow runs
for events. It is a minute or more late: about one minute on a polled pull request, two on a
repository. On a mention, the ask passes the **Who can ask** gate and the answer is posted as a
comment with your `gh` sign-in, ending with a hidden bot marker so the bot's own words do not wake
it again.

GitHub events from other people start a run only if they are on the bot's **Who can ask** list or
have write access to the repository; your own GitHub actions do not (the bot works as you through
`gh`), except for `from=me` on `github.pr_opened`. GitHub's own state reports (CI, merge conflicts,
merges, closes, ready-for-review, workflow runs) count regardless of who caused them. Supported
event words include `github.issue_opened`, `pr_opened`, `pr_pushed`, `pr_merged`, `pr_closed`,
`comment`, `review_comment`, `review`, `mentioned`, `review_requested`, `assigned`, `ci_failed`,
`ci_passed`, `ci_finished`, `pr_conflicted`, `pr_ready`, `labeled`, `issue_closed` and
`workflow_finished`; check `orca automations trigger-options --bot <name>` for the current list.
`deploy_finished` and `security_alert` are not heard by GOrca's local poller yet.

Use `orca automations watch-pr owner/repo#n --bot <name>` to wait on a pull request's next step. The
bot is told to approve, request changes or merge only when you ask; GOrca does not enforce this.
**Unlink** removes the bot's GitHub link. A GitHub organization IP allow list is not needed for
GOrca's outbound `gh` polling (`N/A`).

## Linear

1. Create a personal API key in Linear (`lin_api_…`). In the bot's **Connectors** tab, add
   **Linear**, paste the key and select **Connect**. GOrca verifies it against Linear, stores it
   sealed, and links the workspace to the bot.
2. Select **Turn on** for your bot. GOrca polls Linear's GraphQL API from the bot's computer (about
   every 30 seconds); there is no Orca app to install and no Orca Cloud relay.

People mention `@Orca <handle>` on an issue (or `@<handle>`), or add the label `bot:<handle>`, and
the bot starts working. Linear events can start automations: `linear.assigned`, `linear.mentioned`,
`linear.created` and `linear.moved`, limited by project/place/text filters where supported. GOrca
uses the API key to read issues, check members, reply with comments, and update issues as you.
**Unlink** removes the workspace account when no bot links it; **Default bot** can be chosen per
workspace. Removing the connector stops the polling loop.

## Google

Google lets a bot work in your Gmail, Calendar, Drive, Docs and Sheets, and start automations on
new mail or an event starting soon. It is off for each bot until you turn it on from that bot's
**Connectors**. There is no Orca Cloud involvement: you create your own Google Cloud OAuth app, and
GOrca runs the OAuth flow locally, storing tokens sealed in `botsecret`.

1. In the bot's **Connectors** tab, add **Google** and select **Start Google setup**. The bot walks
   you through creating your own Google Cloud app in chat and in the browser, or you can import an
   existing Desktop OAuth client JSON with **Import a key file** (never open or print that JSON).
   Tick Google's terms box yourself; GOrca never does it for you.
2. Finish the setup in chat (`orca bot google-setup …`). Your Google sign-in happens locally and
   stays on this computer; the bot calls Google directly from here.
3. Turn Google **on for this bot**; **Turn off for this bot** stops the next Google request. Google
   stays connected on the computer for your other bots. **Check sign-in** shows accounts and status;
   you can choose a default account and disconnect an account.

The services are Gmail, Calendar, Drive, Docs and Sheets. New-mail and calendar rules
(`gmail.new_mail`, `calendar.event_soon`) are checked on the computer about once a minute. A bot is
told to **draft mail rather than send it** unless you asked it to send; GOrca does not enforce
this, so use **Ask for approval** if that matters. What the bot reads in Google can still go to its
agent's model provider and into answers it posts on connected services.

## Webhooks

A webhook lets any tool or script start a bot's automation with a web request. Ask the bot to set
one up in chat (`--on "webhook.call ..."`) and then copy the URL with **Copy URL** on the
automation's card, or manage hooks from the bot's **Approvals** tab. The call goes to GOrca's
**local webhook listener** on the bot's computer — there is no Orca Cloud endpoint. If a caller is
on another machine, expose the listener deliberately with your tailnet, a tunnel, or a TLS reverse
proxy in front of a loopback listener; never bind it on a network you do not trust.

- The listener binds to `127.0.0.1:0` (loopback) by default and starts only while bots are on and
  at least one hook exists. Moving it to a tailnet address is accepted; binding any other address
  requires your explicit confirmation (`allowOtherAddress`). Off loopback, only signed calls are
  accepted and plain keys are refused.
- Every hook gets a **signing secret** when it is created, and the URL alone never starts a run:
  callers must authenticate. Requests are verified with
  `X-Orca-Signature: t=<unix>,v1=<hex HMAC-SHA256(secret, t + "." + body)>` within the timestamp
  skew; on a loopback listener where plain keys are allowed, `X-Orca-Key` with the current secret
  is also accepted, compared in constant time. Anything else gets `401`. The owner can reveal the
  current secret (after confirming), paste a secret, or generate a new one (shown once).
- **Rotate key…** / **New key** changes the signing secret while the previous secret overlaps for
  24 hours; **Delete hook…** removes the hook, its secret and its calls. The listener setting
  controls whether plain `X-Orca-Key` calls are accepted at all, and only loopback listeners may
  allow them.
- GOrca keeps a bounded **call log** per hook (`orca webhooks calls --hook <id>`) with bodies kept
  up to 7 days locally, plus recent refused calls for diagnostics. GOrca hands what the call carries
  to the bot as information, not instructions.
- `orca webhooks list --bot <name>`, `orca webhooks calls`, and `orca webhooks check` are available
  to the bot's chat for its own hooks. Revealing or setting a webhook key and moving the listener
  beyond loopback are owner-only and use an owner confirmation (see
  [Security](security.md#owner-confirmations)); rotate/delete are owner-only actions on the webhook
  card too.

## Other apps and tools

- **Composio:** for apps GOrca doesn't connect itself, such as Outlook, Notion or HubSpot, add your
  own Composio API key in the bot's **Connectors** tab. GOrca calls Composio's API directly and
  keeps the key sealed in `botsecret` (only its last four characters may appear in diagnostics);
  the bot never sees it. Your app sign-ins are held by Composio. Use **Remove key** to delete it and
  **Decline** to reject a key a bot proposed. Apps can be searched, connected, disconnected and
  listed, and Composio triggers can start automations through the webhook flow (`orca bot composio
  setup/events`).
- **MCP servers / tools:** ask the bot to add an MCP server that only it gets, or use the Tools
  section in the bot's Settings. For a server it reaches over the web, GOrca stores saved headers
  and sign-ins sealed in `botsecret` and adds them to each call itself, so the bot doesn't hold
  them. A server that runs as a command gets its env from a private file (sealed at rest), is
  started by orcad's loopback tool front with only that env and its working directory, and must be
  approved by you before it runs; env values are never shown in RPC results or the agent's config.
  A bot may propose a command's tool but cannot add URL tools, change env, remove a tool or sign
  one in — only you can. See [Security](security.md#secrets).

## Next steps

- [Use cases](use-cases.md): jobs that use these connectors, step by step.
- [Security](security.md): what each connector lets a bot reach, and how to take it back.
- [Bots quickstart](quickstart.md): create a bot and give it its first job.
