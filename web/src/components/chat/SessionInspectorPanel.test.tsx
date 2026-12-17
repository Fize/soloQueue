import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { SessionInspectorPanel } from './SessionInspectorPanel'

vi.mock('@/lib/i18n', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))

vi.mock('@/components/SessionFilePanel', () => ({
  SessionFilePanel: ({ projectPath }: { projectPath: string }) => (
    <div data-testid="files-root">{projectPath}</div>
  ),
}))
vi.mock('@/components/SessionPlanPanel', () => ({ SessionPlanPanel: () => null }))
vi.mock('@/components/SessionChangesPanel', () => ({ SessionChangesPanel: () => null }))

const worktree = '/work/worktrees/walle/e1'
const checkout = '/repos/walle'

describe('SessionInspectorPanel files root', () => {
  it('switches an errand session between its worktree and the project checkout', () => {
    render(
      <SessionInspectorPanel
        activeSession={{ id: 'l2:e', project_path: worktree, checkout_path: checkout }}
        inspectorTab="files"
        panelWidth={500}
      />
    )
    expect(screen.getByTestId('files-root')).toHaveTextContent(worktree)
    const worktreeButton = screen.getByRole('button', { name: 'chat.filesRootWorktree' })
    const checkoutButton = screen.getByRole('button', { name: 'chat.filesRootCheckout' })
    expect(worktreeButton).toHaveAttribute('aria-pressed', 'true')
    expect(checkoutButton).toHaveAttribute('title', checkout)

    fireEvent.click(checkoutButton)
    expect(screen.getByTestId('files-root')).toHaveTextContent(checkout)
    expect(checkoutButton).toHaveAttribute('aria-pressed', 'true')

    fireEvent.click(worktreeButton)
    expect(screen.getByTestId('files-root')).toHaveTextContent(worktree)
  })

  it('shows no switch for a session with a single directory', () => {
    render(
      <SessionInspectorPanel
        activeSession={{ id: 'l2:p', project_path: checkout }}
        inspectorTab="files"
        panelWidth={500}
      />
    )
    expect(screen.getByTestId('files-root')).toHaveTextContent(checkout)
    expect(screen.queryByRole('group', { name: 'chat.filesRootLabel' })).not.toBeInTheDocument()
  })
})
