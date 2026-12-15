import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import type { Errand, ErrandSettings } from '@/types'

vi.mock('@/lib/api', () => ({
  listErrands: vi.fn(),
  getErrand: vi.fn(),
  createErrand: vi.fn(),
  updateErrand: vi.fn(),
  setErrandStatus: vi.fn(),
  commentOnErrand: vi.fn(),
  deleteErrand: vi.fn(),
  getErrandSettings: vi.fn(),
  updateErrandSettings: vi.fn(),
  listProjects: vi.fn(),
  listL2Groups: vi.fn(),
}))

import {
  commentOnErrand,
  createErrand,
  getErrand,
  getErrandSettings,
  listErrands,
  listL2Groups,
  listProjects,
  setErrandStatus,
  updateErrandSettings,
} from '@/lib/api'
import { useErrandStore } from '@/stores/errandStore'
import { ErrandsPage } from './ErrandsPage'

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

const settings: ErrandSettings = {
  enabled: false,
  workHours: [],
  workDays: [],
  dispatchInterval: '10m',
  maxParallel: 2,
  stallRounds: 5,
  cancelledWorktreeTtl: '168h',
}

function renderPage() {
  return render(
    <MemoryRouter>
      <ErrandsPage />
    </MemoryRouter>
  )
}

beforeEach(() => {
  vi.clearAllMocks()
  useErrandStore.setState({ errands: [], loaded: false, loading: false, error: null })
  vi.mocked(listErrands).mockResolvedValue([])
  vi.mocked(getErrandSettings).mockResolvedValue(settings)
  vi.mocked(listProjects).mockResolvedValue([
    { id: 'repo', name: 'Repo', path: '/r', description: '', created_at: '', updated_at: '' },
  ])
  vi.mocked(listL2Groups).mockResolvedValue(['Dev'])
})

describe('ErrandsPage', () => {
  it('groups errands with the ones needing the user first and folds closed ones', async () => {
    vi.mocked(listErrands).mockResolvedValue([
      errand({ id: 'q', title: 'Queued one', status: 'todo', project_id: 'repo', target_team: 'Dev' }),
      errand({ id: 'w', title: 'Question pending', status: 'waiting_user' }),
      errand({ id: 'd', title: 'Finished', status: 'done' }),
    ])
    renderPage()

    const attention = await screen.findByRole('region', { name: /Needs attention \(1\)/ })
    expect(within(attention).getByText('Question pending')).toBeInTheDocument()
    expect(screen.getByRole('region', { name: /Queued \(1\)/ })).toHaveTextContent('Repo · Dev')
    expect(screen.queryByText('Finished')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /Done & cancelled \(1\)/ }))
    expect(screen.getByText('Finished')).toBeInTheDocument()
  })

  it('creates an errand and queues it when a project and team are chosen', async () => {
    vi.mocked(createErrand).mockResolvedValue({
      errand: errand({ id: 'n', title: 'Ship it', status: 'todo', project_id: 'repo', target_team: 'Dev' }),
    })
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: 'New Errand' }))
    const dialog = await screen.findByRole('dialog')

    const queue = within(dialog).getByRole('checkbox')
    expect(queue).toBeDisabled()

    fireEvent.change(within(dialog).getByLabelText('Title *'), { target: { value: 'Ship it' } })
    await waitFor(() => expect(within(dialog).getAllByRole('option', { name: 'Repo' })).toHaveLength(1))
    fireEvent.change(within(dialog).getByLabelText('Project'), { target: { value: 'repo' } })
    fireEvent.change(within(dialog).getByLabelText('Team'), { target: { value: 'Dev' } })
    fireEvent.click(within(dialog).getByRole('checkbox'))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))

    await waitFor(() =>
      expect(createErrand).toHaveBeenCalledWith(
        expect.objectContaining({ title: 'Ship it', project_id: 'repo', target_team: 'Dev', status: 'todo' })
      )
    )
    expect(await screen.findByText('Ship it')).toBeInTheDocument()
  })

  it('answers a waiting errand from the drawer and offers only allowed actions', async () => {
    const waiting = errand({ id: 'w', title: 'Which DB?', status: 'waiting_user', session_id: 's1' })
    vi.mocked(listErrands).mockResolvedValue([waiting])
    vi.mocked(getErrand).mockResolvedValue({
      errand: waiting,
      events: [{ id: 'ev', errand_id: 'w', at: '2026-12-01T00:00:00Z', actor: 'dispatcher', kind: 'question', body: 'Postgres or SQLite?' }],
    })
    vi.mocked(commentOnErrand).mockResolvedValue({ ...waiting, status: 'doing' })
    renderPage()

    fireEvent.click(await screen.findByText('Which DB?'))
    const drawer = await screen.findByRole('dialog')
    expect(await within(drawer).findByText('Postgres or SQLite?')).toBeInTheDocument()
    expect(within(drawer).getByRole('button', { name: 'Resume auto work' })).toBeInTheDocument()
    expect(within(drawer).queryByRole('button', { name: 'Queue' })).not.toBeInTheDocument()
    expect(within(drawer).getByRole('button', { name: 'Open session' })).toBeInTheDocument()

    fireEvent.change(within(drawer).getByLabelText('Comment'), { target: { value: 'SQLite' } })
    fireEvent.click(within(drawer).getByRole('button', { name: 'Reply' }))
    await waitFor(() => expect(commentOnErrand).toHaveBeenCalledWith('w', 'SQLite'))
    await waitFor(() => expect(useErrandStore.getState().errands[0].status).toBe('doing'))

    fireEvent.click(within(drawer).getByRole('button', { name: 'Take over' }))
    await waitFor(() => expect(setErrandStatus).toHaveBeenCalledWith('w', 'takeover'))
  })

  it('saves working hours and days', async () => {
    vi.mocked(updateErrandSettings).mockImplementation(async (s) => s)
    renderPage()
    const hours = await screen.findByLabelText('Working hours')
    fireEvent.change(hours, { target: { value: '09:00-12:00, 13:00-18:00' } })
    fireEvent.click(screen.getByRole('button', { name: 'Fri' }))
    fireEvent.click(screen.getByRole('button', { name: 'Mon' }))
    fireEvent.click(screen.getByRole('checkbox', { name: 'Work on errands automatically' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() =>
      expect(updateErrandSettings).toHaveBeenCalledWith(
        expect.objectContaining({ enabled: true, workHours: ['09:00-12:00', '13:00-18:00'], workDays: ['mon', 'fri'] })
      )
    )
  })
})
