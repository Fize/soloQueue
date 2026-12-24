import { Crosshair } from 'lucide-react'
import { useTranslation } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { sortDelegations } from '@/lib/delegations'
import type { LiveDelegation } from '@/hooks/useSessionDelegations'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { DelegationTaskDetails } from '@/components/DelegationCard'
import { AgentEngine } from './AgentEngine'
import { DelegationStreamPane } from './DelegationStreamPane'
import { DelegationStatusDot, delegationTimeText } from './delegationBits'

/**
 * Where the session has no inspector to show agents in (general chat, design
 * mode, phone width), one dialog shows the selected agent's stream and a
 * switcher across the other agents of the same turn.
 */
export function AgentsDialog({
  sessionId,
  entries,
  selectedKey,
  onSelect,
  onClose,
  onLocate,
  now,
}: {
  sessionId?: string | null
  entries: LiveDelegation[]
  selectedKey: string | null
  onSelect: (key: string) => void
  onClose: () => void
  onLocate: (key: string) => void
  now: number
}) {
  const { t } = useTranslation()
  const selected = selectedKey ? entries.find((entry) => entry.key === selectedKey) : undefined
  const peers = selected
    ? (sortDelegations(entries.filter((entry) => entry.currentTurn === selected.currentTurn)) as LiveDelegation[])
    : []

  return (
    <Dialog open={!!selected} onOpenChange={(open) => !open && onClose()}>
      {selected && (
        <DialogContent size="xl" className="max-h-[85vh] flex flex-col overflow-hidden">
          <DialogHeader className="shrink-0 pr-8">
            <DialogTitle>{selected.label}<AgentEngine instanceId={selected.agentInstanceId} /></DialogTitle>
            <DialogDescription className="min-w-0 truncate">
              {(selected.task || selected.label).replace(/\s+/g, ' ')}
            </DialogDescription>
          </DialogHeader>
          {peers.length > 1 && (
            <div className="flex shrink-0 gap-1.5 overflow-x-auto pb-1" role="tablist" aria-label={t('chat.agents.dockLabel')}>
              {peers.map((entry) => (
                <button
                  key={entry.key}
                  type="button"
                  role="tab"
                  aria-selected={entry.key === selected.key}
                  onClick={() => onSelect(entry.key)}
                  className={cn(
                    'flex h-7 max-w-[160px] shrink-0 items-center gap-1.5 rounded-full border px-2.5 text-[11px] transition-colors',
                    entry.key === selected.key ? 'border-signal/50 bg-signal/10' : 'border-border/40 hover:bg-muted/60',
                  )}
                >
                  <DelegationStatusDot status={entry.status} pending={entry.status === 'running' && entry.startedAt == null} />
                  <span className="min-w-0 truncate font-medium">{entry.label}</span>
                  <span className="shrink-0 text-[10px] tabular-nums text-muted-foreground">{delegationTimeText(entry, now)}</span>
                </button>
              ))}
            </div>
          )}
          <div className="flex shrink-0 items-start gap-2">
            <div className="min-w-0 flex-1 empty:hidden">
              <DelegationTaskDetails task={selected.task} />
            </div>
            <button
              type="button"
              onClick={() => onLocate(selected.key)}
              className="ml-auto flex h-8 shrink-0 items-center gap-1 rounded-md px-2 text-[11px] text-muted-foreground hover:bg-foreground/5 hover:text-foreground"
            >
              <Crosshair className="h-3.5 w-3.5" aria-hidden="true" />
              {t('chat.agents.locate')}
            </button>
          </div>
          <DelegationStreamPane
            key={selected.key}
            sessionId={sessionId}
            requestId={selected.requestId}
            callId={selected.callId}
            dispatchId={selected.dispatchId}
            agentInstanceId={selected.agentInstanceId}
            running={selected.status === 'running'}
            result={selected.result}
            error={selected.error}
          />
        </DialogContent>
      )}
    </Dialog>
  )
}
