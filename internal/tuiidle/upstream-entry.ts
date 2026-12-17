// Adapter for stablyai/orca, MIT, pinned at 37c811a2175df2c19589a8086fbd7bb2012c929b.
// The generator stages this beside upstream's src tree and includes upstream's full license.
import { findMissingCommandLine } from './src/main/runtime/agent-state-rules/agent-turn-idle-verdict'
import { evaluateAgentStateRules } from './src/main/runtime/agent-state-rules/agent-state-rules-engine'
import type { RuntimePtyWorktreeRecord } from './src/main/runtime/terminal/records/runtime-terminal-state-records'
import { hasAntigravityUnexpectedComposerText } from './src/main/runtime/terminal/wait/launch-unexpected-composer-text'
import type { RuledScreen } from './src/main/runtime/terminal/wait/screen-input-veto'
import { TUI_IDLE_QUIESCENCE_MS } from './src/main/runtime/terminal/wait/terminal-idle-policy'
import {
  detectExplicitIdleStatusFromTitle,
  detectTuiIdleBlockedReason,
  isKnownReadyPromptBody,
  isQuietReadyScreenBody
} from './src/main/runtime/terminal/wait/terminal-wait-detection'
import { evaluateTuiIdle, type FirstPartyAgentStatus } from './src/main/runtime/terminal/wait/tui-idle-evidence'
import { ptyTuiIdleEvidence } from './src/main/runtime/terminal/wait/tui-idle-evidence-source'
import type { TuiIdleHookTurn } from './src/main/runtime/terminal/wait/tui-idle-hook-lane'
import type { TuiAgent } from './src/shared/agent-launch/catalog/tui-agent'
import { isTuiAgent } from './src/shared/agent-launch/catalog/tui-agent-config'
import type { AgentStatus } from './src/shared/agent-status/title/agent-title-core'
import { detectAgentStatusFromTitle } from './src/shared/agent-status/title/agent-title-status'
import { hermesNativeTitleStatus } from './src/shared/agent-status/title/providers/hermes-terminal-title'
import { jcodePaneTitleStatus } from './src/shared/agent-status/title/providers/jcode-terminal-title'
import { programStatusActivity } from './src/shared/program-status/activity'
import type { ProgramStatusRecord } from './src/shared/program-status/records'
import { readTerminalComposerTypedText, type TerminalCursorContext } from './src/shared/terminal/input/terminal-composer-draft'

interface Input {
  agent?: string
  lines?: string[]
  title?: string
  text?: string
  outputAgeMS?: number
  titleAgeMS?: number
  painted?: boolean
  shellForeground?: boolean
  alternateScreen?: boolean
  launchReadiness?: boolean
  statusRetired?: boolean
  hook?: {
    state: TuiIdleHookTurn['state']
    blockedReason?: TuiIdleHookTurn['blockedReason']
    backgroundHold?: boolean
    taskWakeupPending?: boolean
    finalFrameDelayMS?: number
  }
  osc?: {
    state: string
    ageMS: number
    boundary?: boolean
    programAtRest?: boolean
    signInAgeMS?: number
  }
  commands?: string[]
  cursor?: TerminalCursorContext
}

function observedAt(now: number, age: number | undefined): number | null {
  return age !== undefined && age >= 0 ? now - age : null
}

function readFirstPartyStatus(now: number, osc: Input['osc']): FirstPartyAgentStatus {
  if (!osc) return null
  const updatedAt = observedAt(now, osc.ageMS)
  if (updatedAt === null) return null
  const { state } = osc
  if (state !== 'working' && state !== 'done' && state !== 'blocked' && state !== 'waiting') {
    return null
  }
  return {
    state,
    updatedAt,
    sessionBoundary: osc.boundary,
    programAtRest: osc.programAtRest,
    programSignInRequiredSince: observedAt(now, osc.signInAgeMS) ?? undefined
  }
}

function readHookTurn(now: number, hook: Input['hook']): TuiIdleHookTurn | null {
  if (!hook) return null
  return {
    state: hook.state,
    blockedReason: hook.blockedReason ?? null,
    backgroundHold: hook.backgroundHold ? true : undefined,
    taskWakeupPending: hook.taskWakeupPending ? true : undefined,
    finalFrameAt: hook.finalFrameDelayMS && hook.finalFrameDelayMS > 0
      ? now + hook.finalFrameDelayMS
      : undefined
  }
}

interface Observation {
  now: number
  agent: TuiAgent | null
  title: string
  lines: string[] | null
  text: () => string
  cursor: TerminalCursorContext | null
  lastAgentStatus: AgentStatus | null
  lastOutputAt: number | null
}

