// @gorca-managed-extension v1
// GOrca managed terminal status & conversation title extension (`__GORCA_PROVIDER__`).
// Self-contained; no-ops outside a scoped GOrca terminal pane.

const PROTOCOL_VERSION = 1
const PROVIDER = '__GORCA_PROVIDER__'
const IS_OMP = __GORCA_IS_OMP__
const OWNED_ENV = '__GORCA_OWNED_ENV__'
const AUTH_HEADER = 'X-Gorca-Hook-Auth'
const POST_TIMEOUT_MS = 1000
const MAX_TITLE_BYTES = 512
const MAX_CHILD_ID_BYTES = 128
const MAX_CHILD_LABEL_CHARS = 160
const FOREGROUND_OWNER_KEY = Symbol.for('gorca.agentHooks.__GORCA_PROVIDER__ForegroundOwner')
// The daemon caps replies at 8000 characters and tool previews at 160 after normalizing.
const MAX_REPLY_CHARS = 8000
const MAX_TOOL_INPUT_CHARS = 1024
// Per-tool preview arguments, stamped from the daemon's table so both sides agree.
const TOOL_INPUT_KEYS: Record<string, string[]> = __GORCA_TOOL_INPUT_KEYS__

function isProcessAlive(rawPid: string | undefined): boolean {
  const pid = Number(rawPid)
  if (!Number.isSafeInteger(pid) || pid < 1 || pid > 0x7fffffff) return false
  if (typeof process.kill !== 'function') return true
  try {
    process.kill(pid, 0)
    return true
  } catch (err: unknown) {
    return (err as { code?: string } | null)?.code !== 'ESRCH'
  }
}

function boundTitleSource(raw: unknown): string {
  if (typeof raw !== 'string') return ''
  const trimmed = raw.trim()
  if (!trimmed) return ''
  return Buffer.from(trimmed, 'utf8').subarray(0, MAX_TITLE_BYTES).toString('utf8')
}

// Preview only assistant text; reasoning and tool parts are not the reply.
function extractAssistantText(message: unknown): string {
  if (!message || typeof message !== 'object') return ''
  const content = (message as { content?: unknown }).content
  if (typeof content === 'string') return content
  if (!Array.isArray(content)) return ''
  let out = ''
  for (const part of content) {
    if (part && typeof part === 'object' && (part as { type?: unknown }).type === 'text') {
      const text = (part as { text?: unknown }).text
      if (typeof text === 'string') out += text
    }
  }
  return out
}

function boundReply(raw: string): string {
  const trimmed = raw.trim()
  return trimmed.length > MAX_REPLY_CHARS ? trimmed.slice(0, MAX_REPLY_CHARS) : trimmed
}

function referencesCredentialPath(value: string): boolean {
  const path = value.replace(/\\/g, '/')
  return (
    /(?:^|[^a-z0-9_.-]|\$(?:[a-z_][a-z0-9_]*|[0-9]))\.(?:ssh|ssh-mcp)(?=$|[^a-z0-9_.-])/i.test(path) ||
    /\.mcp-secrets\.env(?=$|[^a-z0-9_.-])/i.test(path) ||
    /(?:^|[^a-z0-9_.-]|\$(?:[a-z_][a-z0-9_]*|[0-9]))\.omp-backups-archive\/omp-bak-keyfile(?=$|[^a-z0-9_.-])/i.test(path)
  )
}

function childLabelPreview(raw: unknown): string {
  if (typeof raw !== 'string' || referencesCredentialPath(raw)) return ''
  return raw.trim().replace(/[\r\n\u2028\u2029]+/g, ' ').slice(0, MAX_CHILD_LABEL_CHARS).trimEnd().replace(/[\ud800-\udbff]$/, '')
}

// Input that names a credential path, or is too large or odd to inspect, previews as nothing.
function isRedactedToolInput(input: unknown): boolean {
  let nodes = 4096
  let chars = 262144
  const ancestors = new Set<object>()
  function visit(value: unknown, depth: number): boolean {
    if (--nodes < 0 || depth > 64) return true
    if (typeof value === 'string') {
      chars -= value.length
      return chars < 0 || referencesCredentialPath(value)
    }
    if (value === null || typeof value !== 'object') return false
    if (ancestors.has(value)) return true
    ancestors.add(value)
    for (const key of Object.keys(value)) {
      chars -= key.length
      if (chars < 0 || referencesCredentialPath(key)) return true
      if (visit((value as Record<string, unknown>)[key], depth + 1)) return true
    }
    ancestors.delete(value)
    return false
  }
  try {
    return visit(input, 0)
  } catch {
    return true
  }
}

