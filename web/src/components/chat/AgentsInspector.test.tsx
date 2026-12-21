import { fireEvent, render, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { AgentsInspector } from './AgentsInspector'
import type { LiveDelegation } from '@/hooks/useSessionDelegations'

vi.mock('@/lib/i18n', () => ({ useTranslation: () => ({ t: (key: string) => key }) }))
vi.mock('./DelegationStreamPane', () => ({
  DelegationStreamPane: ({ callId }: { callId: string }) => <div data-testid="stream">{callId}</div>,
}))

function entry(key: string, status: LiveDelegation['status'], order: number, currentTurn = true): LiveDelegation {
  return { key, callId: key, messageId: 'm', name: key, label: key, task: `task ${key}`, args: '{}', status, order, currentTurn }
}

const entries = [
  entry('old', 'done', 0, false),
  entry('reviewer', 'done', 1),
  entry('coder', 'running', 2),
  entry('tester', 'failed', 3),
]

function renderInspector(props: Partial<Parameters<typeof AgentsInspector>[0]> = {}) {
  const onSelect = vi.fn()
  const onLocate = vi.fn()
  render(
    <AgentsInspector sessionId="s1" entries={entries} selectedKey="" onSelect={onSelect} onLocate={onLocate} now={0} {...props} />,
  )
  return { onSelect, onLocate }
}

describe('AgentsInspector', () => {
  it('lists this turn grouped by status and shows the first running agent by default', () => {
    renderInspector()
    const options = screen.getAllByRole('option')
    expect(options.map((option) => option.textContent)).toEqual([
      expect.stringContaining('coder'),
      expect.stringContaining('tester'),
      expect.stringContaining('reviewer'),
    ])
    expect(options[0]).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByTestId('stream')).toHaveTextContent('coder')
  })

  it('selects and locates agents', () => {
    const { onSelect, onLocate } = renderInspector({ selectedKey: 'tester' })
    expect(screen.getByTestId('stream')).toHaveTextContent('tester')
    fireEvent.click(screen.getByRole('option', { name: /reviewer/ }))
    expect(onSelect).toHaveBeenCalledWith('reviewer')
    fireEvent.click(screen.getByRole('button', { name: 'chat.agents.locate: coder' }))
    expect(onLocate).toHaveBeenCalledWith('coder')
  })

  it('switches to the whole chat for an agent from an earlier turn', () => {
    renderInspector({ selectedKey: 'old' })
    expect(screen.getByRole('button', { name: 'chat.agents.scopeAll' })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByTestId('stream')).toHaveTextContent('old')
    fireEvent.click(screen.getByRole('button', { name: 'chat.agents.scopeTurn' }))
    expect(screen.queryByRole('option', { name: /old/ })).not.toBeInTheDocument()
  })

  it('offers the whole chat when this turn has no agents, and explains an empty chat', () => {
    const { unmount } = render(
      <AgentsInspector
        sessionId="s1"
        entries={[entry('old', 'done', 0, false)]}
        selectedKey=""
        onSelect={() => {}}
        onLocate={() => {}}
        now={0}
      />,
    )
    fireEvent.click(screen.getByRole('button', { name: 'chat.agents.scopeTurn' }))
    const panel = screen.getByTestId('agents-inspector')
    expect(within(panel).getByText('chat.agents.emptyTurn')).toBeInTheDocument()
    fireEvent.click(within(panel).getByRole('button', { name: 'chat.agents.showAll' }))
    expect(screen.getByRole('option', { name: /old/ })).toBeInTheDocument()
    unmount()

    render(<AgentsInspector sessionId="s1" entries={[]} selectedKey="" onSelect={() => {}} onLocate={() => {}} now={0} />)
    expect(screen.getByText('chat.agents.emptyAll')).toBeInTheDocument()
  })
})
