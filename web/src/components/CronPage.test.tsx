import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, fireEvent, within } from '@testing-library/react'
import type { CronTask } from '@/types'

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

import { createCronTask, listCronTasks, updateCronTask } from '@/lib/api'
import { CronPage } from './CronPage'

function task(overrides: Partial<CronTask>): CronTask {
  return {
    id: 'id-' + Math.random().toString(36).slice(2),
    title: 'Task',
    provider_id: '',
    model_id: '',
    reasoning_effort: '',
    expression: '0 9 * * *',
    instruction: 'Do the thing',
    target_agent: 'L1',
    status: 'active',
    notify: false,
    next_run_at: new Date(Date.now() + 3600_000).toISOString(),
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
    ...overrides,
  }
}

const recurringTask = task({ id: 'rec', title: 'Daily DB check', expression: '0 9 * * *' })
const pendingTask = task({ id: 'pending', title: 'Join standup', expression: '2099-01-01 10:00:00' })
const doneTask = task({
  id: 'done',
  title: 'Old reminder',
  expression: '2020-01-01 10:00:00',
  status: 'completed',
  last_run_at: '2020-01-01T10:00:00Z',
})

beforeEach(() => {
  localStorage.clear()
  vi.mocked(listCronTasks).mockReset().mockResolvedValue([])
  vi.mocked(createCronTask).mockReset()
  vi.mocked(updateCronTask).mockReset()
})

