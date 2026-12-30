import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { SessionTree } from './SessionTree'

const project = (id: string) => ({
  id,
  name: id,
  path: `/work/${id}`,
  description: '',
  created_at: '',
  updated_at: '',
})

const mocks = vi.hoisted(() => ({
  chatState: {
    sessions: [] as Array<Record<string, unknown>>,
    drafts: [] as Array<Record<string, unknown>>,
    sessionsLoading: false,
    activeSessionId: '',
    streamingSessions: {} as Record<string, boolean>,
    delegatingSessions: {} as Record<string, boolean>,
    systemCommandSessions: {} as Record<string, boolean>,
    loadSessions: vi.fn().mockResolvedValue(undefined),
    createL2Session: vi.fn(),
    deleteL2Session: vi.fn(),
    setActiveSession: vi.fn(),
    beginDraft: vi.fn(),
    clearDraft: vi.fn(),
  },
  fetchLiveAgents: vi.fn().mockResolvedValue(undefined),
  listL2Groups: vi.fn(),
  listProjects: vi.fn(),
  deleteProject: vi.fn(),
  createProject: vi.fn(),
  updateProject: vi.fn(),
}))

vi.mock('@/stores/chatStore', () => ({
  useChatStore: (selector: (state: typeof mocks.chatState) => unknown) =>
    selector(mocks.chatState),
  isDraftSessionId: (id?: string | null) => !!id && id.startsWith('draft:'),
}))

vi.mock('@/stores/agentStore', () => ({
  useAgentStore: (selector: (state: { fetchLiveAgents: typeof mocks.fetchLiveAgents }) => unknown) =>
    selector({ fetchLiveAgents: mocks.fetchLiveAgents }),
}))

vi.mock('@/stores/connectionStore', () => ({
  useConnectionStore: (
    selector: (state: { backendStatus: { running: boolean } }) => unknown
  ) => selector({ backendStatus: { running: true } }),
}))

vi.mock('@/lib/api', () => ({
  listL2Groups: mocks.listL2Groups,
  listProjects: mocks.listProjects,
  deleteProject: mocks.deleteProject,
  createProject: mocks.createProject,
  updateProject: mocks.updateProject,
}))

vi.mock('sonner', () => ({ toast: { error: vi.fn(), info: vi.fn() } }))

