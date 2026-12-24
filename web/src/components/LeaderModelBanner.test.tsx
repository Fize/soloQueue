import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { useConnectionStore } from '@/stores/connectionStore'
import { LeaderModelBanner } from './LeaderModelBanner'

const listAgents = vi.fn()
vi.mock('@/lib/api', () => ({
  listAgents: (...args: unknown[]) => listAgents(...args),
  getModelRoutes: vi.fn(async () => ({ default: 'deepseek:pro' })),
  listModels: vi.fn(async () => [
    { id: 'pro', providerId: 'deepseek', name: 'Pro', enabled: true, thinking: { reasoningEfforts: [] } },
  ]),
  listProviders: vi.fn(async () => [{ id: 'deepseek', name: 'DeepSeek', enabled: true }]),
}))

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <LeaderModelBanner />
      <Routes>
        <Route path="/chat" element={<div>chat page</div>} />
        <Route path="/settings/agents" element={<div>agents settings</div>} />
      </Routes>
    </MemoryRouter>,
  )
}

describe('LeaderModelBanner', () => {
  beforeEach(() => {
    sessionStorage.clear()
    useConnectionStore.setState({ backendReady: true })
    listAgents.mockResolvedValue([
      { name: 'lead-a', team_name: 'alpha', is_leader: true, model: '' },
      { name: 'worker', team_name: 'alpha', is_leader: false, model: '' },
      { name: 'lead-b', team_name: 'beta', is_leader: true, model: 'deepseek:pro' },
      { name: 'lead-c', team_name: 'gamma', is_leader: true, model: '', harness: { id: 'claude' } },
    ])
  })
  afterEach(() => vi.clearAllMocks())

  it('names the teams whose leader has no model and the default it runs on', async () => {
    renderAt('/chat')
    expect(
      await screen.findByText('The leader of alpha has no model configured and runs on the default model (Pro).'),
    ).toBeInTheDocument()
  })

  it('takes the user to the team settings', async () => {
    const user = userEvent.setup()
    renderAt('/chat')
    await user.click(await screen.findByRole('button', { name: 'Configure' }))
    expect(screen.getByText('agents settings')).toBeInTheDocument()
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
  })

  it('stays closed for the browser session once dismissed', async () => {
    const user = userEvent.setup()
    const { unmount } = renderAt('/chat')
    await user.click(await screen.findByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
    unmount()

    renderAt('/chat')
    await screen.findByText('chat page')
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
  })

  it('stays hidden when every leader has a model', async () => {
    listAgents.mockResolvedValue([{ name: 'lead-b', team_name: 'beta', is_leader: true, model: 'deepseek:pro' }])
    renderAt('/chat')
    await screen.findByText('chat page')
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
  })
})