describe('CronPage keyboard shortcuts', () => {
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

describe('CronPage one-time vs recurring', () => {
  it('splits tasks into tabs and folds finished reminders into history', async () => {
    vi.mocked(listCronTasks).mockResolvedValue([recurringTask, pendingTask, doneTask])
    render(<CronPage />)

    // Recurring tab is the default when it has tasks; the schedule reads as prose.
    expect(await screen.findByText('Daily DB check')).toBeInTheDocument()
    expect(screen.getByText('Daily at 09:00')).toBeInTheDocument()
    expect(screen.queryByText('Join standup')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('tab', { name: /One-time/ }))
    expect(await screen.findByText('Join standup')).toBeInTheDocument()
    expect(screen.getByText('Pending')).toBeInTheDocument()
    expect(screen.queryByText('Old reminder')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /History \(1\)/ }))
    expect(await screen.findByText('Old reminder')).toBeInTheDocument()
    expect(screen.getByText('Completed')).toBeInTheDocument()
  })

  it('opens the one-time tab by default when there are no recurring tasks', async () => {
    vi.mocked(listCronTasks).mockResolvedValue([pendingTask])
    render(<CronPage />)
    expect(await screen.findByText('Join standup')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /New Reminder/ })).toBeInTheDocument()
  })

  it('builds a weekly cron expression from the recurring form', async () => {
    vi.mocked(createCronTask).mockResolvedValue(task({ id: 'new', expression: '0 9 * * 1,3' }))
    render(<CronPage />)
    await waitFor(() => expect(listCronTasks).toHaveBeenCalled())

    fireEvent.click(document.getElementById('cron-new-task-btn')!)
    const dialog = await screen.findByRole('dialog')

    fireEvent.click(within(dialog).getByRole('radio', { name: 'Weekly' }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Wed' }))
    expect(within(dialog).getByTestId('cron-schedule-preview')).toHaveTextContent('Every Mon, Wed at 09:00')

    fireEvent.change(within(dialog).getByLabelText('Job Title *'), { target: { value: 'Sync' } })
    fireEvent.change(within(dialog).getByLabelText('Instruction Prompt *'), { target: { value: 'Sync repos' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create Recurring Job' }))

    await waitFor(() =>
      expect(createCronTask).toHaveBeenCalledWith(
        expect.objectContaining({ title: 'Sync', expression: '0 9 * * 1,3', instruction: 'Sync repos' })
      )
    )
  })

  it('warns when a one-time reminder is set in the past', async () => {
    render(<CronPage />)
    await waitFor(() => expect(listCronTasks).toHaveBeenCalled())
    fireEvent.click(document.getElementById('cron-new-task-btn')!)
    const dialog = await screen.findByRole('dialog')

    fireEvent.click(within(dialog).getByRole('radio', { name: /One-time reminder/ }))
    fireEvent.change(within(dialog).getByLabelText('Run at *'), { target: { value: '2020-01-01T10:00' } })

    expect(within(dialog).getByTestId('cron-schedule-preview')).toHaveTextContent('saving runs it right away')
  })

  it('reschedules a finished reminder with a new time and reactivates it', async () => {
    vi.mocked(listCronTasks).mockResolvedValue([doneTask])
    vi.mocked(updateCronTask).mockResolvedValue({ ...doneTask, status: 'active', expression: '2099-06-01 08:30:00' })
    render(<CronPage />)

    fireEvent.click(await screen.findByRole('button', { name: /History \(1\)/ }))
    fireEvent.click(await screen.findByRole('button', { name: 'Schedule Again' }))
    const dialog = await screen.findByRole('dialog')

    // No type switch when rescheduling, and the stale time is not carried over.
    expect(within(dialog).queryByRole('radiogroup', { name: 'Job type' })).not.toBeInTheDocument()
    const save = within(dialog).getByRole('button', { name: 'Schedule Again' })
    expect(save).toBeDisabled()

    fireEvent.change(within(dialog).getByLabelText('Run at *'), { target: { value: '2099-06-01T08:30' } })
    fireEvent.click(save)

    await waitFor(() =>
      expect(updateCronTask).toHaveBeenCalledWith(
        'done',
        expect.objectContaining({ expression: '2099-06-01 08:30:00', status: 'active' })
      )
    )
  })
})

describe('CronPage notifications', () => {
  const notifySwitch = (dialog: HTMLElement) =>
    within(dialog).getByRole('switch', { name: 'Send result to message channel' })

  it('defaults a new task by kind until the user flips the switch', async () => {
    vi.mocked(createCronTask).mockResolvedValue(task({ id: 'new' }))
    render(<CronPage />)
    await waitFor(() => expect(listCronTasks).toHaveBeenCalled())
    fireEvent.click(document.getElementById('cron-new-task-btn')!)
    const dialog = await screen.findByRole('dialog')

    fireEvent.click(within(dialog).getByRole('radio', { name: /Recurring/ }))
    expect(notifySwitch(dialog)).toHaveAttribute('aria-checked', 'false')
    fireEvent.click(within(dialog).getByRole('radio', { name: /One-time reminder/ }))
    expect(notifySwitch(dialog)).toHaveAttribute('aria-checked', 'true')

    // A choice the user made survives a change of kind.
    fireEvent.click(notifySwitch(dialog))
    fireEvent.click(within(dialog).getByRole('radio', { name: /Recurring/ }))
    fireEvent.click(within(dialog).getByRole('radio', { name: /One-time reminder/ }))
    expect(notifySwitch(dialog)).toHaveAttribute('aria-checked', 'false')

    fireEvent.click(within(dialog).getByRole('radio', { name: /Recurring/ }))
    fireEvent.change(within(dialog).getByLabelText('Job Title *'), { target: { value: 'Sync' } })
    fireEvent.change(within(dialog).getByLabelText('Instruction Prompt *'), { target: { value: 'Sync repos' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create Recurring Job' }))
    await waitFor(() => expect(createCronTask).toHaveBeenCalledWith(expect.objectContaining({ notify: false })))
  })

  it('shows and keeps the stored value when editing', async () => {
    const quiet = task({ id: 'quiet', title: 'Quiet report', expression: '0 9 * * *', notify: false })
    vi.mocked(listCronTasks).mockResolvedValue([quiet])
    vi.mocked(updateCronTask).mockResolvedValue(quiet)
    render(<CronPage />)

    const row = (await screen.findByText('Quiet report')).closest('tr')!
    expect(within(row).queryByRole('img', { name: 'Sends results to the message channel' })).not.toBeInTheDocument()
    fireEvent.click(within(row).getByRole('button', { name: /Edit/ }))
    const dialog = await screen.findByRole('dialog')

    fireEvent.click(within(dialog).getByRole('radio', { name: /One-time reminder/ }))
    expect(notifySwitch(dialog)).toHaveAttribute('aria-checked', 'false')
    fireEvent.click(within(dialog).getByRole('radio', { name: /Recurring/ }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(updateCronTask).toHaveBeenCalledWith('quiet', expect.objectContaining({ notify: false }))
    )
  })

  it('marks tasks that notify in the list', async () => {
    vi.mocked(listCronTasks).mockResolvedValue([task({ id: 'loud', title: 'Loud report', notify: true })])
    render(<CronPage />)
    const row = (await screen.findByText('Loud report')).closest('tr')!
    expect(within(row).getByRole('img', { name: 'Sends results to the message channel' })).toBeInTheDocument()
  })
})