vi.mock('@/lib/i18n', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key} ${Object.values(params).join(',')}` : key,
  }),
}))

vi.mock('@/components/ui/tooltip', () => ({
  TooltipProvider: ({ children }: { children: React.ReactNode }) => children,
  Tooltip: ({ children }: { children: React.ReactNode }) => children,
  TooltipTrigger: ({ children }: { children: React.ReactNode }) => children,
  TooltipContent: ({ children }: { children: React.ReactNode }) => children,
}))

const renderTree = () => (
  <MemoryRouter>
    <SessionTree />
  </MemoryRouter>
)

const row = (container: HTMLElement, id: string) =>
  container.querySelector(`[data-session-id="${id}"]`)

describe('SessionTree', () => {
  beforeEach(() => {
    localStorage.clear()
    mocks.listL2Groups.mockResolvedValue(['alpha', 'beta'])
    mocks.listProjects.mockResolvedValue([project('site'), project('app')])
    mocks.deleteProject.mockReset().mockResolvedValue({ sessionsDeleted: 0 })
    mocks.chatState.loadSessions = vi.fn().mockResolvedValue(undefined)
    mocks.chatState.sessions = [
      { id: 'app-session', type: 'l2', group: 'alpha', project_path: '/work/app', name: 'App chat' },
      { id: 'site-session', type: 'l2', group: 'alpha', project_path: '/work/site', name: 'Site chat' },
    ]
    mocks.chatState.drafts = []
    mocks.chatState.activeSessionId = 'app-session'
    mocks.chatState.streamingSessions = {}
    mocks.chatState.delegatingSessions = {}
    mocks.chatState.beginDraft = vi.fn().mockReturnValue('draft:created')
    vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
      callback(0)
      return 1
    })
    HTMLElement.prototype.scrollIntoView = vi.fn()
  })

  it('lists projects by name and keeps sessions outside any project in the first bucket', async () => {
    mocks.chatState.sessions = [
      ...mocks.chatState.sessions,
      { id: 'loose-session', type: 'l2', group: 'beta', project_path: '', name: 'Loose chat' },
    ]
    render(renderTree())

    await waitFor(() => expect(screen.getByRole('button', { name: 'app' })).toBeInTheDocument())
    const order = ['sessionTree.noProject', 'app', 'site'].map((name) =>
      screen.getByRole('button', { name })
    )
    expect(order[0].compareDocumentPosition(order[1]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(order[1].compareDocumentPosition(order[2]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'sessionTree.newWithoutProject beta' }))
    expect(mocks.chatState.beginDraft).toHaveBeenCalledWith('beta', '', undefined)
    expect(screen.getAllByRole('button', { name: /sessionTree\.newInProject/ })).toHaveLength(2)
  })

  it('places a session by its project id before its path', async () => {
    // Errand sessions work in a worktree outside the project directory.
    mocks.chatState.sessions = [
      { id: 'errand-session', type: 'l2', group: 'alpha', project_id: 'site', project_path: '/wt/errand-1', name: 'Errand' },
    ]
    mocks.chatState.activeSessionId = 'errand-session'
    const { container } = render(renderTree())

    await waitFor(() => expect(row(container, 'errand-session')).toBeInTheDocument())
    expect(screen.getByRole('button', { name: 'sessionTree.noProject' })).toHaveAttribute('aria-expanded', 'false')
  })

  it('marks only the chats that are running', async () => {
    mocks.chatState.sessions = [
      { id: 'a', type: 'l2', group: 'alpha', project_path: '/work/app', name: 'A' },
      { id: 'b', type: 'l2', group: 'alpha', project_path: '/work/app', name: 'B' },
      { id: 'c', type: 'l2', group: 'alpha', project_path: '/work/app', name: 'C' },
    ]
    mocks.chatState.activeSessionId = 'a'
    mocks.chatState.streamingSessions = { a: true }
    mocks.chatState.delegatingSessions = { b: true }
    render(renderTree())
    await waitFor(() => expect(screen.getAllByTestId('session-busy')).toHaveLength(2))
  })

  it('opens the active project, keeps manual expansion on refresh, and refocuses on switch', async () => {
    const user = userEvent.setup()
    const { container, rerender } = render(renderTree())

    await waitFor(() => expect(row(container, 'app-session')).toBeInTheDocument())
    expect(row(container, 'site-session')).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'site' }))
    expect(row(container, 'site-session')).toBeInTheDocument()

    act(() => {
      mocks.chatState.sessions = [...mocks.chatState.sessions]
      rerender(renderTree())
    })
    await waitFor(() => expect(row(container, 'site-session')).toBeInTheDocument())

    act(() => {
      mocks.chatState.activeSessionId = 'site-session'
      rerender(renderTree())
    })
    await waitFor(() => expect(row(container, 'site-session')).toBeInTheDocument())
    // Switching focus no longer folds the project that was open.
    expect(row(container, 'app-session')).toBeInTheDocument()
  })

  it('selecting a session expands its own project without folding the others', async () => {
    const user = userEvent.setup()
    const { container, rerender } = render(renderTree())

    await waitFor(() => expect(row(container, 'app-session')).toBeInTheDocument())
    await user.click(screen.getByRole('button', { name: 'site' }))
    expect(row(container, 'site-session')).toBeInTheDocument()

    act(() => {
      mocks.chatState.activeSessionId = 'site-session'
      mocks.chatState.sessions = [...mocks.chatState.sessions]
      rerender(renderTree())
    })
    await waitFor(() => expect(row(container, 'site-session')).toBeInTheDocument())
    // The manually expanded project stays open while focus moves elsewhere.
    expect(row(container, 'app-session')).toBeInTheDocument()
  })

  it('selecting a session reopens its own project after a manual collapse', async () => {
    const user = userEvent.setup()
    const { container, rerender } = render(renderTree())

    await waitFor(() => expect(row(container, 'app-session')).toBeInTheDocument())
    await user.click(screen.getByRole('button', { name: 'app' }))
    expect(row(container, 'app-session')).not.toBeInTheDocument()

    act(() => {
      mocks.chatState.activeSessionId = 'site-session'
      mocks.chatState.sessions = [...mocks.chatState.sessions]
      rerender(renderTree())
    })
    await waitFor(() => expect(row(container, 'site-session')).toBeInTheDocument())
    expect(row(container, 'app-session')).not.toBeInTheDocument()

    act(() => {
      mocks.chatState.activeSessionId = 'app-session'
      mocks.chatState.sessions = [...mocks.chatState.sessions]
      rerender(renderTree())
    })
    await waitFor(() => expect(row(container, 'app-session')).toBeInTheDocument())
  })

  it('restores expansion from storage after a page reload', async () => {
    localStorage.setItem(
      'soloqueue_session_tree_state_v2',
      JSON.stringify({ projects: { app: true, site: true }, lists: {} })
    )
    const { container } = render(renderTree())
    await waitFor(() => expect(row(container, 'app-session')).toBeInTheDocument())
    expect(row(container, 'site-session')).toBeInTheDocument()
  })

  it('renders sessions in the order the store provides', async () => {
    // The store owns the ordering rule (last activity first); the tree must
    // not re-sort by createdAt.
    mocks.chatState.sessions = [
      { id: 'c-session', type: 'l2', group: 'alpha', project_path: '/work/app', name: 'Charlie', createdAt: '2026-01-01T00:00:00Z' },
      { id: 'a-session', type: 'l2', group: 'alpha', project_path: '/work/app', name: 'Alpha', createdAt: '2026-11-01T00:00:00Z' },
      { id: 'b-session', type: 'l2', group: 'alpha', project_path: '/work/app', name: 'Bravo', createdAt: '2026-06-01T00:00:00Z' },
    ]
    mocks.chatState.activeSessionId = 'a-session'
    const { container } = render(renderTree())

    await waitFor(() => expect(row(container, 'c-session')).toBeInTheDocument())
    const order = Array.from(container.querySelectorAll('[data-session-id]')).map((el) =>
      el.getAttribute('data-session-id')
    )
    expect(order).toEqual(['c-session', 'a-session', 'b-session'])
  })

  it('shows an unstarted new chat as a placeholder row and drops it when discarded', async () => {
    mocks.chatState.drafts = [
      { id: 'draft:one', type: 'l2', group: 'alpha', project_path: '/work/app', name: '', draft: true },
    ]
    mocks.chatState.activeSessionId = 'draft:one'
    const { container, rerender } = render(renderTree())

    await waitFor(() => expect(row(container, 'draft:one')).toBeInTheDocument())
    expect(row(container, 'draft:one')?.textContent).toContain('sessionTree.draftLabel')
    expect(row(container, 'draft:one')?.textContent).toContain('sessionTree.draftBadge')

    act(() => {
      mocks.chatState.drafts = []
      mocks.chatState.activeSessionId = 'app-session'
      rerender(renderTree())
    })
    await waitFor(() => expect(row(container, 'draft:one')).not.toBeInTheDocument())
    expect(mocks.chatState.clearDraft).not.toHaveBeenCalled()
  })

  it("starts a placeholder in the project with the project's most recent team", async () => {
    const user = userEvent.setup()
    mocks.chatState.sessions = [
      { id: 'site-session', type: 'l2', group: 'alpha', project_path: '/work/site', name: 'Site' },
      { id: 'app-beta', type: 'l2', group: 'beta', project_path: '/work/app', name: 'Beta work' },
      { id: 'app-alpha', type: 'l2', group: 'alpha', project_path: '/work/app', name: 'Alpha work' },
    ]
    render(renderTree())

    const add = await screen.findByRole('button', { name: 'sessionTree.newInProject app,beta' })
    await user.click(add)

    expect(mocks.chatState.beginDraft).toHaveBeenCalledWith('beta', '/work/app', 'app')
    expect(mocks.chatState.createL2Session).not.toHaveBeenCalled()
  })

  it('falls back to the first team for a project without history', async () => {
    const user = userEvent.setup()
    mocks.chatState.sessions = []
    render(renderTree())

    await user.click(await screen.findByRole('button', { name: 'sessionTree.newInProject site,alpha' }))
    expect(mocks.chatState.beginDraft).toHaveBeenCalledWith('alpha', '/work/site', 'site')
  })

  it('shows the team on a session only when its project mixes teams', async () => {
    localStorage.setItem(
      'soloqueue_session_tree_state_v2',
      JSON.stringify({ projects: { app: true, site: true }, lists: {} })
    )
    mocks.chatState.sessions = [
      { id: 'app-alpha', type: 'l2', group: 'alpha', project_path: '/work/app', name: 'One' },
      { id: 'app-beta', type: 'l2', group: 'beta', project_path: '/work/app', name: 'Two' },
      { id: 'site-session', type: 'l2', group: 'alpha', project_path: '/work/site', name: 'Three' },
    ]
    const { container } = render(renderTree())

    await waitFor(() => expect(row(container, 'app-beta')).toBeInTheDocument())
    expect(row(container, 'app-beta')?.textContent).toContain('beta')
    expect(row(container, 'app-alpha')?.textContent).toContain('alpha')
    expect(row(container, 'site-session')?.textContent).not.toContain('alpha')
  })

  it('starts a chat without any registered projects', async () => {
    const user = userEvent.setup()
    mocks.listProjects.mockResolvedValue([])
    mocks.chatState.sessions = []
    render(renderTree())
    await user.click(await screen.findByRole('button', { name: 'sessionTree.newWithoutProject alpha' }))
    expect(mocks.chatState.beginDraft).toHaveBeenCalledWith('alpha', '', undefined)
    await user.click(screen.getByRole('button', { name: 'sessionTree.addProject' }))
    expect(await screen.findByText('projects.createProject')).toBeInTheDocument()
  })

  it('keeps "add project" in the header, available while the list is collapsed', async () => {
    const user = userEvent.setup()
    const onToggle = vi.fn()
    const { container } = render(
      <MemoryRouter>
        <SessionTree open={false} onToggle={onToggle} />
      </MemoryRouter>
    )
    // Collapsed: no project rows, but the header stays.
    expect(screen.queryByRole('button', { name: 'app' })).not.toBeInTheDocument()
    expect(row(container, 'app-session')).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'sidebar.projects' }))
    expect(onToggle).toHaveBeenCalled()

    await user.click(screen.getByRole('button', { name: 'sessionTree.addProject' }))
    expect(await screen.findByText('projects.createProject')).toBeInTheDocument()
  })

  it("labels sessions whose team was deleted, and keeps them listed", async () => {
    mocks.chatState.sessions = [
      { id: 'old', type: 'l2', group: 'retired', project_path: '/work/app', name: 'Old work' },
    ]
    mocks.chatState.activeSessionId = 'old'
    const { container } = render(renderTree())
    await waitFor(() => expect(row(container, 'old')?.textContent).toContain('sessionTree.retiredTeam retired'))
  })

  it('deletes a project with its chats after confirmation', async () => {
    const user = userEvent.setup()
    render(renderTree())

    await user.click(await screen.findByRole('button', { name: 'sessionTree.projectActions app' }))
    await user.click(screen.getByRole('menuitem', { name: 'sessionTree.deleteProject' }))
    // The confirmation states how many chats go with the project.
    expect(screen.getByText('sessionTree.deleteProjectMessage 1')).toBeInTheDocument()
    expect(mocks.deleteProject).not.toHaveBeenCalled()

    await user.click(screen.getByRole('button', { name: 'sessionTree.deleteProject' }))
    await waitFor(() => expect(mocks.deleteProject).toHaveBeenCalledWith('app'))
    // The tree reloads so the deleted chats disappear.
    await waitFor(() => expect(mocks.chatState.loadSessions).toHaveBeenCalledTimes(2))
  })
})