function toolInputPreview(toolName: string, input: unknown): string {
  if (isRedactedToolInput(input)) return ''
  let preview = ''
  if (typeof input === 'string') {
    preview = input
  } else if (input && typeof input === 'object' && toolName) {
    for (const key of TOOL_INPUT_KEYS[toolName] ?? []) {
      const value = (input as Record<string, unknown>)[key]
      if (typeof value === 'string' && value.trim().length > 0) {
        preview = value
        break
      }
    }
  }
  return preview.trim().slice(0, MAX_TOOL_INPUT_CHARS)
}

function readVerifiedDiscovery(discoveryPath: string): { url: string; runtimeId: string } | null {
  try {
    const fs = require('fs') as typeof import('fs')
    const path = require('path') as typeof import('path')
    if (!path.isAbsolute(discoveryPath)) return null
    const parentStat = fs.lstatSync(path.dirname(discoveryPath))
    if (parentStat.isSymbolicLink() || !parentStat.isDirectory()) return null
    const fileStat = fs.lstatSync(discoveryPath)
    if (fileStat.isSymbolicLink() || !fileStat.isFile() || fileStat.size > 8192) return null
    if (process.platform !== 'win32') {
      const uid = typeof process.getuid === 'function' ? process.getuid() : -1
      if (uid >= 0 && (parentStat.uid !== uid || fileStat.uid !== uid)) return null
      if ((parentStat.mode & 0o077) !== 0 || (fileStat.mode & 0o077) !== 0) return null
    }
    const parsed = JSON.parse(fs.readFileSync(discoveryPath, 'utf8')) as {
      version?: unknown
      url?: unknown
      runtimeId?: unknown
      pid?: unknown
    }
    if (parsed?.version !== PROTOCOL_VERSION || typeof parsed.url !== 'string') return null
    if (!/^http:\/\/127\.0\.0\.1:\d{1,5}\/v1\/hook$/.test(parsed.url)) return null
    if (typeof parsed.pid !== 'number' || !isProcessAlive(String(parsed.pid))) return null
    return {
      url: parsed.url,
      runtimeId: typeof parsed.runtimeId === 'string' ? parsed.runtimeId : ''
    }
  } catch {
    return null
  }
}

type SessionManager = Record<string, unknown>

function readSessionId(manager: SessionManager): string {
  const rawId = typeof manager.getSessionId === 'function' ? manager.getSessionId() : ''
  return typeof rawId === 'string' ? rawId : ''
}

type SessionProvenance = {
  manager: SessionManager
  sessionId: string
  parentSession: string
  sessionFile: string
}

function readSessionProvenance(ctx: unknown): SessionProvenance | null {
  const manager = (ctx as { sessionManager?: SessionManager } | null)?.sessionManager
  if (!manager || typeof manager !== 'object') return null
  const getHeader = manager.getHeader
  const header = typeof getHeader === 'function' ? (getHeader.call(manager) as Record<string, unknown> | null) : null
  const parent = typeof header?.parentSession === 'string' ? header.parentSession : ''
  const file = typeof manager.getSessionFile === 'function' ? manager.getSessionFile() : ''
  return {
    manager,
    sessionId: readSessionId(manager),
    sessionFile: typeof file === 'string' ? file : '',
    parentSession: parent
  }
}

type ChildEventBus = {
  on?: (event: string, handler: (event: unknown) => void) => unknown
}

type ChildUpdate = {
  childId: string
  childState: 'working' | 'done'
  childLabel: string
}

type ChildRoster = {
  manager: SessionManager
  active: Map<string, string>
  close: () => void
}

type ForegroundRecord = {
  manager: SessionManager | null
  sessionId: string
  sessionFile: string
  parkedChildren?: Map<string, Map<string, string>>
  epoch: number
  seq: number
  runGen: number
  turnInFlight: boolean
  lastReply: string
  // Replacement Pi registrations still send on the same foreground pane.
  chain: Promise<void>
  childRoster?: ChildRoster
}

function getOwnerMap(): Map<string, ForegroundRecord> {
  const g = globalThis as Record<symbol, unknown>
  let map = g[FOREGROUND_OWNER_KEY]
  if (!(map instanceof Map)) {
    map = new Map<string, ForegroundRecord>()
    g[FOREGROUND_OWNER_KEY] = map
  }
  return map as Map<string, ForegroundRecord>
}

