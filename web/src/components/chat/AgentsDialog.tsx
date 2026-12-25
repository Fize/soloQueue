import { Crosshair, PanelRightOpen } from 'lucide-react'
import { useTranslation } from '@/lib/i18n'
import type { LiveDelegation } from '@/hooks/useSessionDelegations'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { DelegationTaskDetails } from '@/components/DelegationCard'
import { AgentEngine } from './AgentEngine'
import { DelegationStreamPane } from './DelegationStreamPane'
import { DelegationStatusDot, delegationTimeText } from './delegationBits'

interface DetailProps {
  sessionId?: string | null
  entry: LiveDelegation
  onLocate: (key: string) => void
  now: number
  offline: boolean
  onSide?: (key: string) => void
}

export function AgentDetail({ sessionId, entry, onLocate, now, offline, onSide }: DetailProps) {
  const { t } = useTranslation()
  const running = entry.status === 'running'
  const time = delegationTimeText(entry, now)
  const action = 'flex h-7 items-center gap-1 rounded-md px-2 hover:bg-muted hover:text-foreground'
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center gap-1 text-xs text-muted-foreground">
        <span className="mr-auto flex items-center gap-1.5 tabular-nums" role="status">
          <DelegationStatusDot
            status={entry.status}
            pending={running && (offline || entry.startedAt == null)}
          />
          {t('common.' + entry.status)}
          {time && ' · ' + time}
          {running && offline && ' · ' + t('chat.agents.offline')}
        </span>
        <button type="button" onClick={() => onLocate(entry.key)} className={action}>
          <Crosshair className="size-3.5" />
          {t('chat.agents.locate')}
        </button>
        {onSide && (
          <button type="button" onClick={() => onSide(entry.key)} className={action}>
            <PanelRightOpen className="size-3.5" />
            {t('chat.agents.side')}
          </button>
        )}
      </div>
      <DelegationTaskDetails key={'task-' + entry.key} task={entry.task} />
      <DelegationStreamPane
        key={entry.key}
        sessionId={sessionId}
        requestId={entry.requestId}
        callId={entry.callId}
        dispatchId={entry.dispatchId}
        agentInstanceId={entry.agentInstanceId}
        running={running}
        result={entry.result}
        error={entry.error}
      />
    </>
  )
}

export function AgentsDialog({
  entry,
  onClose,
  ...props
}: Omit<DetailProps, 'entry'> & {
  entry?: LiveDelegation
  onClose: () => void
}) {
  const { t } = useTranslation()
  return (
    <Dialog open={!!entry} onOpenChange={(open) => !open && onClose()}>
      {entry && (
        <DialogContent
          size="xl"
          className="flex max-h-[85vh] flex-col gap-3 overflow-hidden sm:max-h-[85vh]"
        >
          <DialogHeader className="shrink-0 pr-8">
            <DialogTitle className="truncate">
              {entry.label}
              <AgentEngine instanceId={entry.agentInstanceId} />
            </DialogTitle>
            <DialogDescription className="sr-only">{t('chat.agents.dockLabel')}</DialogDescription>
          </DialogHeader>
          <AgentDetail entry={entry} {...props} />
        </DialogContent>
      )}
    </Dialog>
  )
}
