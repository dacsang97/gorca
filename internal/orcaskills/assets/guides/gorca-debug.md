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
- `rpc`: one read-only Orcad call. `ORCA debug rpc --help` lists the allowed methods.
  Results have secrets redacted and are cut at 256 KiB.

## Workflow

1. `ORCA debug status` to confirm the target is the build and machine you mean.
2. `ORCA debug log --since 30m --contains error`, then narrow with `--regex` or
   `--contains` on the method or error code you found.
3. To watch a reproduction, take the `cursor` from the last read, ask the user to reproduce,
   then read again with `--cursor`.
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
