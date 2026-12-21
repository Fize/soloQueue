import { describe, expect, it } from 'vitest'
import type { Errand } from '@/types'
import {
  canDelete,
  errandSessionPath,
  gitActions,
  groupErrands,
  parseHoursInput,
  partsOf,
  sectionOf,
  userActions,
} from './errands'

function errand(overrides: Partial<Errand>): Errand {
  return {
    id: 'e1',
    title: 'Task',
    notes: '',
    status: 'inbox',
    priority: 0,
    project_id: '',
    target_team: '',
    worktree_state: 'none',
    source: 'local',
    source_state: '',
    origin: 'user',
    stall_count: 0,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
    ...overrides,
  }
}

const assigned = { project_id: 'repo', target_team: 'Dev' }

describe('userActions', () => {
  it('offers queueing only to assigned errands', () => {
    expect(userActions(errand({}))).not.toContain('queue')
    expect(userActions(errand(assigned))).toContain('queue')
  })

  it('never lets the user start work that has no session', () => {
    expect(userActions(errand({ ...assigned, status: 'todo' }))).not.toContain('resume')
    expect(userActions(errand({ ...assigned, status: 'paused' }))).toEqual(['queue', 'done', 'cancel'])
    expect(userActions(errand({ ...assigned, status: 'paused', session_id: 's1' }))).toEqual(['resume', 'done', 'cancel'])
  })

  it('sends an unstarted waiting errand back to the inbox and resumes a started one', () => {
    expect(userActions(errand({ status: 'waiting_user' }))[0]).toBe('toInbox')
    expect(userActions(errand({ status: 'waiting_user', session_id: 's1' }))[0]).toBe('resume')
  })

  it('lets the user resume a blocked errand only once it has a session', () => {
    expect(userActions(errand({ ...assigned, status: 'blocked', session_id: 's1' }))[0]).toBe('resume')
    expect(userActions(errand({ ...assigned, status: 'blocked' }))).not.toContain('resume')
  })

  it('lets the user take over running work and reopen finished work', () => {
    expect(userActions(errand({ ...assigned, status: 'doing', session_id: 's1' }))).toContain('takeover')
    expect(userActions(errand({ ...assigned, status: 'takeover', session_id: 's1' }))[0]).toBe('resume')
    expect(userActions(errand({ ...assigned, status: 'done' }))).toEqual(['reopen'])
    expect(userActions(errand({ status: 'cancelled' }))).toEqual([])
  })
})

describe('split errands', () => {
  it('only lets the user cancel a split errand, and never rework or delete it', () => {
    const split = errand({ ...assigned, status: 'split' })
    expect(sectionOf('split')).toBe('active')
    expect(userActions(split, true)).toEqual(['cancel'])
    expect(canDelete(split, true)).toBe(false)
    const closed = errand({ ...assigned, status: 'done' })
    expect(userActions(closed, true)).toEqual([])
    expect(canDelete(closed, true)).toBe(false)
    expect(canDelete(closed)).toBe(true)
  })

  it('lists the parts of an errand in the order they were written', () => {
    const parts = partsOf(
      [
        errand({ id: 'b', parent_id: 'p', created_at: '2026-12-02T00:00:00Z' }),
        errand({ id: 'x' }),
        errand({ id: 'a', parent_id: 'p', created_at: '2026-12-01T00:00:00Z' }),
      ],
      'p'
    )
    expect(parts.map((e) => e.id)).toEqual(['a', 'b'])
  })
})

describe('errand helpers', () => {
  it('groups by section with waiting_user before blocked', () => {
    const groups = groupErrands([
      errand({ id: 'b', status: 'blocked' }),
      errand({ id: 'w', status: 'waiting_user' }),
      errand({ id: 'd', status: 'done' }),
      errand({ id: 't', status: 'todo' }),
    ])
    expect(groups.attention.map((e) => e.id)).toEqual(['w', 'b'])
    expect(groups.queued.map((e) => e.id)).toEqual(['t'])
    expect(groups.closed.map((e) => e.id)).toEqual(['d'])
  })

  it('protects running work from deletion', () => {
    expect(canDelete(errand({ status: 'doing' }))).toBe(false)
    expect(canDelete(errand({ status: 'waiting_user' }))).toBe(true)
  })

  it('links the errand session with or without the l2 prefix', () => {
    expect(errandSessionPath({ session_id: 'abc' })).toBe('/chat/l2:abc')
    expect(errandSessionPath({ session_id: 'l2:abc' })).toBe('/chat/l2:abc')
    expect(errandSessionPath({})).toBeNull()
  })

  it('splits working hours on commas and spaces', () => {
    expect(parseHoursInput(' 09:00-12:00, 13:00-18:00，20:00-21:00 ')).toEqual([
      '09:00-12:00',
      '13:00-18:00',
      '20:00-21:00',
    ])
    expect(parseHoursInput('')).toEqual([])
  })
})

describe('gitActions', () => {
  const started = { ...assigned, branch: 'errand/x', base_ref: 'main', session_id: 's1' }

  it('offers nothing before work has a branch', () => {
    expect(gitActions(errand({ ...assigned, status: 'todo' }))).toEqual([])
  })

  it('merges only finished work that has a base branch', () => {
    expect(gitActions(errand({ ...started, status: 'done', worktree_state: 'ready' }))).toEqual([
      'merge',
      'push',
      'removeWorktree',
    ])
    expect(gitActions(errand({ ...started, status: 'done', base_ref: '' }))).not.toContain('merge')
    expect(gitActions(errand({ ...started, status: 'paused' }))).not.toContain('merge')
  })

  it('keeps the worktree while it is in use or already gone', () => {
    expect(gitActions(errand({ ...started, status: 'doing', worktree_state: 'ready' }))).toEqual(['push'])
    expect(gitActions(errand({ ...started, status: 'takeover', worktree_state: 'ready' }))).toEqual(['push'])
    expect(gitActions(errand({ ...started, status: 'cancelled', worktree_state: 'removed' }))).toEqual(['push'])
  })
})
