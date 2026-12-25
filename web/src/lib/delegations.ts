import type { AgentStreamState, ChatMessage, ChatSegment } from '@/types'

type ToolCallSegment = Extract<ChatSegment, { type: 'tool_call' }>

export type DelegationStatus = 'running' | 'done' | 'failed' | 'cancelled'

/** One delegation made by the session's leader, as shown by the agent dock and history. */
export interface DelegationEntry {
  /** Stable identity: the dispatch when known, else the tool call. Matches `data-delegation-key` on the card. */
  key: string
  callId: string
  dispatchId?: string
  agentInstanceId?: string
  requestId?: string
  messageId: string
  /** Model iteration, or a consecutive delegation group for legacy messages. */
  batchId: string
  finishedAt?: number
  /** Target agent or team, display form. */
  name: string
  /** `name`, plus `#n` when the same target was delegated more than once in the session. */
  label: string
  task: string
  args: string
  status: DelegationStatus
  durationMs?: number
  result?: string
  error?: string
  /** Position in the session (0 = first delegation). */
  order: number
  /** True when the delegation belongs to the latest turn (after the last user message). */
  currentTurn: boolean
}

export const CANCELLED_BY_USER = 'Cancelled by user'

export function isDelegationToolCall(segment: ChatSegment): segment is ToolCallSegment {
  return (
    segment.type === 'tool_call' &&
    (segment.name === 'delegate' || segment.name.startsWith('delegate_') || segment.name === 'request_team_help')
  )
}

function parseArgs(args: string): Record<string, unknown> | null {
  try {
    const parsed = JSON.parse(args)
    return parsed && typeof parsed === 'object' ? (parsed as Record<string, unknown>) : null
  } catch {
    return null
  }
}

/**
 * Target of a delegation, in display form (underscores become spaces). `name`
 * is the tool name, or a target the caller already resolved.
 */
export function delegationTargetName(name: string, args: string): string {
  const parsed = parseArgs(args)
  let raw = ''
  if (name === 'request_team_help') {
    raw = typeof parsed?.team_name === 'string' ? parsed.team_name : 'peer team'
  } else if (name.startsWith('delegate_')) {
    raw = name.substring(9)
  } else if (name !== 'delegate') {
    // Already a display name (callers that resolved the target themselves).
    raw = name
  }
  if (!raw) {
    if (typeof parsed?.target === 'string') raw = parsed.target
    else raw = args.match(/"target"\s*:\s*"([^"]+)"/)?.[1] ?? ''
  }
  return (raw || name || 'agent').replace(/_/g, ' ')
}

/** Task text of a delegation tool call; falls back to the raw arguments. */
export function delegationTask(args: string): string {
  const parsed = parseArgs(args)
  if (parsed) return typeof parsed.task === 'string' ? parsed.task : ''
  return args
}

export function delegationStatus(segment: Pick<ToolCallSegment, 'done' | 'error'>): DelegationStatus {
  if (!segment.done) return 'running'
  if (segment.error === CANCELLED_BY_USER) return 'cancelled'
  if (segment.error) return 'failed'
  return 'done'
}

export function delegationKey(segment: Pick<ToolCallSegment, 'dispatchId' | 'callId'>): string {
  return segment.dispatchId || segment.callId
}

/**
 * Collect every delegation in the loaded transcript, in the order it was made.
 * The current turn is everything after the last user message.
 */
export function collectDelegations(messages: ChatMessage[]): DelegationEntry[] {
  let lastUser = -1
  messages.forEach((message, index) => {
    if (message.role === 'user') lastUser = index
  })

  const entries: DelegationEntry[] = []
  const seen = new Set<string>()
  messages.forEach((message, index) => {
    if (message.role !== 'assistant') return
    let batchId = ''
    for (const segment of message.segments) {
      if (!isDelegationToolCall(segment)) {
        batchId = ''
        continue
      }
      batchId ||= JSON.stringify([message.id, segment.callId])
      const key = delegationKey(segment)
      if (!key || seen.has(key)) continue
      seen.add(key)
      entries.push({
        key,
        callId: segment.callId,
        dispatchId: segment.dispatchId,
        agentInstanceId: segment.agentInstanceId,
        requestId: message.requestId,
        messageId: message.id,
        batchId: segment.iterationId ?? batchId,
        finishedAt: segment.finishedAt ? Date.parse(segment.finishedAt) : undefined,
        name: delegationTargetName(segment.name, segment.args),
        label: '',
        task: delegationTask(segment.args),
        args: segment.args,
        status: delegationStatus(segment),
        durationMs: segment.durationMs,
        result: segment.result,
        error: segment.error,
        order: entries.length,
        currentTurn: index > lastUser,
      })
    }
  })

  const totals = new Map<string, number>()
  for (const entry of entries) totals.set(entry.name, (totals.get(entry.name) ?? 0) + 1)
  const seenNames = new Map<string, number>()
  for (const entry of entries) {
    const n = (seenNames.get(entry.name) ?? 0) + 1
    seenNames.set(entry.name, n)
    entry.label = n > 1 && (totals.get(entry.name) ?? 0) > 1 ? `${entry.name} #${n}` : entry.name
  }
  return entries
}

const STATUS_RANK: Record<DelegationStatus, number> = { running: 0, failed: 1, cancelled: 2, done: 3 }

/**
 * Running first in the order they started (stable while timers tick), then
 * failed, then cancelled, then finished — newest first within those groups.
 */
export function sortDelegations<T extends DelegationEntry>(entries: T[]): T[] {
  return [...entries].sort((a, b) => {
    const rank = STATUS_RANK[a.status] - STATUS_RANK[b.status]
    if (rank !== 0) return rank
    return a.status === 'running' ? a.order - b.order : b.order - a.order
  })
}

/** Live stream of a delegation, matched the same way `useAgentStream` matches it. */
export function findDelegationStream(
  entry: Pick<DelegationEntry, 'dispatchId' | 'agentInstanceId' | 'requestId'>,
  streams: Record<string, AgentStreamState> | undefined,
): AgentStreamState | undefined {
  if (!streams) return undefined
  const all = Object.values(streams)
  if (entry.dispatchId) {
    const byDispatch = all.find((stream) => stream.dispatch_id === entry.dispatchId)
    if (byDispatch) return byDispatch
  }
  if (!entry.agentInstanceId || !entry.requestId) return undefined
  const scoped = all.filter(
    (stream) => stream.agent_id === entry.agentInstanceId && stream.request_id === entry.requestId,
  )
  if (entry.dispatchId) return scoped.find((stream) => stream.dispatch_id === entry.dispatchId)
  return scoped.find((stream) => !stream.dispatch_id) ?? scoped[0]
}

/** `m:ss` for live timers, `12.3s` for finished durations. */
export function formatElapsed(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000))
  const minutes = Math.floor(total / 60)
  return `${minutes}:${String(total % 60).padStart(2, '0')}`
}

export function formatDuration(ms: number): string {
  return `${(ms / 1000).toFixed(1)}s`
}
