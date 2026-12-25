import { useCallback, useEffect, useRef, useState, type KeyboardEvent } from 'react'
import { CheckCircle2, ChevronRight, ChevronUp, CircleMinus, XCircle } from 'lucide-react'
import { useTranslation } from '@/lib/i18n'
import { AgentListPopover } from './AgentListPopover'
import { cn } from '@/lib/utils'
import { sortDelegations } from '@/lib/delegations'
import type { LiveDelegation } from '@/hooks/useSessionDelegations'
import { DelegationStatusDot, delegationTimeText } from './delegationBits'

/** Chip width budget used to decide how many chips fit on the single row. */
export const DOCK_CHIP_SLOT = 174
const DOCK_MORE_SLOT = 48

export function visibleChipCount(width: number, total: number): number {
  if (width <= 0) return Math.min(total, 3)
  if (Math.floor((width + 6) / DOCK_CHIP_SLOT) >= total) return total
  return Math.max(1, Math.floor((width - DOCK_MORE_SLOT) / DOCK_CHIP_SLOT))
}

const RETENTION_MS = 60_000

interface DockProps {
  entries: LiveDelegation[]
  /** Agent currently shown in the detail view, if any. */
  selectedKey?: string
  onOpen: (key: string) => void
  onLocate: (key: string) => void
  now: number
  offline?: boolean
}

// Keep earlier turns visible during follow-up messages. A newer batch never
// extends a previous batch's deadline.
export function AgentDock(props: DockProps) {
  const batches = new Map<string, LiveDelegation[]>()
  for (const entry of props.entries) {
    const batch = batches.get(entry.batchId)
    if (batch) batch.push(entry)
    else batches.set(entry.batchId, [entry])
  }
  if (!batches.size) return null

  return (
    <div className="mb-2 max-h-32 divide-y divide-border/40 overflow-y-auto overscroll-contain rounded-xl border border-border/40 bg-card empty:hidden">
      {Array.from(batches, ([id, entries]) => {
        const running = entries.some((entry) => entry.status === 'running')
        const lastFinish = entries.reduce((last, entry) => Math.max(last, entry.finishedAt || 0), 0)
        // Never start a fresh minute for old history with no completion time.
        if (!running && !lastFinish) return null
        const deadline = running ? null : lastFinish + RETENTION_MS
        return (
          <DockBatch key={id + ':' + deadline} {...props} entries={entries} deadline={deadline} />
        )
      }).reverse()}
    </div>
  )
}

function DockBatch({ deadline, ...props }: DockProps & { deadline: number | null }) {
  const [expired, setExpired] = useState(() => deadline !== null && deadline <= Date.now())
  useEffect(() => {
    if (deadline === null || expired) return
    const timer = setTimeout(() => setExpired(true), Math.max(0, deadline - Date.now()))
    return () => clearTimeout(timer)
  }, [deadline, expired])
  return expired ? null : <BatchRow {...props} />
}