export default function gorcaAgentStatusExtension(pi: {
  on?: (event: string, handler: (event: Record<string, unknown>, ctx: unknown) => void) => void
  events?: ChildEventBus
  pi?: {
    AgentRegistry?: {
      global?: () => {
        get?: (id: string) => { session?: { isStreaming?: boolean; hasPendingAsyncWork?: () => boolean } } | undefined
      }
    }
  }
}): void {
  const auth = process.env.GORCA_AGENT_HOOK_AUTH || ''
  const discoveryPath = process.env.GORCA_AGENT_HOOK_DISCOVERY || ''
  if (!auth || !discoveryPath || typeof pi?.on !== 'function') return

  const prevPid = process.env[OWNED_ENV]
  const selfPid = String(process.pid)
  if (prevPid && prevPid !== selfPid && isProcessAlive(prevPid)) return
  process.env[OWNED_ENV] = selfPid

  const owners = getOwnerMap()
  let revoked = false
  let suspended = false
  let attachedRoster: ChildRoster | undefined

  function publish(
    owner: ForegroundRecord,
    kind: string,
    extra: { titleSource?: string; toolName?: string; toolInput?: string; lastAssistantMessage?: string; interrupted?: boolean; child?: ChildUpdate } = {}
  ): void {
    const capturedSessionId = owner.sessionId
    const seq = extra.child ? undefined : ++owner.seq
    const runGen = extra.child ? undefined : owner.runGen
    const piSessionEpoch = owner.epoch
    owner.chain = owner.chain
      .then(async () => {
        if (revoked) return
        const disc = readVerifiedDiscovery(discoveryPath)
        if (!disc) return
        const controller = typeof AbortController !== 'undefined' ? new AbortController() : null
        const timer = setTimeout(() => controller?.abort(), POST_TIMEOUT_MS)
        if (typeof (timer as { unref?: () => void }).unref === 'function') {
          ;(timer as { unref: () => void }).unref()
        }
        try {
          const res = await fetch(disc.url, {
            method: 'POST',
            headers: {
              'Content-Type': 'application/json',
              [AUTH_HEADER]: auth
            },
            body: JSON.stringify({
              version: PROTOCOL_VERSION,
              provider: PROVIDER,
              kind,
              sessionId: capturedSessionId,
              seq,
              runGen,
              piSessionEpoch,
              targetRuntimeId: disc.runtimeId,
              agentPid: process.pid,
              ...extra.child,
              ...(extra.titleSource ? { titleSource: extra.titleSource } : {}),
              ...(extra.toolName ? { toolName: extra.toolName } : {}),
              ...(extra.toolInput ? { toolInput: extra.toolInput } : {}),
              ...(extra.lastAssistantMessage ? { lastAssistantMessage: extra.lastAssistantMessage } : {}),
              ...(extra.interrupted ? { interrupted: true } : {})
            }),
            ...(controller ? { signal: controller.signal } : {})
          })
          if (res.status === 401) {
            revoked = true
          }
        } catch {
          // Never disrupt terminal use when receiver is down or unreachable.
        } finally {
          clearTimeout(timer)
        }
      })
      .catch(() => {})
  }

  function attachChildRoster(owner: ForegroundRecord, prov: SessionProvenance | null, eventName: string, reload: boolean): void {
    const bus = pi.events
    if (typeof bus?.on !== 'function' || !prov?.sessionId || prov.sessionId !== owner.sessionId) return
    if (owner.childRoster === attachedRoster && attachedRoster?.manager === prov.manager) return
    const startsSession = eventName === 'session_start' || eventName === 'session_switch' || eventName === 'session_branch'
    if (!startsSession && (owner.childRoster || (eventName !== 'before_agent_start' && eventName !== 'agent_start'))) return
    if (reload && !owner.childRoster) return

    // Only an accepted root lifecycle callback may bind a bus. Custom bus events have no
    // ExtensionContext and cannot prove a pane owner, even if they arrive before session_start.
    const active = owner.childRoster?.active ?? new Map<string, string>()
    owner.childRoster?.close()
    const manager = prov.manager
    const roster: ChildRoster = {
      manager,
      active,
      close() {
        if (owner.childRoster === roster) owner.childRoster = undefined
        for (const unsubscribe of subscriptions) {
          if (typeof unsubscribe === 'function') unsubscribe()
        }
      }
    }
    attachedRoster = owner.childRoster = roster

    function onChildEvent(event: unknown, forcedStatus?: 'started' | 'completed' | 'exited'): void {
      if (revoked || suspended || owner.childRoster !== roster || !event || typeof event !== 'object') return
      if (readSessionId(manager) !== owner.sessionId) return
      const record = event as Record<string, unknown>
      const rawId = forcedStatus !== 'exited' && typeof record.id === 'string' && record.id ? record.id : record.runId
      if (typeof rawId !== 'string' || !rawId.trim() || Buffer.byteLength(rawId) > MAX_CHILD_ID_BYTES) return
      const status = forcedStatus ?? record.status
      if (status === 'started') {
        // Workflow containers are not agents; their individual runs have their own IDs.
        if (record.mode === 'workflow' || active.has(rawId)) return
        const childLabel = childLabelPreview(record.description) || childLabelPreview(record.workflowKey) || childLabelPreview(record.agent) || childLabelPreview(rawId)
        active.set(rawId, childLabel)
        publish(owner, 'child_update', { child: { childId: rawId, childState: 'working', childLabel } })
      } else if (status === 'completed' || status === 'failed' || status === 'aborted' || status === 'exited') {
        const childLabel = active.get(rawId)
        if (childLabel === undefined) return
        active.delete(rawId)
        publish(owner, 'child_update', { child: { childId: rawId, childState: 'done', childLabel } })
      }
    }

    const subscriptions = [
      bus.on('task:subagent:lifecycle', onChildEvent),
      bus.on('subagent:async-started', (event) => onChildEvent(event, 'started')),
      bus.on('subagent:async-complete', (event) => onChildEvent(event, 'completed')),
      bus.on('subagent:process-terminal', (event) => onChildEvent(event, 'exited'))
    ]
  }

  function parkPiChildren(owner: ForegroundRecord): void {
    const roster = owner.childRoster
    if (IS_OMP || !roster || !owner.sessionFile || roster.active.size === 0) return
    const parked = (owner.parkedChildren ??= new Map())
    // One foreground process can visit many sessions; retain the most recent rosters.
    parked.delete(owner.sessionFile)
    if (parked.size >= 32) {
      const oldest = parked.keys().next().value
      if (oldest !== undefined) parked.delete(oldest)
    }
    parked.set(owner.sessionFile, roster.active)
  }

  function republishChildren(owner: ForegroundRecord, restoreParked: boolean): void {
    const active = owner.childRoster?.active
    if (!active) return
    if (restoreParked) {
      const parked = owner.parkedChildren?.get(owner.sessionFile)
      if (parked) {
        owner.parkedChildren?.delete(owner.sessionFile)
        for (const [id, label] of parked) active.set(id, label)
      }
    }
    for (const [childId, childLabel] of active) {
      publish(owner, 'child_update', { child: { childId, childState: 'working', childLabel } })
    }
  }

  function pruneFinishedOmpChildren(owner: ForegroundRecord, ctx: unknown): void {
    const active = owner.childRoster?.active
    if (!active?.size) return
    const live = new Set<string>()
    try {
      const running = (ctx as { getAsyncJobSnapshot?: () => { running?: unknown } } | null)?.getAsyncJobSnapshot?.()?.running
      if (!Array.isArray(running)) return
      for (const job of running) {
        if (job?.type !== 'task') continue
        // Older OMP omits agent IDs. A partial snapshot cannot prove a task ended.
        if (typeof job.agentId !== 'string' || !job.agentId) return
        live.add(job.agentId)
      }
      const registry = pi.pi?.AgentRegistry?.global?.()
      if (typeof registry?.get !== 'function') return
      for (const id of active.keys()) {
        if (live.has(id)) continue
        const child = registry.get(id)?.session
        if (child?.isStreaming === true || child?.hasPendingAsyncWork?.() === true) live.add(id)
      }
    } catch {
      return
    }
    for (const [childId, childLabel] of active) {
      if (live.has(childId)) continue
      active.delete(childId)
      publish(owner, 'child_update', { child: { childId, childState: 'done', childLabel } })
    }
  }

  function transitionSession(owner: ForegroundRecord, nextSessionId: string, keepOmpChildren = false): void {
    if (!keepOmpChildren) {
      parkPiChildren(owner)
      owner.childRoster?.close()
    }
    if (owner.turnInFlight) {
      owner.turnInFlight = false
      publish(owner, 'turn_end')
    }
    owner.sessionFile = ''
    owner.epoch += 1
    owner.sessionId = nextSessionId || `${PROVIDER}-${selfPid}-${owner.epoch}`
    owner.seq = 0
    owner.runGen = 0
    owner.turnInFlight = false
    owner.lastReply = ''
  }

  function resolveForeground(
    ctx: unknown,
    eventName: string,
    event: Record<string, unknown> | null
  ): ForegroundRecord | null {
    if (revoked || suspended) return null
    if ((ctx as { agentKind?: unknown } | null)?.agentKind === 'sub') return null
    const prov = readSessionProvenance(ctx)
    if (prov?.parentSession) return null

    let owner = owners.get(auth)
    if (!owner) {
      owner = {
        manager: prov?.manager ?? null,
        sessionId: prov?.sessionId || `${PROVIDER}-${selfPid}`,
        sessionFile: prov?.sessionFile ?? '',
        epoch: 1,
        seq: 0,
        runGen: 0,
        turnInFlight: false,
        lastReply: '',
        chain: Promise.resolve()
      }
      owners.set(auth, owner)
    } else if (IS_OMP) {
      // OMP foreground SessionManager survives /new, /resume, and switches; task children own distinct instances.
      if (prov && owner.manager !== null && prov.manager !== owner.manager) {
        return null
      }
      if (prov && owner.manager === null) {
        owner.manager = prov.manager
      }
      const keepChildren = event?.reason === 'resume' || event?.reason === 'fork'
      const resetsChildren = !keepChildren && (eventName === 'session_switch' || eventName === 'session_branch')
      if (prov?.sessionId && (prov.sessionId !== owner.sessionId || resetsChildren)) {
        transitionSession(owner, prov.sessionId, keepChildren)
      }
    } else {
      // Pi replaces its lead SessionManager only on explicit /new, /resume, or /fork session_start.
      const reason = typeof event?.reason === 'string' ? event.reason : ''
      const isExplicitSwitch =
        eventName === 'session_start' && (reason === 'new' || reason === 'resume' || reason === 'fork')
      const replacement = prov && (prov.sessionId !== owner.sessionId || (isExplicitSwitch &&
        (reason !== 'resume' || Boolean(owner.sessionFile && prov.sessionFile && owner.sessionFile !== prov.sessionFile))))
      if (prov && owner.manager !== null && prov.manager !== owner.manager) {
        if (!isExplicitSwitch && (!prov.sessionId || prov.sessionId !== owner.sessionId)) {
          return null
        }
        if (replacement) transitionSession(owner, prov.sessionId)
        owner.manager = prov.manager
      } else if (prov?.sessionId && replacement) {
        if (isExplicitSwitch) {
          transitionSession(owner, prov.sessionId)
        } else if (owner.sessionId.startsWith(`${PROVIDER}-`)) {
          transitionSession(owner, prov.sessionId)
        } else {
          return null
        }
      }
    }
    if (prov?.sessionFile) owner.sessionFile = prov.sessionFile
    attachChildRoster(owner, prov, eventName, event?.reason === 'reload')
    return owner
  }

  pi.on('session_start', (event, ctx) => {
    const owner = resolveForeground(ctx, 'session_start', event)
    if (!owner || event?.reason === 'reload') return
    publish(owner, 'session_start')
    republishChildren(owner, !IS_OMP && event?.reason === 'resume')
  })

  if (IS_OMP) {
    for (const switchEv of ['session_switch', 'session_branch']) {
      pi.on(switchEv, (event, ctx) => {
        const owner = resolveForeground(ctx, switchEv, event)
        if (!owner) return
        const keepChildren = event?.reason === 'resume' || event?.reason === 'fork'
        if (!keepChildren) owner.childRoster?.active.clear()
        if (owner.turnInFlight) {
          owner.turnInFlight = false
          publish(owner, 'turn_end')
        }
        publish(owner, 'session_start')
        if (keepChildren) {
          pruneFinishedOmpChildren(owner, ctx)
          republishChildren(owner, false)
        }
      })
    }
  }

  pi.on('before_agent_start', (event, ctx) => {
    const owner = resolveForeground(ctx, 'before_agent_start', event)
    if (!owner) return
    owner.runGen += 1
    owner.turnInFlight = true
    owner.lastReply = ''
    publish(owner, 'prompt_start', { titleSource: boundTitleSource(event?.prompt) })
  })

  pi.on('agent_start', (event, ctx) => {
    const owner = resolveForeground(ctx, 'agent_start', event)
    if (!owner) return
    if (!owner.turnInFlight) {
      owner.runGen += 1
      owner.turnInFlight = true
      owner.lastReply = ''
    }
    publish(owner, 'working')
  })

  for (const toolEvent of ['tool_call', 'tool_execution_start']) {
    pi.on(toolEvent, (event, ctx) => {
      const owner = resolveForeground(ctx, toolEvent, event)
      if (!owner || !owner.turnInFlight) return
      const toolName = typeof event?.toolName === 'string' ? event.toolName.slice(0, 64) : ''
      const blocked = IS_OMP ? toolName === 'ask' : toolName === 'ask' || toolName === 'confirm'
      // Orca reads tool_call's `input` and tool_execution_start's `args`.
      const toolInput = toolInputPreview(toolName, toolEvent === 'tool_call' ? event?.input : event?.args)
      publish(owner, blocked ? 'blocked' : 'working', { toolName, toolInput })
    })
  }

  pi.on('tool_execution_end', (event, ctx) => {
    const owner = resolveForeground(ctx, 'tool_execution_end', event)
    if (!owner || !owner.turnInFlight) return
    publish(owner, 'working')
  })

  if (IS_OMP) {
    pi.on('tool_approval_requested', (event, ctx) => {
      const owner = resolveForeground(ctx, 'tool_approval_requested', event)
      if (!owner) return
      const toolName = typeof event?.toolName === 'string' ? event.toolName.slice(0, 64) : ''
      // An approval previews its reason, as Orca's pi-family tool fields do.
      const toolInput = typeof event?.reason === 'string' ? event.reason.trim().slice(0, MAX_TOOL_INPUT_CHARS) : ''
      publish(owner, 'blocked', { toolName, toolInput })
    })
    pi.on('tool_approval_resolved', (event, ctx) => {
      const owner = resolveForeground(ctx, 'tool_approval_resolved', event)
      if (!owner) return
      publish(owner, owner.turnInFlight ? 'working' : 'turn_end')
    })
    pi.on('plan_review_requested', (event, ctx) => {
      const owner = resolveForeground(ctx, 'plan_review_requested', event)
      if (!owner) return
      publish(owner, 'blocked', { toolName: 'plan_review' })
    })
    pi.on('plan_review_resolved', (event, ctx) => {
      const owner = resolveForeground(ctx, 'plan_review_resolved', event)
      if (!owner) return
      publish(owner, owner.turnInFlight ? 'working' : 'turn_end')
    })
  }

  // message_end finalizes each assistant message; the last one before agent_end is the reply.
  pi.on('message_end', (event, ctx) => {
    const message = (event as { message?: { role?: unknown } } | null)?.message
    if (message?.role !== 'assistant') return
    const owner = resolveForeground(ctx, 'message_end', event)
    if (!owner) return
    const text = boundReply(extractAssistantText(message))
    if (text) owner.lastReply = text
  })

  pi.on('agent_end', (event, ctx) => {
    if (event?.willContinue === true) return
    const owner = resolveForeground(ctx, 'agent_end', event)
    if (!owner) return
    if (IS_OMP) pruneFinishedOmpChildren(owner, ctx)
    owner.turnInFlight = false
    const lastAssistantMessage = owner.lastReply
    owner.lastReply = ''
    let reply: { stopReason?: unknown; errorMessage?: unknown } | undefined
    for (const message of Array.isArray(event?.messages) ? event.messages : []) {
      if (message?.role === 'assistant') reply = message
    }
    const interrupted = reply?.stopReason === 'aborted' ||
      (reply?.stopReason === 'error' && /aborted/i.test(String(reply?.errorMessage ?? '')))
    publish(owner, 'turn_end', { lastAssistantMessage, interrupted })
  })

  pi.on('session_shutdown', (event, ctx) => {
    const owner = resolveForeground(ctx, 'session_shutdown', event)
    if (!owner) return
    // Reload and resume of the current file replace the registration, not the run.
    if (!IS_OMP && (event?.reason === 'reload' ||
      (event?.reason === 'resume' && owner.sessionFile && event.targetSessionFile === owner.sessionFile))) {
      suspended = true
      return
    }
    if (event?.reason !== 'quit') parkPiChildren(owner)
    if (owner.childRoster === attachedRoster) attachedRoster?.close()
    owner.turnInFlight = false
    publish(owner, 'session_end')
    if (!IS_OMP) suspended = true
  })
}
