import { useTranslation } from '@/lib/i18n'
import { useEffect, useState } from 'react'
import { Loader2, CheckCircle2, XCircle, ExternalLink } from 'lucide-react'
import { cn } from '@/lib/utils'
import { useChatStore } from '@/stores/chatStore'
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogDescription } from '@/components/ui/dialog'
import { AgentEngine } from '@/components/chat/AgentEngine'
import { DelegationStreamPane } from '@/components/chat/DelegationStreamPane'
import { REVEAL_HIGHLIGHT_MS, useDelegationFocus } from '@/components/chat/delegationFocus'
import { CANCELLED_BY_USER, delegationTargetName, delegationTask } from '@/lib/delegations'

export function DelegationCard({
  name,
  args,
  callId,
  done,
  result,
  error,
  durationMs,
  agentInstanceId,
  requestId,
  dispatchId,
}: {
  name: string
  args: string
  callId: string
  done: boolean
  result?: string
  error?: string
  durationMs?: number
  agentInstanceId?: string
  requestId?: string
  dispatchId?: string
}) {
  const [modalOpen, setModalOpen] = useState(false)
  const activeSessionId = useChatStore((state) => state.activeSessionId)
  const requestSessionId = useChatStore((state) => requestId ? state.activeRequests[requestId]?.sessionId : undefined)
  const sessionId = requestSessionId || activeSessionId
  const focus = useDelegationFocus()
  const delegationKey = dispatchId || callId

  const { t } = useTranslation()

  const cleanName = delegationTargetName(name, args)
  const taskText = delegationTask(args)

  const running = !done
  const cancelled = done && error === CANCELLED_BY_USER

  // Highlight briefly when the user asks to locate this card.
  const reveal = focus?.reveal
  const revealed = reveal?.key === delegationKey ? reveal.nonce : null
  const [highlightNonce, setHighlightNonce] = useState<number | null>(null)
  useEffect(() => {
    if (revealed == null) return
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setHighlightNonce(revealed)
    const timer = setTimeout(() => setHighlightNonce(null), REVEAL_HIGHLIGHT_MS)
    return () => clearTimeout(timer)
  }, [revealed])

  const handleOpen = () => {
    if (focus) focus.open(delegationKey)
    else setModalOpen(true)
  }

  return (
    <>
      <div className="my-1.5" data-delegation-key={delegationKey}>
        <button
          onClick={handleOpen}
          className={cn(
            'group relative flex w-full cursor-pointer items-center gap-3 rounded-[12px] border p-2.5 text-left transition-all duration-200 ease-out outline-none hover:shadow-sm focus-visible:ring-2 focus-visible:ring-primary/20',
            running
              ? 'border-signal/20 bg-signal/5 hover:border-signal/30'
              : error
                ? 'border-destructive/20 bg-destructive/5 hover:border-destructive/30'
                : 'border-border/40 bg-card hover:border-border/60 hover:bg-muted/40',
            highlightNonce != null && 'ring-2 ring-signal/40',
          )}
        >
          {/* Subtle pulse for running state */}
          {running && (
            <div className="absolute inset-0 rounded-[12px] ring-1 ring-inset ring-signal/10 animate-pulse pointer-events-none" />
          )}

          {/* Icon */}
          <div
            className={cn(
              'flex h-7 w-7 shrink-0 items-center justify-center rounded-full border shadow-sm transition-colors',
              running
                ? 'border-signal/20 bg-background text-signal'
                : error
                  ? 'border-destructive/20 bg-destructive/10 text-destructive'
                  : 'border-success/20 bg-success/10 text-success'
            )}
          >
            {running ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
            ) : error ? (
              <XCircle className="h-3.5 w-3.5" />
            ) : (
              <CheckCircle2 className="h-3.5 w-3.5" />
            )}
          </div>

          {/* Content */}
          <div className="flex min-w-0 flex-1 flex-col justify-center gap-0.5">
            <div className="flex items-center gap-2">
              <span className="truncate text-xs font-semibold text-foreground/90">
                {cleanName}
              </span>
              <div className="flex items-center gap-1.5 shrink-0">
                <span
                  className={cn(
                    'text-[10px] font-medium tracking-wide',
                    running
                      ? 'text-signal/80'
                      : error
                        ? 'text-destructive/80'
                        : 'text-success/80'
                  )}
                >
                  {running
                    ? t('common.running')
                    : cancelled
                      ? t('common.cancelled')
                      : error
                        ? t('common.failed')
                        : t('common.done')}
                </span>
                <ExternalLink className="h-3 w-3 text-muted-foreground/40 opacity-0 transition-opacity group-hover:opacity-100" />
              </div>
            </div>
            {taskText && (
              <p className="truncate text-[11px] text-muted-foreground/60">{taskText}</p>
            )}
          </div>

          {/* Duration */}
          {durationMs != null && durationMs > 0 && !running && (
            <span className="shrink-0 text-[10px] font-medium tabular-nums text-muted-foreground/40">
              {(durationMs / 1000).toFixed(1)}s
            </span>
          )}
        </button>
      </div>

      {!focus && (
        <Dialog open={modalOpen} onOpenChange={setModalOpen}>
          <DialogContent size="xl" className="max-h-[85vh] flex flex-col overflow-hidden">
            <DialogHeader className="shrink-0 pr-8">
              <DialogTitle>{cleanName}<AgentEngine instanceId={agentInstanceId} /></DialogTitle>
              <DialogDescription className="min-w-0 truncate">
                {(taskText || cleanName).replace(/\s+/g, ' ')}
              </DialogDescription>
            </DialogHeader>
            <DelegationTaskDetails task={taskText} />
            {modalOpen && (
              <DelegationStreamPane
                sessionId={sessionId}
                requestId={requestId}
                callId={callId}
                dispatchId={dispatchId}
                agentInstanceId={agentInstanceId}
                running={running}
                result={result}
                error={error}
              />
            )}
          </DialogContent>
        </Dialog>
      )}
    </>
  )
}

/** Collapsible full task text, pinned above the scrolling stream. */
export function DelegationTaskDetails({ task }: { task: string }) {
  const { t } = useTranslation()
  if (!task) return null
  return (
    <details className="shrink-0 rounded-md border border-border/40 text-xs">
      <summary className="cursor-pointer px-3 py-2 text-muted-foreground">{t('observability.taskDescription')}</summary>
      <div tabIndex={0} className="max-h-[35vh] overflow-y-auto whitespace-pre-wrap break-words border-t border-border/40 px-3 py-2 text-muted-foreground">{task}</div>
    </details>
  )
}
