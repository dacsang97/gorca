---
title: Bot connectors
description: 'Reach your bot from Discord and GitHub, start automations from webhooks, and add MCP tools — local-first in GOrca.'
keywords:
  [
    'bots',
    'connectors',
    'discord bot',
    'github bot',
    'webhooks',
    'mcp'
  ]
---

GOrca connects three things: Discord and GitHub, so people can ask your bot there and its
automations can start when something happens; and webhooks, so any tool can start an automation.
Other services are not connectors in GOrca; give the bot an MCP tool instead.

GOrca is **local-first** and has no Orca Cloud service. Every connector runs on the computer that
hosts the bot (or its paired host) and talks to the service directly using credentials you supply.
There is no Orca Cloud sign-in, no relay and no Orca-hosted app identity. Add a connector from the
bot's **Connectors** tab (**Add connector**), or ask the bot to connect something: it shows a
**Connect** card in its chat, and nothing connects until you finish it in **Connectors**.

## Transport adaptation: Orca Cloud → GOrca local

| Orca mechanism | GOrca local replacement |
| --- | --- |
| Orca Cloud sign-in gates Discord/GitHub/webhooks | No account or sign-in. Turn a connector on/off per bot, or **Pause** the bot. Turning bots off in **Settings → Bots** stops new work. |
| Orca Cloud relay carries requests to the computer | Outbound connections from the bot's computer: GitHub `gh` polling and the Discord gateway websocket. Webhooks use a local listener (reachable through your tailnet, tunnel or TLS reverse proxy if you need the internet). |
| Orca-hosted identities (Discord Orca app, GitHub app replies) | Your own credentials: your Discord bot token and your `gh` sign-in. |
| Cloud holds requests up to 1 day while the computer sleeps | While the host is offline, outbound loops and the local webhook listener do not run; nothing waits in a cloud queue. A request for a bot on a **paired host** that is offline is held by the pairing transport (bounded, up to a day) until that host returns. |
| Cloud-hosted requests and context thread retention | Requests, connector cursors, access grants, share records and the webhook call log live under orcad's profile on the bot's computer; webhook call bodies are kept up to 7 days locally. |
| Cloud-hosted share links | Local sanitized snapshot file under the profile (`bot-shares/<shareId>/<versionId>.json`, mode `0600`) with a `file://` URL. Anyone who can read that file can copy the bot. See [Security](security.md#secrets). |
| Orca-hosted GitHub app replies | Replies are posted with your `gh` sign-in as you, with a hidden bot marker so the bot's own comment does not wake it again. |
| Windows/WSL bot setup cards | **Not applicable** in GOrca: bots run on GOrca's own host and paired GOrca hosts, with no WSL setup flow. |
| GitHub organization IP allow list | **Not applicable** to GOrca's `gh` polling, which connects outbound from your computer; no GOrca address needs to be allowed. |

## At a glance

| Connector | How people ask the bot | Who the bot acts as | How it reaches the service |
| --- | --- | --- | --- |
| Discord | Mention `@<bot name>` (or `@<bot name> <handle>`) in a channel, or send it a direct message | The bot, with its own name and picture through your bot token | Gateway websocket + Discord REST API from the bot's computer |
| GitHub | Mention the bot on an issue or pull request, as its **How to ask** line shows | You: replies and other work use your `gh` sign-in on the bot's computer | `gh` polling of issues, pull requests, notifications and runs (a minute or more late) |
| Webhooks | Any tool or script calls the bot's URL | Starts an automation; no identity of its own | Local webhook listener on the bot's computer |

`<handle>` is the bot's short name, shown in its **How to ask** line. Connector cards also show
status, diagnostics (redacted; tokens are never echoed), **How to ask**, a **Try it** button where
supported, and **Remove connector**.

## Who the bot acts as

A bot always works on its own computer, with your files, commands and accounts there. On top of
that:

- **Discord:** the bot replies as itself through the Discord bot token you supplied.
- **GitHub:** everything uses your `gh` sign-in on the bot's computer. Replies end with a hidden
  bot marker so the bot does not wake on its own comments.

When GOrca can tell that someone other than you asked for the work, it adds a line such as
`asked by Maya via Scout` to the text of new GitHub comments the bot writes. The same attribution metadata is recorded on
inbound connector events. If GOrca can't tell who asked, it adds nothing. To see what a bot can
reach and change it, see [Security](security.md).

## How a request reaches your computer

For Discord and GitHub, the bot's computer connects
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
decline, with a public reply on GitHub.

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