function BatchRow({ entries, selectedKey, onOpen, onLocate, now, offline }: DockProps) {
  const { t } = useTranslation()
  const chipsRef = useRef<HTMLDivElement | null>(null)
  const observerRef = useRef<ResizeObserver | null>(null)
  const [width, setWidth] = useState(0)

  // The chip row mounts and unmounts as the dock switches between its live
  // and summary forms, so measure through a callback ref.
  const measureChips = useCallback((node: HTMLDivElement | null) => {
    observerRef.current?.disconnect()
    observerRef.current = null
    chipsRef.current = node
    if (!node) return
    setWidth(node.clientWidth)
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(([entry]) => setWidth(entry.contentRect.width))
    observer.observe(node)
    observerRef.current = observer
  }, [])
  useEffect(() => () => observerRef.current?.disconnect(), [])

  const sorted = sortDelegations(entries)
  const running = sorted.filter((entry) => entry.status === 'running').length
  const listProps = { entries, onOpen, now, offline }

  if (running === 0) {
    const single = sorted.length === 1 ? sorted[0] : null
    const failed = sorted.filter((entry) => entry.status === 'failed').length
    const cancelled = sorted.filter((entry) => entry.status === 'cancelled').length
    const done = sorted.length - failed - cancelled
    const summary = (
      <button
        type="button"
        data-testid="agent-dock"
        onClick={single ? () => onOpen(single.key) : undefined}
        className="group flex h-10 w-full items-center gap-2 px-3 text-left text-xs text-muted-foreground transition-colors hover:bg-muted/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/20"
      >
        {failed > 0 ? (
          <XCircle className="h-3.5 w-3.5 shrink-0 text-destructive" aria-hidden="true" />
        ) : cancelled > 0 ? (
          <CircleMinus className="size-3.5 shrink-0" aria-hidden="true" />
        ) : (
          <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-success" aria-hidden="true" />
        )}
        <span className="min-w-0 truncate">
          {single ? (
            <>
              {single.label} · {t('common.' + single.status)}
            </>
          ) : (
            <>
              {t('chat.agents.batchSummary', { count: sorted.length })}
              {done > 0 && ` · ${t('chat.agents.doneCount', { count: done })}`}
              {failed > 0 && ` · ${t('chat.agents.failedCount', { count: failed })}`}
              {cancelled > 0 && ` · ${t('chat.agents.cancelledCount', { count: cancelled })}`}
            </>
          )}
        </span>
        <span className="ml-auto flex shrink-0 items-center gap-1 text-foreground/80">
          <span className="group-data-popup-open:hidden">
            {t(
              failed
                ? 'chat.agents.reason'
                : single && done
                  ? 'chat.agents.result'
                  : 'chat.agents.view'
            )}
          </span>
          {single ? (
            <ChevronRight className="size-3.5" />
          ) : (
            <>
              <span className="hidden group-data-popup-open:inline">
                {t('chat.agents.collapse')}
              </span>
              <ChevronUp className="size-3.5 group-data-popup-open:rotate-180" />
            </>
          )}
        </span>
      </button>
    )
    return single ? summary : <AgentListPopover {...listProps}>{summary}</AgentListPopover>
  }

  const visible = visibleChipCount(width, sorted.length)
  const shown = sorted.slice(0, visible)
  const hidden = sorted.length - shown.length

  // Arrow keys move between chips; Enter opens, Shift+Enter locates the card.
  const handleKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const chips = Array.from(chipsRef.current?.querySelectorAll<HTMLButtonElement>('button') ?? [])
    const index = chips.indexOf(document.activeElement as HTMLButtonElement)
    if (index < 0) return
    if (event.key === 'ArrowRight' || event.key === 'ArrowLeft') {
      event.preventDefault()
      const next =
        event.key === 'ArrowRight' ? Math.min(chips.length - 1, index + 1) : Math.max(0, index - 1)
      chips[next]?.focus()
    } else if (event.key === 'Enter' && event.shiftKey) {
      const key = chips[index]?.dataset.key
      if (key) {
        event.preventDefault()
        onLocate(key)
      }
    }
  }

  return (
    <div
      data-testid="agent-dock"
      role="toolbar"
      aria-label={t('chat.agents.dockLabel')}
      onKeyDown={handleKeyDown}
      className="group flex h-10 w-full items-center gap-2 pl-3 pr-2 motion-safe:animate-in motion-safe:fade-in motion-safe:slide-in-from-bottom-1 motion-safe:duration-150"
    >
      <span className="flex shrink-0 items-center gap-1.5 text-xs font-medium" role="status">
        <DelegationStatusDot status="running" pending={offline} />
        <span className="text-foreground/80">{t('chat.agents.running', { count: running })}</span>
        {offline && (
          <span className="text-[10px] font-normal text-muted-foreground">
            · {t('chat.agents.offline')}
          </span>
        )}
      </span>
      <span className="h-4 w-px shrink-0 bg-border/60" aria-hidden="true" />
      <div ref={measureChips} className="flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden">
        {shown.map((entry) => {
          const time = delegationTimeText(entry, now)
          return (
            <button
              key={entry.key}
              type="button"
              data-key={entry.key}
              onClick={() => onOpen(entry.key)}
              title={entry.task ? `${entry.label}\n${entry.task.slice(0, 80)}` : entry.label}
              aria-pressed={entry.key === selectedKey}
              className={cn(
                'flex h-7 max-w-[168px] shrink-0 items-center gap-1.5 rounded-full border px-2.5 text-[11px] transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/20',
                entry.status === 'running'
                  ? 'border-signal/20 bg-signal/5 hover:bg-signal/10'
                  : entry.status === 'done'
                    ? 'border-border/40 hover:bg-muted/60'
                    : 'border-destructive/20 bg-destructive/5 hover:bg-destructive/10',
                entry.key === selectedKey &&
                  'border-signal/50 shadow-[inset_0_-2px_0_var(--color-signal)]'
              )}
            >
              <DelegationStatusDot
                status={entry.status}
                pending={entry.status === 'running' && (offline || entry.startedAt == null)}
              />
              <span className="min-w-0 truncate font-medium text-foreground/90">{entry.label}</span>
              {time && (
                <span className="shrink-0 text-[10px] tabular-nums text-muted-foreground">
                  {time}
                </span>
              )}
            </button>
          )
        })}
        {hidden > 0 && (
          <AgentListPopover {...listProps}>
            <button
              type="button"
              aria-label={t('chat.agents.more', { count: hidden })}
              className="flex h-7 shrink-0 items-center rounded-full border border-border/40 px-2.5 text-[11px] font-medium text-muted-foreground hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/20"
            >
              +{hidden}
            </button>
          </AgentListPopover>
        )}
      </div>
    </div>
  )
}
