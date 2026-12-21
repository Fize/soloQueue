import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { AgentDock, DOCK_CHIP_SLOT, visibleChipCount } from './AgentDock'
import type { LiveDelegation } from '@/hooks/useSessionDelegations'

vi.mock('@/lib/i18n', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key),
  }),
}))

function entry(key: string, status: LiveDelegation['status'], extra: Partial<LiveDelegation> = {}): LiveDelegation {
  return {
    key,
    callId: key,
    messageId: 'm',
    name: key,
    label: key,
    task: `task ${key}`,
    args: '{}',
    status,
    order: 0,
    currentTurn: true,
    ...extra,
  }
}

const noop = () => {}

describe('AgentDock', () => {
  it('renders nothing without delegations', () => {
    const { container } = render(<AgentDock entries={[]} onOpen={noop} onOpenAll={noop} onLocate={noop} now={0} />)
    expect(container).toBeEmptyDOMElement()
  })

  it('shows running agents first with live timers and opens the clicked one', () => {
    const onOpen = vi.fn()
    render(
      <AgentDock
        entries={[
          entry('reviewer', 'done', { order: 0, durationMs: 2300 }),
          entry('coder', 'running', { order: 1, startedAt: 1_000 }),
          entry('tester', 'running', { order: 2 }),
        ]}
        selectedKey="coder"
        onOpen={onOpen}
        onOpenAll={noop}
        onLocate={noop}
        now={73_000}
      />,
    )

    expect(screen.getByText('chat.agents.running:{"count":2}')).toBeInTheDocument()
    const chips = screen.getAllByRole('button')
    expect(chips.map((chip) => chip.textContent)).toEqual(['coder1:12', 'tester…', 'reviewer2.3s'])
    expect(chips[0]).toHaveAttribute('aria-pressed', 'true')

    fireEvent.click(chips[1])
    expect(onOpen).toHaveBeenCalledWith('tester')
  })

  it('moves between chips with arrow keys and locates with Shift+Enter', () => {
    const onLocate = vi.fn()
    render(
      <AgentDock
        entries={[entry('a', 'running', { order: 0 }), entry('b', 'running', { order: 1 })]}
        onOpen={noop}
        onOpenAll={noop}
        onLocate={onLocate}
        now={0}
      />,
    )
    const [first, second] = screen.getAllByRole('button')
    first.focus()
    fireEvent.keyDown(first, { key: 'ArrowRight' })
    expect(second).toHaveFocus()
    fireEvent.keyDown(second, { key: 'Enter', shiftKey: true })
    expect(onLocate).toHaveBeenCalledWith('b')
  })

  it('folds into a turn summary once nothing runs', () => {
    const onOpenAll = vi.fn()
    render(
      <AgentDock
        entries={[entry('a', 'done'), entry('b', 'failed'), entry('c', 'done')]}
        onOpen={noop}
        onOpenAll={onOpenAll}
        onLocate={noop}
        now={0}
      />,
    )
    const summary = screen.getByTestId('agent-dock')
    expect(summary).toHaveTextContent('chat.agents.turnSummary:{"count":3}')
    expect(summary).toHaveTextContent('chat.agents.doneCount:{"count":2}')
    expect(summary).toHaveTextContent('chat.agents.failedCount:{"count":1}')
    fireEvent.click(summary)
    expect(onOpenAll).toHaveBeenCalled()
  })

  it('marks the connection loss and stops trusting the timers', () => {
    render(
      <AgentDock entries={[entry('a', 'running', { startedAt: 0 })]} onOpen={noop} onOpenAll={noop} onLocate={noop} now={5_000} offline />,
    )
    expect(screen.getByText('· chat.agents.offline')).toBeInTheDocument()
  })
})

describe('visibleChipCount', () => {
  it('keeps every chip when they fit and otherwise leaves room for the +n chip', () => {
    expect(visibleChipCount(DOCK_CHIP_SLOT * 3, 3)).toBe(3)
    expect(visibleChipCount(DOCK_CHIP_SLOT * 3, 6)).toBe(2)
    expect(visibleChipCount(10, 6)).toBe(1)
    expect(visibleChipCount(0, 6)).toBe(3)
  })
})
