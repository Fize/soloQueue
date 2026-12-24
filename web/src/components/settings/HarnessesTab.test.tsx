import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { HarnessesTab } from './HarnessesTab'

const api = vi.hoisted(() => ({ listHarnesses: vi.fn(), checkHarness: vi.fn(), updateHarnessPath: vi.fn() }))
vi.mock('@/lib/api', () => api)
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

describe('HarnessesTab', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    api.listHarnesses.mockResolvedValue([
      { id: 'claude', name: 'Claude Code', configured_path: '', billing_env: ['ANTHROPIC_API_KEY'] },
      { id: 'codex', name: 'Codex', configured_path: '/old/codex', billing_env: [] },
      { id: 'agent', name: 'agent', configured_path: '', billing_env: [], experimental: true, command: ['agent', '--acp'] },
    ])
    api.checkHarness.mockImplementation(async (id: string) =>
      id === 'claude'
        ? { state: 'ready', path: '/bin/claude', version: '2.1.358', models: [{ id: 'opus', name: 'Opus' }] }
        : { state: 'not_signed_in', path: '/old/codex', version: '0.180.0', command: 'codex login', detail: 'x', models: [] },
    )
    api.updateHarnessPath.mockResolvedValue(undefined)
  })

  it('shows for every CLI whether it can be used and how to sign in', async () => {
    render(<MemoryRouter><HarnessesTab /></MemoryRouter>)
    const claude = await screen.findByRole('region', { name: 'Claude Code' })
    expect(await within(claude).findByText('Ready')).toBeInTheDocument()
    expect(within(claude).getByText('2.1.358')).toBeInTheDocument()
    expect(within(claude).getByText('Opus')).toBeInTheDocument()
    expect(within(claude).getByText(/ANTHROPIC_API_KEY/)).toBeInTheDocument()

    const codex = screen.getByRole('region', { name: 'Codex' })
    expect(await within(codex).findByText('Not signed in')).toBeInTheDocument()
    expect(within(codex).getByText('codex login')).toBeInTheDocument()
    expect(api.checkHarness).toHaveBeenCalledWith('codex', true)
  })

  it('marks experimental CLIs and shows how an added one is started', async () => {
    render(<MemoryRouter><HarnessesTab /></MemoryRouter>)
    const agent = await screen.findByRole('region', { name: 'agent' })
    expect(within(agent).getByText('Experimental')).toBeInTheDocument()
    expect(within(agent).getByText('agent --acp')).toBeInTheDocument()
    expect(within(agent).queryByRole('textbox')).toBeNull()
    expect(within(screen.getByRole('region', { name: 'Codex' })).queryByText('Experimental')).toBeNull()
  })

  it('saves a cleared path and checks again', async () => {
    const user = userEvent.setup()
    render(<MemoryRouter><HarnessesTab /></MemoryRouter>)
    const codex = await screen.findByRole('region', { name: 'Codex' })
    const save = within(codex).getByRole('button', { name: 'Save' })
    expect(save).toBeDisabled()
    await user.clear(within(codex).getByLabelText('Path of the program'))
    const before = api.checkHarness.mock.calls.length
    await user.click(save)
    await waitFor(() => expect(api.updateHarnessPath).toHaveBeenCalledWith('codex', ''))
    await waitFor(() => expect(api.checkHarness.mock.calls.length).toBe(before + 1))
  })
})
