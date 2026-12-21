import { useEffect, useState } from 'react'
import { ChevronDown, Loader2, Check, XCircle } from 'lucide-react'
import { cn } from '@/lib/utils'
import { SegmentView } from './SegmentView'
import type { GroupedDelegation } from '../ChatMessage'
import type { ChatMessage } from '@/types'
import { delegationKey, isDelegationToolCall } from '@/lib/delegations'
import { useDelegationFocus } from './delegationFocus'

export function DelegationGroupView({
  group,
  isUser,
  segments,
  isStreaming,
  onUserInteraction,
  requestId,
}: {
  group: GroupedDelegation
  isUser?: boolean
  segments?: ChatMessage['segments']
  isStreaming?: boolean
  onUserInteraction?: () => void
  requestId?: string
}) {
  const isRunning = group.segments.some((s) => {
    if (s.segment.type === 'tool_call') {
      return !s.segment.done
    } else if (s.segment.type === 'delegation') {
      return (s.segment as any).status === 'running'
    }
    return false
  })

  const failed = group.segments.some(({ segment }) => segment.type === 'tool_call' ? !!segment.error : segment.type === 'delegation' && (segment.status === 'failed' || segment.status === 'cancelled'))

  // Automatic expansion follows the live running state until the user makes
  // an explicit choice. The choice is intentionally component-local and is
  // lost on refresh, matching worked-block behavior.
  const [userExpanded, setUserExpanded] = useState<boolean | undefined>(undefined)
  const expanded = userExpanded ?? isRunning

  // Locating a card inside a collapsed group opens the group first.
  const reveal = useDelegationFocus()?.reveal
  const revealHere = reveal && group.segments.some(({ segment }) =>
    isDelegationToolCall(segment) && delegationKey(segment) === reveal.key,
  ) ? reveal.nonce : null
  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect
    if (revealHere != null) setUserExpanded(true)
  }, [revealHere])

  const handleToggle = () => {
    setUserExpanded(!expanded)
    onUserInteraction?.()
  }

  const numTasks = group.segments.length
  const title = `Delegated ${numTasks} task${numTasks !== 1 ? 's' : ''}...`

  return (
    <div className="my-2 rounded-[12px] border border-border/40 bg-card overflow-hidden">
      <button
        onClick={handleToggle}
        className={cn(
          'w-full flex items-center justify-between px-3 py-2.5 text-left transition-colors hover:bg-muted/40 outline-none focus-visible:ring-2 focus-visible:ring-primary/20',
          expanded ? 'border-b border-border/40 bg-muted/20' : ''
        )}
      >
        <div className="flex items-center gap-2.5">
          {isRunning ? (
            <Loader2 className="h-4 w-4 animate-spin text-signal" />
          ) : failed ? (
            <XCircle className="h-4 w-4 text-destructive" />
          ) : (
            <Check className="h-4 w-4 text-success" />
          )}
          <span className="text-xs font-medium text-foreground/80">{title}</span>
        </div>
        <ChevronDown
          className={cn(
            'h-4 w-4 text-muted-foreground/50 transition-transform duration-200',
            expanded ? 'rotate-180' : ''
          )}
        />
      </button>

      {expanded && (
        <div className="p-1.5 bg-muted/10">
          {group.segments.map((s) => (
            <SegmentView
              key={s.originalIndex}
              segment={s.segment}
              isUser={isUser}
              segmentIndex={s.originalIndex}
              segments={segments}
              isStreaming={isStreaming}
              onUserInteraction={onUserInteraction}
              requestId={requestId}
            />
          ))}
        </div>
      )}
    </div>
  )
}
