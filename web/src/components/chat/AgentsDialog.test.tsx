import { fireEvent, render, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { AgentsDialog } from './AgentsDialog'
import { AgentListPopover } from './AgentListPopover'
vi.mock('@/components/DelegationCard', () => ({ DelegationTaskDetails: () => null }))
vi.mock('./AgentEngine', () => ({ AgentEngine: () => null }))
import type { LiveDelegation } from '@/hooks/useSessionDelegations'

vi.mock('@/lib/i18n', () => ({ useTranslation: () => ({ t: (key: string) => key }) }))
vi.mock('./DelegationStreamPane', () => ({
  DelegationStreamPane: ({ callId }: { callId: string }) => (
    <div data-testid="stream">{callId}</div>
  ),
}))

function entry(
  key: string,
  status: LiveDelegation['status'],
  order: number,
  currentTurn = true
): LiveDelegation {
  return {
    key,
    callId: key,
    messageId: 'm',
    batchId: 'm',
    name: key,
    label: key,
    task: `task ${key}`,
    args: '{}',
    status,
    order,
    currentTurn,
  }
}

const entries = [
  entry('old', 'done', 0, false),
  entry('reviewer', 'done', 1),
  entry('coder', 'running', 2),
  entry('tester', 'failed', 3),
]

describe('Agent details', () => {
  it('opens history with past and current tasks and no automatic selection', async () => {
    const onOpen = vi.fn()
    render(
      <AgentListPopover history entries={entries} onOpen={onOpen} now={0}>
        <button>history</button>
      </AgentListPopover>
    )
    fireEvent.click(screen.getByText('history'))
    const popup = await screen.findByRole('dialog')
    expect(within(popup).getAllByRole('button')).toHaveLength(4)
    expect(onOpen).not.toHaveBeenCalled()
    fireEvent.click(within(popup).getByText('old'))
    expect(onOpen).toHaveBeenCalledWith('old')
  })

  it('keeps the selected stream on completion and opens the side only on request', () => {
    const props = { onClose: vi.fn(), onLocate: vi.fn(), onSide: vi.fn(), offline: true, now: 0 }
    const { rerender } = render(<AgentsDialog entry={entries[2]} {...props} />)
    expect(screen.getByRole('status')).toHaveTextContent('chat.agents.offline')
    const stream = screen.getByTestId('stream')
    rerender(<AgentsDialog entry={{ ...entries[2], status: 'done' }} {...props} />)
    expect(screen.getByTestId('stream')).toBe(stream)
    expect(screen.getByRole('status')).toHaveTextContent('common.done')
    expect(props.onSide).not.toHaveBeenCalled()
    fireEvent.click(screen.getByText('chat.agents.side'))
    expect(props.onSide).toHaveBeenCalledWith('coder')
  })

  it('locates the selected entry without requiring a side panel', () => {
    const onLocate = vi.fn()
    render(
      <AgentsDialog
        entry={entries[0]}
        onClose={vi.fn()}
        onLocate={onLocate}
        offline={false}
        now={0}
      />
    )
    expect(screen.queryByText('chat.agents.side')).toBeNull()
    fireEvent.click(screen.getByText('chat.agents.locate'))
    expect(onLocate).toHaveBeenCalledWith('old')
  })
})
