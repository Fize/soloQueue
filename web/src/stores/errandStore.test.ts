import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Errand } from '@/types'

vi.mock('@/lib/api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/api')>()),
  listErrands: vi.fn(),
  getErrand: vi.fn(),
}))

import { getErrand, listErrands } from '@/lib/api'
import { useErrandStore } from './errandStore'
import { useChatStore } from './chatStore'
import { wsManager } from '@/lib/websocket'

function errand(id: string, status: Errand['status'] = 'inbox', session_id?: string): Errand {
  return {
    id,
    title: id,
    notes: '',
    status,
    priority: 0,
    project_id: '',
    target_team: '',
    session_id,
    worktree_state: 'none',
    source: 'local',
    source_state: '',
    origin: 'user',
    stall_count: 0,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
  }
}

beforeEach(() => {
  vi.mocked(listErrands).mockReset()
  vi.mocked(getErrand).mockReset()
  useErrandStore.setState({ errands: [], loaded: false, loading: false, error: null })
})

describe('errandStore', () => {
  it('loads the list and records failures', async () => {
    vi.mocked(listErrands).mockResolvedValueOnce([errand('a')])
    await useErrandStore.getState().fetchErrands()
    expect(useErrandStore.getState().errands.map((e) => e.id)).toEqual(['a'])
    expect(useErrandStore.getState().loaded).toBe(true)

    vi.mocked(listErrands).mockRejectedValueOnce(new Error('down'))
    await useErrandStore.getState().fetchErrands()
    expect(useErrandStore.getState().error).toBe('down')
    expect(useErrandStore.getState().errands).toHaveLength(1)
  })

  it('applies changes only once the list was loaded', async () => {
    vi.mocked(getErrand).mockResolvedValue({ errand: errand('a', 'todo'), events: [] })
    await useErrandStore.getState().applyChange({ id: 'a', status: 'todo' })
    expect(getErrand).not.toHaveBeenCalled()

    useErrandStore.setState({ errands: [errand('a')], loaded: true })
    await useErrandStore.getState().applyChange({ id: 'a', status: 'todo' })
    expect(useErrandStore.getState().errands[0].status).toBe('todo')

    await useErrandStore.getState().applyChange({ id: 'a', deleted: true })
    expect(useErrandStore.getState().errands).toEqual([])
  })
})

describe('errand_updated over the WebSocket', () => {
  it('refreshes the errand and reloads sessions for an unknown errand session', async () => {
    const loadSessions = vi.fn().mockResolvedValue(undefined)
    useChatStore.setState({ sessions: [{ id: 'l2:known', type: 'l2', name: '', createdAt: '' }], loadSessions })
    useErrandStore.setState({ errands: [errand('a', 'todo')], loaded: true })
    vi.mocked(getErrand).mockResolvedValue({ errand: errand('a', 'doing', 'fresh'), events: [] })

    wsManager.dispatch({ type: 'errand_updated', errand: { id: 'a', status: 'doing', session_id: 'fresh' } })
    await vi.waitFor(() => expect(useErrandStore.getState().errands[0].status).toBe('doing'))
    expect(loadSessions).toHaveBeenCalledTimes(1)

    wsManager.dispatch({ type: 'errand_updated', errand: { id: 'a', status: 'doing', session_id: 'known' } })
    expect(loadSessions).toHaveBeenCalledTimes(1)
  })
})
