import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, fireEvent } from '@testing-library/react'

vi.mock('@/lib/api', () => ({
  listCronTasks: vi.fn().mockResolvedValue([]),
  createCronTask: vi.fn(),
  updateCronTask: vi.fn(),
  deleteCronTask: vi.fn(),
  getTeams: vi.fn().mockResolvedValue([]),
  getModelRoutes: vi.fn().mockResolvedValue({}),
  listModels: vi.fn().mockResolvedValue([]),
  listProviders: vi.fn().mockResolvedValue([]),
}))

import { listCronTasks } from '@/lib/api'
import { CronPage } from './CronPage'

describe('CronPage keyboard shortcuts', () => {
  beforeEach(() => {
    vi.mocked(listCronTasks).mockClear()
  })

  it.each([
    ['⌘R', { key: 'r', metaKey: true }],
    ['Ctrl+R', { key: 'r', ctrlKey: true }],
  ])('leaves %s to the browser so the page can reload', async (_name, init) => {
    render(<CronPage />)
    await waitFor(() => expect(listCronTasks).toHaveBeenCalledTimes(1))

    const notCanceled = fireEvent.keyDown(document.body, init)

    expect(notCanceled).toBe(true)
    expect(listCronTasks).toHaveBeenCalledTimes(1)
  })

  it('opens the create dialog on a bare N but not on ⌘N', async () => {
    render(<CronPage />)
    await waitFor(() => expect(listCronTasks).toHaveBeenCalledTimes(1))

    expect(fireEvent.keyDown(document.body, { key: 'n', metaKey: true })).toBe(true)
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()

    fireEvent.keyDown(document.body, { key: 'n' })
    expect(await screen.findByRole('dialog')).toBeInTheDocument()
  })
})
