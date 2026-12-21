import type { Errand, ErrandStatus } from '@/types'

// Client-side view of the errand lifecycle (internal/errand/transition.go).
// The server stays authoritative: these helpers only decide which buttons to
// offer, and every change still goes through the transition table.

export type ErrandSection = 'attention' | 'active' | 'queued' | 'inbox' | 'paused' | 'closed'

export const SECTION_ORDER: ErrandSection[] = ['attention', 'active', 'queued', 'inbox', 'paused', 'closed']

export function sectionOf(status: ErrandStatus): ErrandSection {
  switch (status) {
    case 'waiting_user':
    case 'blocked':
      return 'attention'
    case 'doing':
    case 'takeover':
      return 'active'
    case 'todo':
      return 'queued'
    case 'inbox':
      return 'inbox'
    case 'paused':
      return 'paused'
    // A split errand is worked on through its parts.
    case 'split':
      return 'active'
    case 'done':
    case 'cancelled':
      return 'closed'
  }
}

/** Groups errands by section, keeping the server order inside each section. */
export function groupErrands(errands: Errand[]): Record<ErrandSection, Errand[]> {
  const groups: Record<ErrandSection, Errand[]> = {
    attention: [],
    active: [],
    queued: [],
    inbox: [],
    paused: [],
    closed: [],
  }
  for (const e of errands) groups[sectionOf(e.status)].push(e)
  // waiting_user first: only the user can unblock it.
  groups.attention.sort((a, b) => Number(b.status === 'waiting_user') - Number(a.status === 'waiting_user'))
  return groups
}

export function isTerminal(status: ErrandStatus): boolean {
  return status === 'done' || status === 'cancelled'
}

export function isAssigned(e: Pick<Errand, 'project_id' | 'target_team'>): boolean {
  return !!e.project_id && !!e.target_team
}

export type ErrandAction = 'queue' | 'resume' | 'takeover' | 'pause' | 'toInbox' | 'done' | 'cancel' | 'reopen'

export const ACTION_TARGET: Record<ErrandAction, ErrandStatus> = {
  queue: 'todo',
  resume: 'doing',
  takeover: 'takeover',
  pause: 'paused',
  toInbox: 'inbox',
  done: 'done',
  cancel: 'cancelled',
  reopen: 'todo',
}

/** Parts of an errand the Dispatcher split, in the order they were written. */
export function partsOf(errands: Errand[], id: string): Errand[] {
  return errands
    .filter((e) => e.parent_id === id)
    .sort((a, b) => a.created_at.localeCompare(b.created_at))
}

/**
 * Status changes the user may make, mirroring the server's table and guards.
 * `hasParts` marks an errand that was split: it follows its parts and is
 * never reworked itself.
 */
export function userActions(e: Errand, hasParts = false): ErrandAction[] {
  const started = !!e.session_id
  const assigned = isAssigned(e)
  if (hasParts && e.status !== 'split') return []
  switch (e.status) {
    case 'inbox':
      return [...(assigned ? (['queue'] as const) : []), 'pause', 'done', 'cancel']
    case 'todo':
      return ['toInbox', 'pause', 'done', 'cancel']
    case 'doing':
      return ['takeover', 'pause', 'done', 'cancel']
    case 'blocked':
      // Until the Dispatcher answers blocked errands, the user may resume one
      // that has a session (usually after commenting with the answer).
      return [...(started ? (['resume'] as const) : []), 'takeover', 'pause', 'done', 'cancel']
    case 'waiting_user':
      return [
        ...(started ? (['resume'] as const) : (['toInbox'] as const)),
        'takeover',
        'pause',
        'done',
        'cancel',
      ]
    case 'takeover':
      return ['resume', 'pause', 'done', 'cancel']
    case 'paused':
      if (started) return ['resume', 'done', 'cancel']
      return [...(assigned ? (['queue'] as const) : []), 'done', 'cancel']
    // Cancelling it cancels the parts still open; it closes by itself
    // once they have.
    case 'split':
      return ['cancel']
    case 'done':
      return assigned ? ['reopen'] : []
    case 'cancelled':
      return []
  }
}

/** Running work cannot be deleted; pause or cancel it first. A split errand goes after its parts. */
export function canDelete(e: Errand, hasParts = false): boolean {
  if (hasParts || e.status === 'split') return false
  return e.status !== 'doing' && e.status !== 'blocked' && e.status !== 'takeover'
}

/** Route of the chat session that works on the errand, if any. */
export function errandSessionPath(e: Pick<Errand, 'session_id'>): string | null {
  if (!e.session_id) return null
  return `/chat/l2:${e.session_id.replace(/^l2:/, '')}`
}

/** Parses "09:00-12:00, 13:00-18:00" into trimmed windows. */
export function parseHoursInput(text: string): string[] {
  return text
    .split(/[,，\s]+/)
    .map((s) => s.trim())
    .filter(Boolean)
}

export const WEEKDAYS = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'] as const

export type GitAction = 'merge' | 'push' | 'removeWorktree'

/** Git delivery actions available for an errand's branch and worktree. */
export function gitActions(e: Errand): GitAction[] {
  if (!e.branch) return []
  const actions: GitAction[] = []
  // Only finished work is merged, and only when it has a base branch.
  if (e.status === 'done' && e.base_ref) actions.push('merge')
  actions.push('push')
  // The worktree is in use while the agent or the user works in it.
  if (e.worktree_state === 'ready' && e.status !== 'doing' && e.status !== 'takeover') {
    actions.push('removeWorktree')
  }
  return actions
}