function cursorAround(context: TerminalCursorContext | null, radius: number | undefined) {
  if (!context || radius === undefined ||
      (context.rows.length <= radius + 1 && context.rowsBelow.length <= radius)) {
    return context
  }
  return {
    ...context,
    rows: context.rows.slice(-radius - 1),
    typedRows: context.typedRows.slice(-radius - 1),
    promptGlyphBoldRows: context.promptGlyphBoldRows.slice(-radius - 1),
    rowsWrapped: context.rowsWrapped?.slice(-radius - 1),
    rowsBelow: context.rowsBelow.slice(0, radius),
    typedRowsBelow: context.typedRowsBelow.slice(0, radius),
    rowsBelowWrapped: context.rowsBelowWrapped?.slice(0, radius),
    rowsBelowCustomForeground: context.rowsBelowCustomForeground?.slice(0, radius)
  }
}

function observation(input: Input): Observation {
  const now = Date.now()
  const agent = isTuiAgent(input.agent) ? input.agent : null
  const title = input.title ?? ''
  const lines = input.lines ?? null
  let tail = input.text ?? null
  const text = () => (tail ??= lines?.join('\n') ?? '')
  const cursor = input.cursor ?? null
  const osc = input.osc
  const programActivity = osc && observedAt(now, osc.ageMS) !== null
    ? programStatusActivity({ state: osc.state } as ProgramStatusRecord)
    : null
  const lastAgentStatus = programActivity ?? hermesNativeTitleStatus(title, agent) ??
    jcodePaneTitleStatus(title, agent) ?? detectAgentStatusFromTitle(title)
  const lastOutputAt = observedAt(now, input.outputAgeMS)
  return { now, agent, title, lines, text, cursor, lastAgentStatus, lastOutputAt }
}

export function evaluate(input: Input) {
  const { now, agent, title, lines, text, cursor, lastAgentStatus, lastOutputAt } = observation(input)
  const firstParty = readFirstPartyStatus(now, input.osc)
  const lastOscTitleEpochMs = observedAt(now, input.titleAgeMS)
  const screen: RuledScreen | null = lines?.length
    ? { lines, alternateScreen: input.alternateScreen ?? (cursor?.activeBuffer === 'alternate') }
    : null
  const painted = input.painted === true
  // Native already combined command start, agent paint, title retirement and shell ownership.
  // Present that snapshot through the pieces of RuntimePtyWorktreeRecord read by the real source.
  const pty = {
    ptyId: 'native',
    lastOscTitle: title || null,
    lastOscTitleAt: lastOscTitleEpochMs,
    lastOscTitleEpochMs,
    lastAgentStatus,
    lastOutputAt,
    lastAgentStatusWorkingStartedAtEpochMs: firstParty?.state === 'working' ? firstParty.updatedAt : null,
    commandPaint: {
      hasPainted: () => painted,
      hasAgentComposer: () => painted,
      isBetweenCommands: () => input.shellForeground === true,
      isCurrentStatus: () => input.statusRetired !== true,
      isCurrentReport: () => true,
      isRetired: () => false
    }
  } as RuntimePtyWorktreeRecord
  const evidence = ptyTuiIdleEvidence({
    quiescenceMs: TUI_IDLE_QUIESCENCE_MS,
    getAdoptedPtyIdleStatus: () => title ? detectExplicitIdleStatusFromTitle(title) : null,
    getPaneAgent: () => agent,
    getFirstPartyAgentStatus: () => firstParty,
    getHookTurn: () => readHookTurn(now, input.hook),
    readScreenLines: () => lines,
    readRuledScreen: () => screen,
    readCaughtUpRuledScreen: () => screen,
    readCursorLineContext: (_ptyId, radius) => cursorAround(cursor, radius),
    hasUnexpectedLaunchComposerText: (_ptyId, readScreen) => {
      if (input.hook?.state === 'permission' || firstParty?.state === 'blocked' || firstParty?.state === 'waiting') {
        return false
      }
      if (agent === 'antigravity') {
        const screenLines = readScreen?.() ?? screen?.lines
        return !!screenLines && hasAntigravityUnexpectedComposerText(screenLines)
      }
      return !!readTerminalComposerTypedText(cursor)
    }
  }, pty, text)
  return evaluateTuiIdle({ ...evidence, launchReadiness: input.launchReadiness })
}

function rawRule(view: Observation) {
  return evaluateAgentStateRules(view.agent, {
    readScreenLines: () => view.lines,
    readText: () => view.text().toLowerCase(),
    readTitleStatus: () => view.lastAgentStatus,
    hasOutputClock: view.lastOutputAt !== null
  })
}

export function rule(input: Input) {
  return rawRule(observation(input))
}

export function inspect(input: Input) {
  const view = observation(input)
  const { agent, title, lines, cursor, lastOutputAt } = view
  const text = view.text()
  const readScreen = () => lines
  return {
    rule: rawRule(view),
    blocker: detectTuiIdleBlockedReason(text, agent, lines),
    explicitIdle: !!title && detectExplicitIdleStatusFromTitle(title) === 'idle',
    ready: isKnownReadyPromptBody(text, agent, readScreen, lastOutputAt !== null, (radius) => cursorAround(cursor, radius)),
    quietReady: isQuietReadyScreenBody(text, agent, readScreen)
  }
}

export function missing(input: Input) {
  return findMissingCommandLine(input.lines ?? [], input.commands ?? [])
}
