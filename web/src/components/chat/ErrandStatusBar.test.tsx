import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Errand } from '@/types'
import { useErrandStore } from '@/stores/errandStore'
import { ErrandStatusBar } from './ErrandStatusBar'

const mocks = vi.hoisted(() => ({ setErrandStatus: vi.fn() }))

vi.mock('@/lib/api', () => ({
  setErrandStatus: mocks.setErrandStatus,
  listErrands: vi.fn(async () => []),
  getErrand: vi.fn(),
}))

vi.mock('@/lib/i18n', () => {
  const t = (key: string) => key
  return { useTranslation: () => ({ t }) }
})

const base: Errand = {
  id: 'e1',
  title: 'Task',
  notes: '',
  status: 'doing',
  priority: 0,
  project_id: 'p',
  target_team: 't',
  session_id: 's1',
  branch: 'errand/x',
  worktree_state: 'ready',
  source: 'local',
  source_state: 'active',
  origin: 'user',
  stall_count: 0,
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
}

function renderBar(sessionId: string) {
  return render(
    <MemoryRouter>
      <ErrandStatusBar sessionId={sessionId} />
    </MemoryRouter>
  )
}

describe('ErrandStatusBar', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    useErrandStore.setState({ errands: [base], loaded: true, loading: false, error: null })
  })

  it('renders nothing for sessions that are not errand sessions', () => {
    const { container } = renderBar('l2:other')
    expect(container).toBeEmptyDOMElement()
    expect(renderBar('l1').container).toBeEmptyDOMElement()
  })

  it('shows automatic work with a pause action and the interjection hint', () => {
    renderBar('l2:s1')
    expect(screen.getByText('errands.bar.doing')).toBeInTheDocument()
    expect(screen.getByText(/errands.bar.interjectHint/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'errands.bar.pause' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'errands.bar.resume' })).toBeNull()
  })

  it('resumes automatic work after a takeover', async () => {
    useErrandStore.setState({ errands: [{ ...base, status: 'takeover' }] })
    mocks.setErrandStatus.mockResolvedValue({ ...base, status: 'doing' })
    renderBar('l2:s1')
    expect(screen.getByText('errands.bar.takeover')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'errands.bar.resume' }))
    await waitFor(() => expect(mocks.setErrandStatus).toHaveBeenCalledWith('e1', 'doing'))
    await waitFor(() => expect(screen.getByText('errands.bar.doing')).toBeInTheDocument())
  })
})
