---
title: Bot use cases
description: 'Jobs you can hand a GOrca bot today: where you ask, what it does, what comes back and where you step in — all local-first.'
keywords:
  [
    'bots',
    'use cases',
    'bot examples',
    'slack bot',
    'ci failures',
    'pull request review',
    'standup',
    'release notes',
    'webhooks'
  ]
---

Each walk-through below is a job a bot can do today, built on a template or a connector GOrca
supports. Every one follows the same shape: you ask (in Telegram, Slack, Discord, Linear, GitHub,
its chat or on a schedule), the bot works on your computer, it reports where you asked, and it
waits for you where a person should decide.

The examples use a demo bot called Scout, a demo repo `acme/web` and a Slack channel `#eng`. Swap in
your own. GOrca is local-first: connectors use your own tokens and talk to services from the bot's
computer, with no Orca Cloud sign-in or relay. See [Connectors](connectors.md).

Jump to a job:

- [Fix a bug someone reports in Slack](#fix-a-bug-someone-reports-in-slack)
- [Triage new Linear issues](#triage-new-linear-issues)
- [Watch CI and fix a failing check](#watch-ci-and-fix-a-check)
- [A weekday standup on a schedule](#a-weekday-standup-on-a-schedule)
- [Review a pull request when you're asked](#review-a-pull-request-when-youre-asked)
- [Draft release notes](#draft-release-notes)
- [Keep docs in sync with the code](#keep-docs-in-sync-with-the-code)
- [Respond to a webhook](#respond-to-a-webhook)
- [More templates](#more-templates)

## Before you start

- Bots turned on in **Settings → Bots**, and a bot set up as in the [Bots quickstart](quickstart.md).
  Start one from a template with **+** → **New bot** → **Browse templates**, or start from scratch
  and describe the job in its first chat.
- The connectors each job names, added from the bot's **Connectors** tab with your own credentials.
  See [Connectors](connectors.md).
- A template's schedules start turned off. Turn them on from the bot's **Automations** tab once
  you've told it which repo or channel to use.

## Fix a bug someone reports in Slack

**Start from:** the **Bug investigation** template, with GitHub connected (through `gh`), plus
Slack so people can ask there.

- **The ask.** In `#eng`, Maya writes: "@scout checkout breaks on Safari, can you look?"
- **What the bot does.** Slack delivers the mention over your local Socket Mode connection. It
  starts a worker in a new git worktree that reproduces the bug and writes down the steps, then
  finds where it starts. It asks before it writes a fix. Once you agree, a worker fixes it, runs the
  tests and opens a pull request with your `gh` sign-in.
- **What comes back.** A reply in the Slack thread: the cause, the test result and the pull
  request.
- **Where you step in.** The "Start a fix?" question waits under **Needs you**. When the pull
  request is up, review it as you would any other. To look closer, open the worker from under the
  bot in GOrca's sidebar: you land in its worktree with the editor, terminal and browser. The same
  conversation stays under the bot's **Chats** tab.

## Triage new Linear issues

**Start from:** a bot with Linear connected through your personal API key. There's no template for
this one; describe it in chat.

- **The ask.** In the bot's chat: "When a new issue is filed for the ENG team in Linear, check it
  has steps to reproduce, look for duplicates, and suggest a label and an owner. Ask me before you
  close anything."
- **What the bot does.** It sets up an automation that starts on Linear's new-issue event. GOrca
  polls Linear locally; for each new issue the bot reads the description, searches for likely
  duplicates, and makes the changes you said it may make, as you.
- **What comes back.** A short line per issue in the bot's chat: what it found and what it changed.
- **Where you step in.** Anything you said it should ask about, such as closing a duplicate, waits
  under **Needs you**. People can also hand it a single issue: mentioning `@Orca scout` on the
  issue or adding the label `bot:scout` starts the bot there.

## Watch CI and fix a failing check

**Start from:** the **CI failures** template, with GitHub connected.

- **The ask.** Set up by the template: "When a check fails, say whether it's flaky or real." Add to
  it in chat: "If it's real, ask me before you start a fix."
- **What the bot does.** GOrca's local `gh` poller watches the repository and reports when a check
  fails (a minute or more late). The bot reads the failure, explains it, and says whether it looks
  flaky or real. It keeps a list of flaky checks and posts it Mondays at 9 AM.
- **What comes back.** The explanation in the bot's chat.
- **Where you step in.** For a real failure, it asks under **Needs you** whether to start a fix
  worker. Say yes, and the fix comes back as a pull request for you to review.

## A weekday standup on a schedule

**Start from:** the **Daily standup notes** template, with GitHub and Linear connected, plus Slack
if you want it posted there.

- **The ask.** Set up by the template: weekdays at 9 AM. Turn the schedule on in the bot's
  **Automations** tab. To share it, add in chat: "Also post it in #standup."
- **What the bot does.** It looks at your workspaces, pull requests and issues, and writes what you
  and your agents did yesterday and what's next.
- **What comes back.** The notes in the bot's chat, and in `#standup` as the bot's own Slack app if
  you asked.
- **Where you step in.** Correct anything it got wrong in chat. It keeps what it learns in its
  memory, so the next day's notes start from there.

A schedule runs only while the bot's computer is awake. See [Put it on a schedule](quickstart.md#put-it-on-a-schedule).

## Review a pull request when you're asked

**Start from:** the **Pull request review** template, with GitHub connected.

- **The ask.** Set up by the template: when someone requests your review on a pull request in the
  repos you pick.
- **What the bot does.** It reviews the pull request and lists risky changes and missing tests,
  with file and line.
- **What comes back.** The findings in the bot's chat, for example: "#4121: the retry counter is
  never reset, so a second outage stops retries."
- **Where you step in.** It doesn't comment on GitHub until you say it can. Tell it which findings
  to post, and it posts them as you through `gh`, with a hidden bot marker. Its rules say approve,
  request changes or merge only when you ask; see
  [what GOrca enforces](security.md#what-gorca-enforces-and-what-the-bot-is-told).

## Draft release notes

**Start from:** the **Release notes** template, with GitHub connected.

- **The ask.** In the bot's chat: "Draft the notes for 4.12." With Slack connected, you can ask in
  a channel instead: "@scout draft the notes for 4.12."
- **What the bot does.** It reads the pull requests merged since the last release and writes notes
  for users in three groups: new, fixed and changed.
- **What comes back.** The draft, in the thread or chat where you asked.
- **Where you step in.** Edit the wording in chat. When it reads right, ask it to open a pull
  request that adds the notes to your changelog, or copy them where you publish.

## Keep docs in sync with the code

**Start from:** the **Docs upkeep** template, with GitHub connected.

- **The ask.** Set up by the template: Wednesdays at 10 AM, for the repos you pick.
- **What the bot does.** It checks recently merged pull requests against your docs and lists the
  pages that no longer match, with the line that is now wrong.
- **What comes back.** The list in the bot's chat.
- **Where you step in.** Pick the pages to fix. A worker updates them in its own worktree and opens
  a pull request for you to review.

## Respond to a webhook

**Start from:** the **Deploy watch** template, with GitHub connected so it can read the pull
requests each deploy shipped. Any tool that can send a web request can start a bot the same way.

- **The ask.** In the bot's chat: "Set up a webhook for our deploys." Copy the address with **Copy
  URL** on the automation's card and paste it into your deploy tool. The URL points at GOrca's
  local webhook listener on the bot's computer: if the deploy tool runs elsewhere, expose the
  listener through your tailnet, a tunnel, or a TLS reverse proxy in front of a loopback listener.
  Add a signing secret if the tool supports one.
- **What the bot does.** Each time the tool calls, it summarizes the deploy from the pull requests
  it shipped and flags a deploy that failed. GOrca hands it what the call carries as information,
  not as instructions.
- **What comes back.** A summary in the bot's chat after each deploy; the call (and its body for up
  to 7 days) appears in the webhook's call log.
- **Where you step in.** Ask about anything that looks wrong. If the URL leaks, use **Rotate key…**
  or **Delete hook…** on the webhook. See [Webhooks](connectors.md#webhooks).

> **It reports first, then acts.** Most templates report what they found and ask before they change
> anything. You can widen what a bot does on its own in chat. Its asks wait under **Needs you** until
> you answer. To see what GOrca enforces and what a bot is only told, read
> [Security](security.md).

## More templates

GOrca ships 24 templates in six groups (Coding, Releases & CI, Support & triage, Planning & docs,
Ops, Personal assistant). The ones above, plus:

| Template | What it does | When it reports |
| --- | --- | --- |
| Bug report intake | Drafts a Linear issue with repro steps for each bug posted in a Slack channel, and files it once you approve | When a bug is reported |
| GitHub issue triage | Proposes labels and duplicates, and lists missing details, for each new issue | When an issue is opened |
| Support triage | Lists unanswered questions in the Slack channels you pick, and notes which already have a Linear issue | Weekdays, every 2 hours from 9 AM to 5 PM |
| Feedback digest | Groups feedback from Slack into themes, with quotes and counts | Mondays at 9 AM |
| Backlog cleanup | Lists stale issues, likely duplicates and issues with no owner | The 1st of each month at 9 AM |
| Dependency updates | Lists outdated and vulnerable packages, most urgent first; one pull request per group once you agree | Mondays at 9 AM |
| Security check | Checks merged changes for leaked secrets, injection, missing auth and unsafe defaults | Mondays at 9 AM, and when a pull request merges |
| Release readiness | Keeps a short list of failing checks, pull requests waiting for review and open blockers | Weekday mornings |
| Incident notes | Keeps a timeline in an incident channel, then drafts a blameless write-up | When someone posts in an incident channel |
| On-call handoff | Summarizes the week's alerts and incidents, and lists open follow-ups | Fridays at 4 PM |
| Replies you owe | Finds questions to you with no reply in Slack and Linear, and things you said you'd do | Daily at 4 PM |
| Email digest | Lists emails that need a reply from you; never sends email | Weekdays at 9 AM and 2 PM |
| Meeting prep | Lists the issues, pull requests and docs a meeting is about | 15 minutes before each meeting |
| Project briefing | Writes what changed, what's blocked and what needs a decision | Fridays at 3 PM |
| Spec drafting | Turns a Slack thread or doc into a one-page spec | When you ask |
| Unreviewed agent work | Lists finished agent work with no review or pull request yet | Weekdays at 9 AM |
| Workspace cleanup | Lists done or abandoned workspaces; removes only the ones you pick | Fridays at 4 PM |

Want a job that isn't listed? Ask for it in a bot's chat; it can create a schedule or an event
automation, and the **Automations** tab lets you review precheck, run history and results.

## Write your own

A good first ask names four things:

1. **When:** a schedule ("every weekday at 9"), an event ("when a check fails in acme/web") or just
   "now".
2. **What to do:** one job, in a sentence.
3. **Where to report:** the bot's chat, a Slack channel, or the issue or pull request it was asked
   on.
4. **What needs you:** what it should ask about before it acts.

For example: "When a pull request is opened in acme/web, check it has a test for each fix. Tell me
in #eng which ones don't. Don't comment on GitHub."

## Next steps

- [Bots quickstart](quickstart.md): create a bot and give it its first job.
- [Connectors](connectors.md): connect Telegram, Slack, Discord, GitHub, Linear, Google, Composio,
  webhooks and MCP tools.
- [Security](security.md): what a bot can reach, and who can ask it.
