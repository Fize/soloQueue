import { cn } from '@/lib/utils'
import { formatDuration, formatElapsed, type DelegationStatus } from '@/lib/delegations'
import type { LiveDelegation } from '@/hooks/useSessionDelegations'

const DOT: Record<DelegationStatus, string> = {
  running: 'bg-signal',
  done: 'bg-success',
  failed: 'bg-destructive',
  cancelled: 'bg-muted-foreground/60',
}

/** 6px status dot. A running agent with no live stream yet (or offline) shows a grey pulse. */
export function DelegationStatusDot({
  status,
  pending,
  className,
}: {
  status: DelegationStatus
  pending?: boolean
  className?: string
}) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        'inline-block h-1.5 w-1.5 shrink-0 rounded-full',
        pending ? 'bg-muted-foreground/50 animate-pulse' : DOT[status],
        status === 'running' && !pending && 'motion-safe:animate-pulse',
        className,
      )}
    />
  )
}

/**
 * Live `m:ss` while running, `12.3s` when finished, `…` before the stream
 * reports a start. Callers stop advancing `now` to freeze the timer.
 */
export function delegationTimeText(entry: LiveDelegation, now: number): string {
  if (entry.status === 'running') {
    if (entry.startedAt == null) return '…'
    return formatElapsed(now - entry.startedAt)
  }
  return entry.durationMs != null && entry.durationMs > 0 ? formatDuration(entry.durationMs) : ''
}
