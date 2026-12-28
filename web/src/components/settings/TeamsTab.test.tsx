import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import TeamsTab from './TeamsTab'

const mocks = vi.hoisted(() => ({
  listTeams: vi.fn(),
  listAgents: vi.fn(),
  updateAgent: vi.fn(),
  toastSuccess: vi.fn(),
}))

vi.mock('@/lib/api', () => ({
  listTeams: mocks.listTeams,
  createTeam: vi.fn(),
  updateTeam: vi.fn(),
  deleteTeam: vi.fn(),
  listAgents: mocks.listAgents,
  createAgent: vi.fn(),
  updateAgent: mocks.updateAgent,
  deleteAgent: vi.fn(),
  getAvailableMCPServers: vi.fn().mockResolvedValue({ servers: [{ name: 'playwright', source: 'user' }] }),
  getSkills: vi.fn().mockResolvedValue({ skills: [] }),
  getQQBotsConfig: vi.fn().mockResolvedValue([]),
  getWeChatBotsConfig: vi.fn().mockResolvedValue([]),
  getTelegramBotsConfig: vi.fn().mockResolvedValue([]),
  getWecomBotsConfig: vi.fn().mockResolvedValue([]),
  listHarnesses: vi.fn().mockResolvedValue([{ id: 'claude', name: 'Claude Code' }, { id: 'codex', name: 'Codex' }, { id: 'pi', name: 'Pi' }]),
  checkHarness: vi.fn().mockResolvedValue({ state: 'ready', models: [] }),
  listModels: vi.fn().mockResolvedValue([]),
  listProviders: vi.fn().mockResolvedValue([]),
}))

vi.mock('@/stores/agentStore', () => ({
  useAgentStore: (selector: (state: unknown) => unknown) =>
    selector({ fetchTeams: vi.fn(), fetchLiveAgents: vi.fn() }),
}))

vi.mock('@/lib/i18n', () => {
  const t = (key: string, vars?: { name?: string }) => key === 'harness.engineChanged' ? `${key} ${vars?.name}` : key
  return { useTranslation: () => ({ t }) }
})

vi.mock('sonner', () => ({
  toast: { success: mocks.toastSuccess, error: vi.fn(), warning: vi.fn() },
}))

const worker = {
  id: 'design-maker',
  name: 'design-maker',
  description: 'maker',
  team_name: 'Design',
  is_leader: false,
  model: '',
  reasoning_effort: '',
  system_prompt: 'prompt',
  mcp_servers: ['playwright'],
  channels: {},
  notify_channel: '',
}

describe('TeamsTab agent dialog', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.listTeams.mockResolvedValue([{ name: 'Design', description: '', skill_ids: [], skills_configured: true }])
    mocks.listAgents.mockResolvedValue([worker])
    mocks.updateAgent.mockResolvedValue(undefined)
  })

  it('clears the last MCP server and stays open after an update', async () => {
    render(<TeamsTab />)

    fireEvent.click(await screen.findByTitle('teams.editAgentTooltip'))
    const dialog = await screen.findByRole('dialog')
    const chip = within(dialog).getByText('playwright').closest('div, span')!
    fireEvent.click(within(chip.parentElement as HTMLElement).getByRole('button'))
    const loadsBeforeSave = mocks.listAgents.mock.calls.length
    fireEvent.click(within(dialog).getByRole('button', { name: 'teams.saveChanges' }))

    await waitFor(() => expect(mocks.toastSuccess).toHaveBeenCalledWith('teams.agentUpdated'))
    expect(mocks.updateAgent).toHaveBeenCalledWith('design-maker', expect.objectContaining({ mcp_servers: [] }))
    await waitFor(() => expect(mocks.listAgents.mock.calls.length).toBeGreaterThan(loadsBeforeSave))
    const stillOpen = screen.getByRole('dialog')
    expect(within(stillOpen).queryByText('playwright')).toBeNull()
  })

  it('announces an engine change only once when saving repeatedly', async () => {
    const user = userEvent.setup()
    mocks.listAgents.mockResolvedValue([{ ...worker, is_leader: true, model: 'provider:model' }])
    render(<TeamsTab />)
    await user.click(await screen.findByTitle('teams.editAgentTooltip'))
    const dialog = within(await screen.findByRole('dialog'))
    expect(dialog.getByText('harness.engineHint')).toBeInTheDocument()
    const save = () => user.click(dialog.getByRole('button', { name: 'teams.saveChanges' }))
    const pick = async (name: string) => {
      await user.click(dialog.getByRole('combobox', { name: 'harness.engine' }))
      await user.click(await screen.findByRole('option', { name }))
    }
    await pick('Codex')
    await save()
    expect(mocks.toastSuccess).toHaveBeenLastCalledWith('harness.engineChanged Codex')
    await save()
    expect(mocks.toastSuccess).toHaveBeenLastCalledWith('teams.agentUpdated')
    await pick('harness.builtin')
    await save()
    expect(mocks.toastSuccess).toHaveBeenLastCalledWith('harness.engineChanged harness.builtin')
  })

  it('saves a leader on a local CLI without a model', async () => {
    mocks.listAgents.mockResolvedValue([{ ...worker, is_leader: true, harness: { id: 'claude', model: 'opus' } }])
    render(<TeamsTab />)

    expect(await screen.findByText('Claude Code · opus')).toBeInTheDocument()
    expect(screen.queryByText('teams.modelNotConfigured')).toBeNull()
    fireEvent.click(screen.getByTitle('teams.editAgentTooltip'))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'teams.saveChanges' }))
    await waitFor(() => expect(mocks.updateAgent).toHaveBeenCalledWith(
      'design-maker', expect.objectContaining({ harness: { id: 'claude', model: 'opus' }, model: '' })))

    // A member cannot have one.
    fireEvent.click(within(dialog).getAllByRole('switch')[0])
    fireEvent.click(await within(dialog).findByRole('button', { name: 'teams.saveChanges' }))
    await waitFor(() => expect(mocks.updateAgent).toHaveBeenLastCalledWith(
      'design-maker', expect.objectContaining({ is_leader: false, harness: { id: '' } })))
  })

  it('sends a cleared description instead of keeping the old one', async () => {
    render(<TeamsTab />)

    fireEvent.click(await screen.findByTitle('teams.editAgentTooltip'))
    const dialog = await screen.findByRole('dialog')
    fireEvent.change(within(dialog).getByDisplayValue('maker'), { target: { value: '' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'teams.saveChanges' }))

    await waitFor(() => expect(mocks.updateAgent).toHaveBeenCalledTimes(1))
    expect(mocks.updateAgent).toHaveBeenCalledWith(
      'design-maker',
      expect.objectContaining({ description: '', system_prompt: 'prompt' })
    )
  })
})
