---
name: gorca-debug
description: >-
  Read GOrca's own logs and runtime state to debug GOrca or Orcad: a bug,
  error, crash, hang, failed update, broken pairing or terminal, or anything
  GOrca shows the user. Works against this computer's packaged (production)
  GOrca, its `ns dev` build, or a paired remote server. Read-only. Use when
  the user asks to debug, investigate or check logs of GOrca, Orcad, a
  runtime, a GOrca remote server, or invokes /gorca-debug.
---

# GOrca Debug

This discovery stub loads the version-matched guide from the GOrca CLI used for this session.

## Resolve the CLI for this session

Choose the executable once and reuse it for every later command:

- If the `ORCA_CLI_COMMAND` environment variable is set, use its value. GOrca exports it
  in the terminals and agent sessions it starts.
- Otherwise, use `orca`.

Below, `ORCA` is a placeholder for the executable you resolved. Substitute it before
running anything; do not create a shell variable or run `ORCA` literally.

If the selected executable cannot run, report its exact error and stop. Do not fall through
to another executable, which could silently read a different GOrca build.

## Load the version-matched guide before debugging

```text
ORCA skills get gorca-debug
```

That prints the guide for the exact binary that will run your next commands. If
`skills get` reports an unknown topic, explain that updating GOrca adds the debug guide, and
do not guess commands.
