import userEvent from '@testing-library/user-event'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { AgentDock, DOCK_CHIP_SLOT, visibleChipCount } from './AgentDock'
import type { LiveDelegation } from '@/hooks/useSessionDelegations'

vi.mock('@/lib/i18n', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
  }),
}))

function entry(
  key: string,
  status: LiveDelegation['status'],
  extra: Partial<LiveDelegation> = {}
): LiveDelegation {
  return {
    key,
    callId: key,
    messageId: 'm',
    batchId: 'm',
    finishedAt: status === 'running' ? undefined : Date.now(),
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
    const { container } = render(<AgentDock entries={[]} onOpen={noop} onLocate={noop} now={0} />)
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
        onLocate={noop}
        now={73_000}
      />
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
        onLocate={onLocate}
        now={0}
      />
    )
    const [first, second] = screen.getAllByRole('button')
    first.focus()
    fireEvent.keyDown(first, { key: 'ArrowRight' })
    expect(second).toHaveFocus()
    fireEvent.keyDown(second, { key: 'Enter', shiftKey: true })
    expect(onLocate).toHaveBeenCalledWith('b')
  })

  it('expires each parallel batch one minute after its last completion, even across turns', () => {
    vi.useFakeTimers()
    try {
      const start = Date.now()
      const done = entry('a', 'done', { currentTurn: false })
      const running = entry('b', 'running', { currentTurn: false })
      const other = entry('c', 'done', { batchId: 'next' })
      const props = { onOpen: noop, onLocate: noop, now: start }
      const view = render(<AgentDock {...props} entries={[done, running, other]} />)
      expect(screen.getAllByTestId('agent-dock')).toHaveLength(2)
      act(() => vi.advanceTimersByTime(60_000))
      expect(screen.getAllByTestId('agent-dock')).toHaveLength(1)
      expect(screen.getByText('a')).toBeInTheDocument()
      const finished = entry('b', 'failed', { currentTurn: false })
      view.rerender(<AgentDock {...props} entries={[done, finished, other]} />)
      act(() => vi.advanceTimersByTime(59_999))
      expect(screen.getByTestId('agent-dock')).toHaveTextContent(
        'chat.agents.batchSummary:{"count":2}'
      )
      act(() => vi.advanceTimersByTime(1))
      expect(screen.queryByTestId('agent-dock')).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  it('does not revive old or undated history on mount', () => {
    render(
      <AgentDock
        entries={[
          entry('a', 'done', { finishedAt: Date.now() - 65_000 }),
          entry('b', 'failed', { batchId: 'old', finishedAt: undefined }),
        ]}
        onOpen={noop}
        onLocate={noop}
        now={0}
      />
    )
    expect(screen.queryByTestId('agent-dock')).toBeNull()
  })

  it('opens a single result directly', () => {
    const onOpen = vi.fn()
    render(
      <AgentDock entries={[entry('reviewer', 'done')]} onOpen={onOpen} onLocate={noop} now={0} />
    )
    fireEvent.click(screen.getByRole('button', { name: /reviewer.*chat.agents.result/ }))
    expect(onOpen).toHaveBeenCalledWith('reviewer')
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('folds into a batch summary and opens a failure-first list', async () => {
    const onOpen = vi.fn()
    render(
      <AgentDock
        entries={[
          entry('a', 'done'),
          entry('b', 'failed'),
          entry('c', 'done'),
          entry('d', 'cancelled', { order: 10 }),
        ]}
        onOpen={onOpen}
        onLocate={noop}
        now={0}
      />
    )
    const summary = screen.getByTestId('agent-dock')
    expect(summary).toHaveTextContent('chat.agents.batchSummary:{"count":4}')
    expect(summary).toHaveTextContent('chat.agents.doneCount:{"count":2}')
    expect(summary).toHaveTextContent('chat.agents.failedCount:{"count":1}')
    fireEvent.click(summary)
    expect(summary).toHaveTextContent('chat.agents.cancelledCount:{"count":1}')
    expect(onOpen).not.toHaveBeenCalled()
    const popup = await screen.findByRole('dialog')
    const rows = popup.querySelectorAll('button')
    expect(rows[0]).toHaveTextContent('task b')
    fireEvent.click(rows[0])
    expect(onOpen).toHaveBeenCalledWith('b')
  })

  it('opens overflow for this batch and dismisses it with Escape', async () => {
    const user = userEvent.setup()
    render(
      <AgentDock
        entries={['a', 'b', 'c', 'd'].map((key) => entry(key, 'running'))}
        onOpen={noop}
        onLocate={noop}
        now={0}
      />
    )
    const more = screen.getByRole('button', { name: /chat.agents.more/ })
    await user.click(more)
    expect(await screen.findByRole('dialog')).toHaveTextContent('task d')
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(more).toHaveFocus()
  })

  it('marks the connection loss and stops trusting the timers', () => {
    render(
      <AgentDock
        entries={[entry('a', 'running', { startedAt: 0 })]}
        onOpen={noop}
        onLocate={noop}
        now={5_000}
        offline
      />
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
