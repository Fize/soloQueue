import { useState } from 'react'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { HarnessRef } from '@/types'
import { HarnessField } from './HarnessField'

const { checkHarness, listHarnesses } = vi.hoisted(() => ({ checkHarness: vi.fn(), listHarnesses: vi.fn() }))
vi.mock('@/lib/api', () => ({ checkHarness, listHarnesses }))

const onChange = vi.fn()
function Field({ initial }: { initial: HarnessRef | null }) {
  const [value, setValue] = useState(initial)
  return <HarnessField value={value} onChange={(next) => { setValue(next); onChange(next) }} />
}

async function pick(user: ReturnType<typeof userEvent.setup>, control: string | RegExp, option: string) {
  await user.click(screen.getByRole('combobox', { name: control }))
  await user.click(await screen.findByRole('option', { name: option }))
}

describe('HarnessField', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    listHarnesses.mockRejectedValue(new Error('offline'))
    checkHarness.mockResolvedValue({
      state: 'ready',
      models: [
        { id: 'opus', name: 'Opus', efforts: ['low', 'high'] },
        { id: 'haiku', name: 'Haiku', efforts: ['low'] },
      ],
    })
  })

  it('offers the models and efforts the chosen CLI reports', async () => {
    const user = userEvent.setup()
    render(<Field initial={null} />)
    expect(checkHarness).not.toHaveBeenCalled()
    await pick(user, 'Engine', 'Claude Code')
    expect(onChange).toHaveBeenLastCalledWith({ id: 'claude' })
    await vi.waitFor(() => expect(screen.queryByRole('status')).toBeNull())
    await pick(user, 'Engine model', 'Opus')
    await pick(user, /Thinking effort|Effort/i, 'high')
    expect(onChange).toHaveBeenLastCalledWith({ id: 'claude', model: 'opus', effort: 'high' })
    // An effort the next model lacks is dropped.
    await pick(user, 'Engine model', 'Haiku')
    expect(onChange).toHaveBeenLastCalledWith({ id: 'claude', model: 'haiku', effort: undefined })
    await pick(user, 'Engine', 'SoloQueue (built-in)')
    expect(onChange).toHaveBeenLastCalledWith(null)
  })

  it('offers CLIs added in the settings', async () => {
    listHarnesses.mockResolvedValue([{ id: 'claude', name: 'Claude Code' }, { id: 'agent', name: 'agent', experimental: true }])
    const user = userEvent.setup()
    render(<Field initial={null} />)
    await vi.waitFor(() => expect(listHarnesses).toHaveBeenCalled())
    await pick(user, 'Engine', 'agent (Experimental)')
    expect(onChange).toHaveBeenLastCalledWith({ id: 'agent' })
  })

  it('lets the team ask others unless it is turned off, also after a model change', async () => {
    const user = userEvent.setup()
    render(<Field initial={{ id: 'claude' }} />)
    await vi.waitFor(() => expect(screen.queryByRole('status')).toBeNull())
    const ask = screen.getByRole('switch', { name: 'Cross-team delegation' })
    expect(ask).toBeChecked()
    await user.click(ask)
    expect(onChange).toHaveBeenLastCalledWith({ id: 'claude', cross_team: false })
    await pick(user, 'Engine model', 'Haiku')
    expect(onChange).toHaveBeenLastCalledWith({ id: 'claude', model: 'haiku', cross_team: false })
    await user.click(ask)
    expect(onChange).toHaveBeenLastCalledWith({ id: 'claude', model: 'haiku' })
  })

  it('keeps a stored choice and says why the CLI cannot be used', async () => {
    checkHarness.mockResolvedValue({ state: 'not_signed_in', detail: 'Codex is not signed in.', models: [] })
    render(<Field initial={{ id: 'codex', model: 'gpt-x', effort: 'high' }} />)
    expect(await screen.findByRole('alert')).toHaveTextContent('Codex is not signed in.')
    expect(screen.getByRole('combobox', { name: 'Engine model' })).toHaveTextContent('gpt-x')
    expect(onChange).not.toHaveBeenCalled()
  })
})
