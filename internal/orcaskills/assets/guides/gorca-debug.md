---
name: gorca-debug
description: >-
  Read GOrca's own logs and runtime state to debug GOrca or Orcad, on this
  computer's production or ns dev build or on a paired remote server.
  Read-only.
---

# GOrca debug

`ORCA` stands for the executable you used to run `skills get`; type it in its
place and use it for every command. Every `debug` command only reads: it never
restarts Orcad, changes settings or sends input.

## Pick the target

Decide which GOrca the user means before reading anything, and name it in your answer.

| Target | Flags |
| --- | --- |
| The GOrca that started this terminal | none |
| This computer's packaged (production) GOrca | `--build prod` |
| This computer's `ns dev` build | `--build dev` |
| A saved remote server | `--environment <name or id>` |

`--build` and `--environment` cannot be combined. `ORCA environment list` lists saved
remote servers.

## Commands

```text
ORCA debug status [target] [--json]
ORCA debug logs [target] [--json]
ORCA debug log [target] [--name orcad|orcad.previous|desktop|desktop.previous]
               [--lines N] [--contains TEXT] [--regex RE] [--since 15m|RFC3339]
               [--cursor CURSOR] [--json]
ORCA debug rpc <method> [target] [--params '<json object>'] [--json]
```

- `status`: build, version, uptime, platform, profile folder, Tailscale state and log files.
- `logs`: the log files with their sizes.
- `log`: the newest matching complete lines of one log (default `orcad`, 200 lines,
  at most 2000). The header line ends with `cursor=…`; pass it back as `--cursor` to read
  only lines written since. Orcad writes one JSON object per line; `rpc_error` lines carry
  `method`, `errorCode` and `errorMessage`. `desktop` is the GOrca window's log.
- Lag from a paired computer or phone: `paired_connection` lines mark each connection's
  `open` and `close` (`reason`, `durationMs`, `bytesIn`, `bytesOut`, `source` such as
  `lan` or `tailnet`). `paired_stall` lines report where that connection fell behind, at
  most one line per `kind` every 5 seconds, with `count`, `maxMs`, `totalMs`, `windowMs` and
  `detail` naming the slowest case:
  - `dispatch`: Orcad was busy with one message (`detail` names the RPC method or terminal
    operation and handle); everything the client sent after it, typing included, waited.
  - `rpc_queue`: every RPC slot of the connection was busy, so its messages waited.
  - `rpc`: one RPC took a second or more.
  - `pty_write`: passing typed input to the terminal host was slow.
  - `send_queue`, `write`: replies and terminal output queued behind earlier ones, or the
    network accepted them slowly; `queued` is the backlog when the line was written.
  - `output_credit`: terminal output waited for the client to take in earlier output.
  - `ping`: a heartbeat took a second or more, or failed (`detail` starts with `missed`).
  `process_stall` lines (`kind` `timer_late`) mean the whole computer was too busy to run
  Orcad on time (or had just woken from sleep), so every client lagged at once.
  On the client computer, the `desktop` log has `orcarpc/ws: stall` lines (slow `ping`,
  `call`, `send_queue`, `write`), `orcarpc/ws: connection lost` / `reconnected` lines, and
  `gorca/term: stall kind=input_ack` lines when a keystroke took 300 ms or more to reach
  the terminal.
- `rpc`: one read-only Orcad call. `ORCA debug rpc --help` lists the allowed methods.
  Results have secrets redacted and are cut at 256 KiB.

## Workflow

1. `ORCA debug status` to confirm the target is the build and machine you mean.
2. `ORCA debug log --since 30m --contains error`, then narrow with `--regex` or
   `--contains` on the method or error code you found.
3. To watch a reproduction, take the `cursor` from the last read, ask the user to reproduce,
   then read again with `--cursor`.
   For lag from another computer, read `ORCA debug log --since 30m --regex '(paired|process)_(stall|connection)'`
   on the host and `ORCA debug log --name desktop --since 30m --contains stall` on that computer.
4. Use `rpc` for state the logs do not show, such as `terminal.list` or `agent.list`.

## Errors

- `developer_mode_required`: the target has Developer Mode off. Ask the user to turn it on
  in Settings → Developer on that computer. Do not try another target instead.
- `method_not_found` or `debug_unsupported`: the target runs an older GOrca runtime. Ask the
  user to update its runtime helpers.
- `runtime_unavailable`: that GOrca is not running, or `--build dev` was used while `ns dev`
  is stopped.
- `forbidden`: a paired client may not call that method; phones never may.

Logs and terminal output can hold paths, repository names and command output. Quote only
the lines you need.
