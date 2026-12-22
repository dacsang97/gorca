<div align="center">
  <img src="assets/icon.svg" width="132" height="132" alt="GOrca icon" />

  <h1>GOrca</h1>

  <p>
    <strong>A native GPU terminal and coding-agent workbench — Orca-compatible, without Electron.</strong>
  </p>

  <p>
    <a href="https://github.com/dacsang97/gorca/actions/workflows/ci.yml"><img src="https://github.com/dacsang97/gorca/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
    <img src="https://img.shields.io/badge/CGO__ENABLED-0-00ADD8?logo=go&logoColor=white" alt="CGO_ENABLED=0" />
    <img src="https://img.shields.io/badge/platform-macOS%20ARM64%20%7C%20Windows%20x64-1B2026" alt="macOS ARM64 | Windows x64" />
    <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue" alt="Apache-2.0 License" /></a>
  </p>
</div>

---

Run Claude Code, Codex, Gemini, OpenCode, or plain shells side by side in workspaces that stay alive in the background. **GOrca** pairs a native GPU desktop interface with a pure-Go `gorcad` daemon — keeping full compatibility with your Orca workspaces, Remote Servers, and Orca Mobile app while shipping **zero Node.js, Bun, or Electron dependencies**.

- **Native GPU speed, zero Chromium bloat.** Rendered directly on the GPU with [`mygo`](https://github.com/egoist/mygo) and `libghostty-vt` (`CGO_ENABLED=0`), with native OS WebViews reserved strictly for browser tabs when you open one.
- **Appearance.** Choose System, Light, or Dark in Settings → Appearance. The desktop uses Orca’s neutral surfaces, Lucide controls and file icons, and bundled agent marks. Terminals use Ghostty Default Style Dark or Builtin Tango Light.
- **Sessions outlive the window.** Terminals and structured agent sessions run inside `gorcad`, a detached background daemon. Quit GOrca and your shells keep running; reopen it and every split, tab, and scrollback is right where you left it.
- **Pane headers.** Each pane shows its active tab’s title. Hover anywhere on the header to split right or down, expand or restore the layout, or close the active tab. Drag the dotted grip to the center of another pane to swap them, or to an edge to place the pane beside it. Press Esc to cancel a drag.
- **Seamless desktop-to-phone handoff.** Speaks Orca's end-to-end encrypted WebSocket protocol (`X25519`, `AES-256-GCM`, `XSalsa20-Poly1305`, `Ed25519` device keys). Pair **Orca Mobile** via QR over Orca Relay, Tailscale or LAN, work at phone-fitted dimensions on the go, preview workspace files, images, and read-only terminal artifacts, stream live browser tabs (including host `localhost` apps) while the GOrca desktop app is running, and click **Restore** when you return to your desk. For direct connections, after quitting the GOrca window, terminals and workspace files remain available to paired devices while browser streaming pauses until GOrca reopens.
- **Safe, reversible Orca migration.** Imports existing Orca SQLite v3 profiles, open tabs, saved Remote Servers, and paired devices into an isolated GOrca profile — sealing a rollback backup so you can switch back in one click without re-pairing.
- **A CLI agents can drive.** Ships a pure-Go, profile-scoped `gorca` CLI automatically placed on every shell and agent `PATH` to open tabs, split panes, inspect worktrees, and coordinate worker runs.
- **Workspace context menus.** Right-click a pane or tab to copy its ID for debugging. In Files, right-click to create files and folders, copy absolute or workspace-relative paths, reveal local items in Finder or Explorer, rename, or delete with confirmation. Close affected editor or diff tabs before renaming or deleting. Remote rename requires a GOrca server that supports safe rename.

## Architecture

| Binary | Role |
| :--- | :--- |
| **`cmd/gorca-desktop`** | Native GPU desktop app (`mygo` + `libghostty-vt` terminal panes, split tree, Git diff review, file explorer, native `mygo.WebView` browser tabs, QR mobile pairing, and profile switcher). |
| **`cmd/gorcad`** | Detached pure-Go (`CGO_ENABLED=0`) runtime daemon speaking Orca's local Unix Socket / Named Pipe RPC and E2EE v1/v2 WebSocket protocol, backed by verified Rust `orca-terminal-host` (PTY) and `orca-sidecar` (file watcher) helpers. |
| **`cmd/gorca`** | Pure-Go profile-scoped CLI (`GORCA_PROFILE`) injected onto interactive shell and agent chat `PATH`s. |

## Quick Start

Open **Settings** with the sidebar gear, the **Open Settings** command, **GOrca → Settings…** on macOS, or **⌘ ,** on macOS (**Ctrl+,** on Windows). Settings opens inside the main window. Choose **Back to app**, press **Esc** with search cleared, or use **⌘W** (**Ctrl+W** on Windows) to return to the previous view. Workspace tabs and terminal sessions stay open.

GOrca loads projects and spaces on this computer first. Saved machines load in the background. You can open a space as soon as its machine responds, without waiting for other machines or their agent lists.

**Settings → Updates** shows the versions of GOrca desktop, Orcad core and Orca Web Shell on this computer. Use **Restart GOrca** to finish installing a downloaded desktop update, even if you dismissed its notice. On macOS, **GOrca → Check for Updates…** checks the desktop app only.
GOrca checks for a new desktop release soon after launch and then every hour while it runs. When one is found, a notice appears in the bottom right corner of the main window. If automatic downloads are on, the update installs in the background and the notice offers **Restart** to finish it.
After a desktop update, GOrca automatically applies the new local Orcad build when it is safe to restart. Local terminals reconnect to the same shells. New terminals use the updated build immediately, and the previous terminal host exits when its last shell closes. The current terminal host also shuts down after about a minute idle and starts again when you open a new terminal, even if an older host still has sessions. Paired machines are not restarted.
If the local runtime is still starting or restarting, GOrca waits instead of starting competing copies. Retry in **Settings → Updates** to reconnect the local workspace without reopening GOrca.
When a signed delta is available for the installed desktop version, GOrca downloads the patch instead of the full update. If the patch cannot be applied or verified, GOrca downloads the full signed update.

On Windows, if you manually configured a program-specific firewall rule for Orcad, it remains in place while that daemon is running. After Orcad switches to a new build, apply the rule to the new runtime executable if paired clients need inbound LAN access.

**Workspaces** opens the full-height **Projects** list. Use the bell **Activity** just below Workspaces to see agents, or use the bell in the sidebar header when the app rail is hidden. Select an agent to jump to its pane. Each view keeps its own search, host selection and project filters. Use **⌥⌘F** on macOS or **Ctrl+Alt+F** on Windows to search the current view, **↑/↓** and **Enter** to open a match, and **Esc** to clear the search. The **⌘** button opens the Command Palette.

- Open a parent folder such as `naops` and choose which immediate Git repositories to add as workspaces. You can skip this step. Linked worktrees appear under their repository. GOrca leaves deeper folders such as `ref/orca` out of the scan.
- To add another repository later, use **+ → Add Existing Workspace…** on the folder, or right-click a folder in **Files** and choose **Add as Workspace**. The **+** menu also lets you rescan, create a folder with optional Git initialization, or clone a repository. A badge indicates newly discovered repositories on the active machine. GOrca waits for your selection before adding them.
- Use **… → Manage Workspaces…** on the parent to reorder or detach children. A grouped repository appears only under its parent. Detaching it returns it to the top level with its files and worktrees intact.
- Select the parent to work from its directory, or select a child or worktree for its own tabs, terminals, agents and Git changes. **Files** and **Search** start at the parent so shared files stay accessible. In **Files**, choose **Active** to browse the selected checkout and **Parent** to return.
- Hover over a Git project and click **+** to create a workspace. **Shared folder** keeps tabs and terminals separate while sharing files. In Git repositories, choose **Git worktree** for an isolated checkout and select or type a base branch. Leave the base blank to start from HEAD.
- Right-click a workspace to pin it, change its status, rename it or copy its path. Archive a secondary workspace to hide it without removing its files. Use the project’s **…** menu in the project grouping to restore it. Expand a parent workspace to see its children.
- **Workspace options** lets you group by project, status or PR, sort workspaces and hide sleeping, default-branch, detached HEAD, automation-created, CLI-created or other-client workspaces. **Except default branch** keeps the main checkout visible when hiding sleeping workspaces. **Needs attention** and **Agents running** can be combined.
- **Activity options** filters by unread activity, status, project, host and workspace origin. Group agents by status, project, worktree or agent, or use a flat list. Toggle child agents, idle agents, compact mode and search independently. The selected agent stays visible when its host or project is filtered out.
- In either view, click a machine in the footer menu to show just that machine, tick checkboxes for several, or choose **Online machines**. **Reset filters** affects the current view only. Older hosts may omit workspace origin information.

The activity button beside the machine filter opens **Resource Manager** for this computer. **Resources** separates GOrca's processes from projects and spaces and shows CPU and memory where available. Click a terminal, browser, or chat row to jump to its open tab or split pane. **PTYs** lists running terminals; **Cleanup** can end standalone terminals or remove merged or archived Git worktrees without forcing Git. The **More actions** menu can restart the local daemon without stopping its PTYs, or end all running local terminal sessions after confirmation. Neither action targets paired machines.

In **Settings → Machines** and the automation editor, open a dropdown and type the start of an option or use the arrow keys. Press **Enter** to select it or **Esc** to close the list without changing the value.

To rename a remote machine, right-click its header in the sidebar and choose **Rename Machine…**, or click **Rename…** beside it in **Settings → Machines**. The name is shown only in GOrca on this computer: the saved link, Orca Desktop and the remote machine keep their own names. Leave the field blank, or click **Use saved name**, to show the saved name again.

Use **+** on the workspace tab bar to open a terminal or browser, start an agent, or split the pane. The **Agents** section lists the agent CLIs detected on the workspace runtime host. Click an agent to open it on its default surface, or open its panel (hover, **→**, or **Enter**) to pick a model, an effort level and **Fast** mode where the agent offers them, type an optional opening prompt, and choose **Launch terminal** or **Launch chat**. **Enter** launches the default surface and **⌘ Enter** (**Ctrl+Enter** on Windows and Linux) the other one. Models come from the agent's own CLI; when an agent lists models from several providers (as OMP does), they are grouped by provider, and a search such as `fable devin` narrows by model and provider at once; your last picks per agent are kept until GOrca quits. Switch profiles in **Settings → Profiles**.

**Settings → Agents** sets that default and shows this computer's agent CLIs:

- **Open agents as** chooses **Chat** or **Terminal** (the default) for agents opened from this computer. An installed agent that can run as a chat has its own **Chat | CLI** switch, which wins over the default.
- **Installed** lists the detected CLIs with their paths. GOrca looks on the runtime's `PATH`, in the usual install folders and on your login shell's `PATH`. After installing a CLI, click **Refresh** to read the shell's `PATH` again; no restart is needed.
- **Available to install** lists the other agents GOrca knows, each with a link to its install guide and, where the vendor publishes one, the install command to copy into a terminal.

### Agent chat

A chat tab talks to the agent's CLI on the workspace host without a terminal. **Claude Code** (`claude`), **Codex** (`codex`), **Oh My Pi** (`omp`), **Pi** (`pi`) and **Antigravity** (`agy`) can run as chats; the CLI must be installed and signed in on that host, and a chat starts it with the same `PATH` and environment as your login shell.

- **Timeline:** replies stream in as they are written, with the agent's thinking, tool calls (command, file and search summaries that expand to input and output), file changes as diffs, its task list, and how long each turn worked.
- **Composer:** **Enter** sends and **Shift+Enter** adds a line. While the agent works, **Esc** or **Stop** ends the turn, and a message you send waits in a queue above the composer until the turn ends; remove a waiting message with its **×**. If a message cannot be sent it stays in the composer with the reason shown above it.
- **Reply** under a message adds a quote of up to 500 characters to your next message. Click the quote above the composer to see the original, or × to cancel. The quote travels as plain text. A slash command sent without attachments leaves the quote for your next message.
- **Find prompts** opens the list of your messages. Use **⌘F** on macOS or **Ctrl+F** elsewhere, type to filter, then use **↑/↓** and **Enter** to jump. **Esc** closes the list. Use **Load earlier** for older history. The marks on the right edge jump directly to prompts.
- **Approvals and questions:** when the agent asks to run something or asks you a question, answer in the timeline. Dismissing a prompt declines it and lets the turn go on.
- **Model, effort and permissions:** the model button in the composer opens one picker: the agents the host can run as chats down the left, the chosen agent's models beside them, a search across every agent's models, and the effort level and **Fast** mode at the bottom. The permission mode (**Ask every time**, **Accept edits**, **Auto**, **Full access**, as far as the agent has them) has its own menu. A change applies from the next message.
- **Switching agent in a chat:** pick a model of another agent in that picker. The chat stays on the current agent until your next message (**Cancel** in the picker undoes the pick); then the new agent takes over in the same tab, a divider marks the change, and the new agent is given an excerpt of the conversation so far (up to about 36,000 characters) with your message. Switching back before the new agent has answered resumes the first agent's own conversation.
- **From a terminal:** right-click a terminal or its tab running an agent that can chat and choose **Continue in chat**. The terminal closes and a chat tab resumes that agent's conversation; earlier messages stay in the agent's own history and are not copied into the chat.
- **Where it runs:** the line under the composer names the machine, the project and workspace, and the branch. Click the folder or branch to copy it.
- **When something fails:** a turn that fails says why in the timeline, including the CLI's own last words when it exits (for example a sign-in or quota message).
- **Restarts:** a running turn keeps going while GOrca or Orcad restarts and the chat catches up when it reopens.

Open the right sidebar from the right end of the tab bar, and hide it from the right corner of its own header. Use **Files**, **Changes**, and **Search** in that header to switch tools, or drag the divider to resize the sidebar.

On macOS, **⌘ Backspace** clears the terminal input line. The terminal includes Nerd Font prompt symbols; no separate font installation is needed. When GOrca is paired to an Orca desktop host, selecting a synced tab also selects it on that host.

Hold **⌘** on macOS or **Ctrl** on Windows/Linux while hovering over terminal output to underline a URL or path. Click while holding the key to open the URL in your browser, open a file in the editor, or reveal a folder in **Files**. Local folders outside the workspace are revealed in your system file manager.

Paste a screenshot or copied files, or drop files onto a terminal pane, to insert their paths without running a command. For paired hosts, GOrca uploads files into the host’s temporary directory rather than the worktree (up to 18 MiB per file).

### Local bots

**Bots** appears above **Projects** in the workspace sidebar by default. Select **New bot** or use the **+** menu beside Bots. If you previously disabled Bots, select **Enable Bots** in the sidebar. In **New bot**, choose a picture, enter a name and describe the bot in up to 1,000 characters. Choose Claude Code, Codex or Oh My Pi and a permission mode. Install and sign in to the selected CLI locally before chatting. **Create** (⌘ Enter on macOS, Ctrl Enter elsewhere) opens Home chat. Esc cancels and keeps the workspace in view.

Select **Bot templates** beside Bots, or **Template** before typing in New bot. Search the 24 templates or filter by category. Choose **Use template** to customize the identity, skills and schedules. Schedules start paused. Resume them individually under **Automations**. The first message is a draft for you to review. Templates use local files and information you supply.

Bot and group home folders stay under **Bots** while Bots is enabled. Opening another chat reuses the same home folder. Use the chevron beside each bot to show or hide its chats while browsing Projects. Idle chats older than a day appear under **Show older**. Home chat leads each bot's chats and stays visible with the active chat. A new bot opens its Home chat itself and shows its setup steps until it answers; if setup fails, choose **Try again**. Bot chats are not listed in Activity. Select the **Bots** or **Projects** title to fold that list; folding lasts until you unfold it. Folded Bots shows one face per bot, bots that need you first. Use **Collapse all bots** to fold every bot. Drag the line between the two lists, or focus it and press Up or Down, to resize Bots; double-click it to reset. Search Bots to reveal matching chats without changing which bots stay expanded.

**Bot options** beside Bots sorts local bots by name, recent activity or **Agent Activity**. The last option puts requests for attention and unread chats first, then running work. Hide paused or sleeping bots independently. The active bot stays visible. These choices last until you quit.

**Oh My Pi** bot chats use `omp acp`. The standard chat picker lets you switch between Claude Code, Codex and Oh My Pi for the current conversation. Select a model or leave **Default** to use the agent’s configuration. New OMP chats remember your last OMP model choice for that bot. If its provider is offline, stop the turn, choose a reachable model and send again. Changing a bot’s model leaves the system-wide OMP configuration alone.

**Import from another app** in the Bots **+** menu opens detected local bots. **Rescan agents** refreshes the local CLI inventory. Installed CLIs without a Bot driver are listed separately.

The center tab strip keeps **Home** open alongside chats and files. Drag the divider to resize the right sidebar or use **Toggle right sidebar** to hide it. **Home** on the right groups items by status, shows upcoming automations and opens bot settings from the gear. Select an item to read its activity and open its related chat. Select an automation to inspect its instructions and precheck, run it, pause or resume it, or confirm deletion. Select an **Up next** suggestion to start or dismiss it.

**Chats** lists Home first, shows unread chats and requests for attention, and groups workers under the chat that started them. Search includes past messages on the local host. Narrow the query if more than 100 chats match.

**Files** browses the bot’s own folder. Use **Find bot file** to open a file by name or **Search** to find text and jump to the matching line. Files open in separate center tabs. A dot marks unsaved changes. During this session, reopening an edited file restores its draft. Right-click a file to copy its path or reveal it in the system file manager when the local path is available. The **+** on the tab strip opens a chat or takes you to all items and automations, including prechecks.

Open the gear in the right **Home** panel to change the bot’s picture, name, agent, permissions and notifications. Select a row for details. Press Esc to go back one level. **Active** pauses or resumes the bot. For Claude Code bots, **Schedule** controls **Look around** and **Memory upkeep**. Switching upkeep off and on preserves its frequency and local time.

**Permissions** belong to the bot, not to one chat. Change them in bot settings or with the shield in the bot chat’s composer. The choice applies to every chat of the bot and to its automations and scheduled runs, from each one’s next turn; a turn already running and an approval already waiting keep the mode they started with. **Ask for approval** asks before tool calls the agent does not allow on its own. Oh My Pi asks before every tool call, reads included. **Full access** lets the bot run commands, edit files outside its folder and read URLs without asking. Only you can change permissions, from the GOrca app on the bot’s computer or from your paired phone. Before every switch to Full access, and when a bot with Full access moves to another agent and should keep it, GOrca shows its own confirmation on the bot’s computer and saves nothing if you cancel, if it cannot ask or if the bot changed meanwhile. Moving a bot with Full access to another agent otherwise sets it back to Ask for approval. Oh My Pi and Codex bots offer Ask for approval and Full access; Claude Code bots also offer **Accept edits** and **Plan**. A bot keeps a mode its agent no longer offers, shown as it is, until you choose another. **Look around** runs only read, whatever the bot’s mode. With Full access, Oh My Pi keeps its fixed tool list and GOrca answers approvals only for those tools; anything else still asks.

To generate a bot picture, open **Change picture** when creating a bot or click its picture in bot settings. Choose an installed Codex or Antigravity CLI, describe the image, and select **Generate**. This uses the selected agent’s account and image allowance. Preview the result and select **Use picture** to apply it. A new bot saves the image when you create it.

In bot settings, **Computer** opens the bot’s file browser. **Memory** lists topic files and the archive, and shows when each memory change happened. **Tools** lists the bot’s own tools and inherited tools. Add or edit a command or URL, review a pending approval, or remove a tool with confirmation in the right panel. **Needs you → Approvals** opens the same list. Oh My Pi uses only its built-in tools. Approval still requires a recognized owner device.

Sign in once under **Settings → Profiles → Orca Cloud** for both Cloud webhooks and Orca Mobile. The account row in **Connectors** opens these app settings. Finish in your system browser on this computer. GOrca listens on a temporary loopback port for up to five minutes and saves the session separately for each local profile in the system credential store (Keychain, Credential Manager or Secret Service). **Sign out** removes the local session and requests revocation. GitHub uses its own sign-in.

Under **Settings → Access → Connectors**, expand **GitHub** and select **Watch pull requests** to run a task when someone else opens a pull request in a repository. Sign in with `gh auth login` and select **Refresh** if needed. Expand **Webhooks** and choose **Add webhook** to create a task for signed requests. Select a hook to see its Local and Cloud controls. Manage the local key with **Show key** or **New key**. Expand **Local listener** to view or change the listening address. Pause or remove tasks under **Manage automations**.

To receive calls through **Orca Cloud**, choose **Enable Orca Cloud** on a specific webhook. This registers the bot’s ID, name, agent, paused state and webhook rule with Orca Cloud. Its local URL stays separate. Use **Copy URL** and the key icon on the Cloud row, then send an HTTP POST to the Cloud URL with the header `Authorization: Bearer <key>`. Keep the key private. Keep GOrca open with this local profile active and signed in to receive calls. Signing out stops polling on this computer. The trash icon on the Cloud row asks you to confirm **Delete Cloud URL**. The local automation stays in place.

Under a bot's finished reply, the actions are **Copy**, **Reply**, **Fork**, **Scroll this message to top**, then the time. Copy and Reply leave out the lines that draw the bot's visual cards, and a reply to a bot quotes the bot by name.

**Fork** opens a new chat of the same bot whose context runs through the end of that reply's turn; the original chat and Home chat stay as they are. The new chat shows the copied messages under a divider. With your first message there, its agent gets the conversation in one of two ways. Where the agent can copy its own saved conversation, it does: Codex forks the thread through that turn, Claude Code forks its transcript at that reply, and Oh My Pi copies its session while that reply's turn is still the original chat's last. Otherwise, or if the agent's copy fails, the agent gets the copied messages as one excerpt within the same limits as an agent switch. Either way, nothing said after that reply reaches it, the original's tool calls are not run again, and it starts as any new chat of the bot: told the bot's current rules once, in the bot's current permission mode, without the original's queue, approvals or automations. Fork appears only where the bot's computer offers it, stays disabled until that computer has said so, and is not offered on replies a bot posted with its reply tool, on a sub-agent's replies or while the turn is still running. Group and look around chats cannot be forked. A fork that got no answer can be tried again and still makes one chat. When Claude Code cannot open the original's saved conversation, that first message fails; send it again and the excerpt goes with it.

Use **Home chat** for ongoing work, **New chat** for a separate conversation, or **New group** to talk to several bots. Select a bot to review items and approvals, manage its tools and memory, or run, pause and remove schedules under **Automations**. Removing a bot keeps its home folder. Linked project skills load only after review and approval, and changes require another review. GitHub automation uses `gh` polling on this computer. Configured webhook automations accept signed requests.

**Discord bridge** GOrca does not embed Discord. The separate `1s serve` sidecar in `ght-discord/1s-cli` can target local GOrca bots. Set `GORCA_ORCA_BIN` to GOrca's absolute profile launcher and restart the sidecar. If a custom binary is outside `<profile>/cli/bin`, set `GORCA_ORCA_PROFILE` to the absolute profile directory. Set `GORCA_BOTS_DIR` to GOrca's `<profile>/profiles/<profile-id>/bots` instead of the default `~/.orca/bots`. The sidecar launches a separate chat in the bot's home using its configured agent and `--worktree path:<bot-home>`.

### Resume terminal programs after a restart

On macOS and Linux, go to **Settings → Experimental → Program Resume (OSC 7577)**, click **Enable**, and open a new terminal. An OSC 7577-aware program (for example, Pi) can register a resume command. If the PTY host is lost, reopening the workspace can restore that program in its saved pane instead of opening a fresh shell. Existing live panes reattach normally; closing a pane or quitting its program does not schedule a relaunch.

Enable this only for profiles where you trust the programs you run locally: a program that registers a resume command can cause it to run later under your account. Resume is off by default and does not apply to elevated sessions, Windows, or paired remote hosts.

### CLI compatibility

Run `gorca agent-context --json` for the public command schema, even when the desktop is closed. This describes the reference CLI. Individual operations still depend on the connected host and its providers. Project setup and cloning currently run on the local host. Profile exports and rollback, local plugin authoring and the MCP bridge are unavailable in this build.

To check the generated CLI and RPC metadata against a trusted Orca checkout with its dependencies installed, run `bun scripts/sync-orca-contract.mjs ../ref/orca --check`. Omit `--check` to regenerate after reviewing upstream changes. The pinned migration fixture remains separate.

### Run in Development

With [Naspeed](https://github.com/dacsang97/naspeed), run:

```bash
ns dev
```

Naspeed supervises `gorcad-dev` and MyGo. MyGo reloads the desktop UI. A daemon rebuild briefly disconnects the desktop and paired phones. On macOS, the first launch stages both `gorca` and `gorcad` for signing if either helper is missing. The CLI runs on demand.

The dev desktop, daemon and `gorca-dev` share `~/.gorca/dev-orcad-profile`. Use `GORCA_DEV_PROFILE` to select another directory. Development ignores inherited production and Orca profile settings. A failed first launch can leave an empty directory or logs, which startup accepts. If the directory contains unrelated data, leave it intact and run `GORCA_DEV_PROFILE="$HOME/.gorca/dev-clean" ns dev`. Export the same setting in external shells that run `gorca-dev`.

Use `go install ./cmd/gorca ./cmd/gorca-dev` for standalone commands on your Go bin path. The desktop entry point is `./cmd/gorca-desktop`.

On macOS ARM64 and Windows x64, `ns dev` uses the same per-user helper installation as packaged GOrca. It downloads a verified helper set if missing; an existing installation works offline.

A new `ns dev` profile starts empty even if Orca is installed. Add a project directly; no migration is required. Existing dev profiles keep their projects.

For mobile pairing in `ns dev`, use Embedded Tailscale below, or keep using the host's Tailscale: connect the development machine and phone to the same tailnet before launching `ns dev`.

Orca Mobile opens Markdown tabs as read-only previews of the saved file. Save desktop edits before refreshing the preview on your phone.

### Orca Relay

Open **Settings → Profiles → Orca Cloud** and sign in with an account that has Relay access. When the status reads **Orca Relay connected**, open **Pair Orca Mobile App (QR)**, choose **Orca Relay**, confirm pairing and scan the temporary QR in Orca Mobile. Relay pairing keeps the local listener on its existing address. Keep GOrca open on the signed-in profile. Signing out stops Relay and Cloud webhook delivery. Tailscale and LAN pairing work independently.

### Embedded Tailscale

Open **Settings → Runtime → Embedded Tailscale**, click **Enable**, then **Open sign-in**. Approve the Orcad node in Tailscale if your tailnet requires device approval. Orcad keeps its own node identity in the private GOrca profile and reconnects on restart. No host Tailscale app, VPN connection, or administrator privileges are required.

- **Inbound:** On another device in the tailnet, scan the existing Orca Mobile QR or use **Copy desktop pairing link** with a compatible Orca desktop or CLI. Tailnet access and Orca pairing are both required. Orcad listens on tailnet TCP `6768` by default (`orcad --port` overrides it).
- **Outbound:** GOrca's saved Orca servers and GOrca's `gorca` CLI pairing links try the embedded node first for Tailscale IPs or full MagicDNS names (`*.ts.net`) while it is enabled, falling back to the normal host network (such as an active host Tailscale connection) if the embedded node is disconnected or cannot reach the peer. Other destinations use the normal host network directly. Embedded Tailscale does not route the host's traffic or terminal subprocesses.
  GOrca terminals expose `gorca` for production and `gorca-dev` for development through `GORCA_CLI_COMMAND`. Reopen existing terminals after upgrading. External shells can run the launcher under `<profile>/cli/gorca-bin/` (`.exe` on Windows). Standalone `gorca` defaults to the installed GOrca profile. Set `GORCA_PROFILE` for an explicit target. Older `ORCA_USER_DATA_PATH` settings are honored only for profiles with a completed GOrca migration.
- Runtime Settings shows the signed-in account, current tailnet, ACL tags, configured control server, preferred hostname, and advertised endpoint. **Disable** disconnects the node and keeps its saved login. **Sign out** disconnects the node and requires a new sign-in. The separate **Host Network Bind Policy** is unchanged.
- **Limit access to your Tailscale account** also verifies that the inbound peer belongs to the embedded node's Tailscale account. Tagged devices are not personal accounts. The switch is off by default and does not change host listeners or outbound routing. **Preferred Hostname → Edit** changes the name Orcad requests from Tailscale; existing MagicDNS names may be managed by the tailnet admin. Saving either setting restarts an enabled embedded node and disconnects its sessions.

### Developer Mode & Debug Skill

Open **Settings → Developer** and turn on **Developer Mode** to let a coding agent read GOrca's logs and runtime state with `gorca debug`. Every `debug` command is read-only, and Orcad answers it only while Developer Mode is on.

- **Debug Skill → gorca-debug skill** installs a discovery stub into the agents' global skill folders, like the Orchestrator skill. The agent loads the version-matched guide with `gorca skills get gorca-debug`, so no MCP server, port or token needs setting up. **Copy prompt** copies a starting request for the agent.
- `gorca debug status`, `gorca debug logs`, `gorca debug log` (newest lines of the `orcad` or `desktop` log, filtered with `--contains`, `--regex` or `--since`; pass the printed `cursor` back as `--cursor` to follow new lines) and `gorca debug rpc <method>` (a fixed set of read-only Orcad calls such as `terminal.list` and `terminal.read`; `gorca debug rpc --help` lists them). Add `--json` for machine-readable output.
- By default `gorca debug` reads the GOrca that started the terminal. `--build prod` and `--build dev` pick this computer's packaged GOrca or its `ns dev` build, so an agent can debug both side by side.
- `--environment <saved server>` reads a paired remote computer over the same end-to-end encrypted connection as other `gorca` commands, if that computer has Developer Mode on. Paired desktops keep their own permissions inside `gorca debug rpc`; phones cannot use `gorca debug`.
- Logs live in the Orcad profile: `orcad-go.log` from the daemon and `gorca-desktop.log` from the app window, which rolls over to `.1` at 16 MiB. Under `ns dev`, Orcad also copies its terminal output, crash reports included, into `orcad-go.log` and rolls it over the same way. Logs and `terminal.read` can contain paths and command output; secrets are redacted.

### Orca Mobile Notifications

In Orca Mobile, open **Settings → Notifications**, turn on **Enable notifications**, and allow notifications in iOS or Android settings. Use **Send test notification** to check delivery. If **Only when desktop is away** is enabled, a connected desktop reporting itself active can suppress agent alerts.

For agent CLIs running in GOrca terminals, enable [Managed Agent Hooks](#managed-agent-hooks) and reopen the terminal before starting the agent. Alerts are worded as Orca words them. A hook-reported alert is titled with the project and workspace, the agent and its state (for example *gorca / main - Claude finished* or *… - Codex needs input*), and its body is the turn's last reply, else the tool in use (*Using Bash: npm test*), else *Claude finished.* Without hooks, GOrca still sends a *Task complete in &lt;workspace&gt;* alert, with the project and the agent's terminal title as its body, once per turn when the title goes from working back to rest and stays there for 1.5 seconds; it never alerts for a permission prompt, a bare shell title, or a pane whose hooks report status. Supported structured agent chats do not need terminal hooks.

### Run the Test Suite

```bash
# Run unit, E2EE protocol, SQLite v3 migration, cutover journal, and contract suites
CGO_ENABLED=0 go test -tags=mygo_nowebview ./cmd/... ./internal/... ./tests/e2e/...
```

Run the Go lint check locally with the [golangci-lint version pinned in CI](.github/workflows/ci.yml):

```bash
CGO_ENABLED=0 golangci-lint run
```

### Build Signed Installers

The app embeds the Go `gorcad` daemon and standalone `gorca` CLI. On first launch, the local workspace opens without waiting for the Orca Web Shell download. If the download fails, local terminals still work. Retry the download in **Settings → Updates** after reconnecting.

GOrca verifies downloads before activation. If an agent is busy, an approval is pending, or terminal sessions cannot be verified, GOrca waits and retries the restart automatically. If Orcad is stuck, try **Retry restart** in **Settings → Updates** first. **Force restart…** asks you to confirm the local Orcad process ID. It can interrupt active agent turns but does not stop terminal workers. For Web Shell repairs, open **Version details → Repair Web Shell**.

```bash
# macOS Apple Silicon ≥ 13.5 (GOrca.app + .dmg)
./scripts/package-macos.sh
```

```powershell
# Windows x64 (GOrca.exe + NSIS setup installer)
pwsh ./scripts/package-windows.ps1
```

## Orchestrator

Turn on **Settings → Integrations → Orchestrator** to install the `orchestration` and `orca-cli` skills into this computer's agent skill folders (`~/.agents/skills`, plus `~/.claude/skills` and `~/.cursor/skills` for those agents). Then ask an agent running in a GOrca terminal to "use orchestration" and it splits the work across worker agents:

- **Workers:** `gorca orchestration worker-start --spec-file task.md --agent claude --worktree new-child` opens a tab for the worker in the chosen worktree (`current`, `new-child`, `new-top-level`, or a selector) and hands it the task. Workers can be Claude Code, Codex, Gemini, OpenCode, Copilot, Cursor, Pi, or Oh My Pi.
- **Mail:** a worker's `ask`, `send` and `worker_done` reach the terminal that started it; `reply` and `send --to dispatch:<id>` reach the worker the same way. The recipient is woken with a one-line pointer to `gorca orchestration check` once its agent is at rest (or mid-turn with `--interrupt`). Mail waits, and is retried, while the agent is busy, on a permission prompt, not running yet, or while someone has an unsent draft in that terminal. A finished worker's tab closes unless it was started with `--keep-open`.
- **Escalations:** when a worker's terminal closes or its agent exits before `worker_done`, or its agent stops on a prompt, its coordinator gets an `escalation` with `stopReason` `exited` or `blocked`. A late `worker_done` still settles the task.
- **Guides:** `gorca skills get orchestration` (and `--reference`, `--full`) prints the guide that matches the installed GOrca version, without an Orca installation.
- **Sidebar:** worktrees and tabs that the CLI or workers create, change, or remove appear in the sidebar as they change. Worktree selectors accept `id:`, `path:`, `name:` and `branch:`, and `--worktree current` resolves the worktree of the calling terminal or folder.

Not yet supported: `--on` remote placement, chat-session workers, and `issue:` / `identity:` worktree selectors. Turning the switch off removes only skill folders GOrca installed.

## Scheduled Automations

Switch between **Workspaces** and **Automations** from the `40px` Left App Rail (toggleable in **Settings → Appearance → Show left app rail**), or manage schedules from any terminal via `gorca automations`:

- **24/7 detached execution:** Schedules (5-field Vixie Cron, RFC 5545 `RRULE`, or presets such as `--daily`, `--weekdays`, `--hourly`, `--weekly` with full IANA timezone & DST evaluation) run inside `gorcad` even while the GOrca desktop window is closed, across this computer and paired remote `orcad` servers.
- **Workspaces & fail-closed `orca.yaml` trust:** Target an **existing** workspace (with optional authenticated Hook-PID `--reuse-session`) or provision a clean **new git worktree per run** (`-r<runNumber>`). When `orca.yaml` setup is enabled (`--setup run`), GOrca pins `setupTrustHash` (SHA-256) and refuses modified setup scripts before execution. An optional non-interactive shell `--precheck` runs before creating worktrees so no-op ticks skip cleanly and fold consecutive skip entries.
- **Hybrid surfaces & Orca Mobile parity:** Defaults to **`surface: "terminal"`** (Detached PTY + Managed Agent Hooks) for all agents so `terminalPaneKey` is populated for Orca Mobile's Run Details **Open agent** shortcut, while offering **`surface: "chat"`** (Zero-PTY Structured Relay with exact token usage) as an explicit opt-in for `claude` and `codex`.
- **Resume a finished run:** **Resume Last Run** opens the conversation in an interactive terminal. Automation cleanup no longer closes that terminal when you switch away. If session reuse is enabled, the next scheduled run starts a separate terminal.
- **Guardrails & auto-pruning:** Enforces per-run `runTimeoutMinutes`, process-stopping `gorca automations cancel-run`, deduplicated Orca Mobile Push alerts on blocked approvals and failures, automatic finished-PTY draining before `worktree.sleep`, and a 6-gate clean `new_per_run` worktree auto-pruner (`git branch -d`) plus a **Hide automation spaces** sidebar filter.

## Managed Agent Hooks

Enable opt-in terminal status and prompt-derived conversation titles in **Settings → Integrations → Agent hooks** (local host workspaces only; remote server connections do not install or read local hook titles).

- **Supported CLIs & approval:** Supports **Codex** (`codex`), **Claude Code** (`claude`), **Antigravity** (`agy`, on macOS and Windows), **Pi** (`pi`), and **Oh My Pi** (`omp`) without an Orca installation or any external LLM naming call. Codex hooks stay at **Approval required** until you approve GOrca's hook prompt inside Codex; GOrca never writes self-approvals into `~/.codex/config.toml` or shifts existing approved hook slots on install/repair.
- **Reopening existing terminals:** Terminals opened before enabling hooks do not carry pane-scoped hook credentials. Reopen existing terminal tabs after enabling so newly spawned shells and `+` menu launches bind to the local receiver.
- **Antigravity:** GOrca uses agy's hooks or OSC status. If neither reports, a foreground agy pane can still show **Working** while its visible composer says `esc to cancel`. An agy turn kept open by a backgrounded command shows **Monitoring background tasks**, and a finished turn's last reply comes from the hook or agy's transcript.
- **Subagents:** Claude Code, Codex, Pi, and Oh My Pi show reported subagents beneath the parent in the Agents sidebar. The pane stays active while a tracked child is working or waiting for input.
  In the same running Pi process, resuming a session restores its parked subagents. Oh My Pi keeps active tasks across resume and fork, but drops them on a fresh session.
- **Agents run by another agent:** An agent CLI that the pane's own agent starts as a subprocess (for example `agy` or `claude -p` run by Oh My Pi) does not change which agent the pane shows or its status.
- **Status without hooks:** An agent recognized only by its process or terminal title shows **Idle** at rest, and **Done** (unread) only after its title was seen working and then settling, i.e. after a turn actually ended.
- **Last replies:** Like Orca, the reply that ended an agent's turn (Claude Code, Codex, Antigravity, Pi and Oh My Pi; up to 8000 characters) is the agent row's subtitle and is shared on `worktree.ps` agent rows and on a finished tab's status with paired Mobile and Remote clients. It is cleared when the next prompt starts.
- **Privacy & automatic fallback:** Prompts and prompt-derived titles stay on the host and are read only over the authenticated owner-local socket (`gorca.agentHooks.localTitles`) — never in shared tab snapshots, `worktree.ps`, agent alerts, or paired Mobile/Remote WebSocket streams. Agent alerts do carry the last reply, the tool and its input preview, and, for alerts without hooks, the terminal title. When hooks are disabled, unavailable, or unapproved, GOrca falls back automatically to native process, terminal title, and OSC status detection without blocking terminal use.
- **Clean disable & coexistence:** Disabling revokes live pane capabilities immediately and removes only unmodified GOrca-owned artifacts (`~/.gorca/agent-hooks/`, `gorca-agent-status.ts` under `~/.pi/agent/extensions/` and `~/.omp/agent/extensions/`, and GOrca hook entries in `~/.claude/settings.json`, `~/.codex/hooks.json`, and the `gorca-status` bundle in `~/.gemini/config/hooks.json`), preserving user edits and any existing Orca hooks.

## Switching from Orca

On first launch, GOrca takes over your Orca profile without asking, as if Orca itself reopened: projects, workspaces, tabs, saved Remote Servers, and Orca Mobile pairings. Paired devices reconnect to GOrca without pairing again. Taking over the pairings needs Orca closed, so if Orca is still running GOrca shows **Quit Orca to finish switching** and continues automatically once Orca and its terminals have quit. GOrca asks you to choose only when it finds more than one Orca data folder, and offers **Start fresh** only if it cannot read Orca's data.

To copy Orca's projects again later, open **Settings → Profiles → Import from Orca**. That re-import works while Orca is open; ticking **Transfer Mobile & Remote Server pairings to GOrca** needs Orca closed. Re-importing replaces GOrca's current profile data.

- **Does GOrca touch my existing Orca installation?**
  GOrca stores its state in a separate profile directory and reads your Orca workspace read-only. Taking over the pairings moves Orca's host identity to GOrca, after sealing a verified rollback snapshot.
- **Do I need to re-pair Orca Mobile or Remote Servers?**
  No. The takeover transfers your host E2EE identity, paired device registry, and saved outgoing server credentials so existing devices reconnect to GOrca automatically.

## Credits & Prior Art

GOrca stands on the shoulders of three projects:

- [**Orca**](https://github.com/stablyai/orca) — the workspace, agent orchestration, local/remote RPC contract, E2EE mobile pairing protocol, and Rust `orca-terminal-host` / `orca-sidecar` foundations that GOrca interoperates with.
- [**Herdr**](https://github.com/herdrdev/herdr-app) — inspiration for workspace layout and agent urgency signaling.
- [**Kero**](https://github.com/egoist/kero) & [**MyGo**](https://github.com/egoist/mygo) — pioneering a fast, zero-Electron Go + `libghostty-vt` native GPU terminal workbench with daemon-backed session persistence.

The Go Gopher character in the GOrca icon is inspired by the original Go Gopher designed by Renée French ([CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)).

## License

Licensed under the [Apache License, Version 2.0](LICENSE). See [NOTICE](NOTICE) for third-party attributions.

