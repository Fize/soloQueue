import { useEffect, useMemo, useState } from 'react'
import { Crosshair, Users } from 'lucide-react'
import { useTranslation } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { sortDelegations, type DelegationStatus } from '@/lib/delegations'
import type { LiveDelegation } from '@/hooks/useSessionDelegations'
import { AgentEngine } from './AgentEngine'
import { DelegationTaskDetails } from '@/components/DelegationCard'
import { DelegationStreamPane } from './DelegationStreamPane'
import { DelegationStatusDot, delegationTimeText } from './delegationBits'

type Scope = 'turn' | 'all'

const GROUP_OF: Record<DelegationStatus, 'running' | 'failed' | 'done'> = {
  running: 'running',
  failed: 'failed',
  cancelled: 'failed',
  done: 'done',
}

const STATUS_TEXT: Record<DelegationStatus, string> = {
  running: 'common.running',
  done: 'common.done',
  failed: 'common.failed',
  cancelled: 'common.cancelled',
}

/** Default selection: the earliest running agent, else the most recent one. */
export function pickDelegation(sorted: LiveDelegation[], selectedKey: string): LiveDelegation | undefined {
  return sorted.find((entry) => entry.key === selectedKey) ?? sorted[0]
}

/**
 * Agents tab of the session inspector: every delegated agent of the turn (or
 * the whole chat) above the live stream of the selected one.
 */
export function AgentsInspector({
  sessionId,
  entries,
  selectedKey,
  onSelect,
  onLocate,
  now,
}: {
  sessionId: string
  entries: LiveDelegation[]
  selectedKey: string
  onSelect: (key: string) => void
  onLocate: (key: string) => void
  now: number
}) {
  const { t } = useTranslation()
  // null = automatic: this turn when it has agents and holds the selection, else the whole chat.
  const [scope, setScope] = useState<Scope | null>(null)
  // Opening an agent from elsewhere (dock, card) re-derives the scope so it is listed.
  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setScope(null)
  }, [selectedKey])

  const turnEntries = useMemo(() => entries.filter((entry) => entry.currentTurn), [entries])
  const selectedInTurn = !selectedKey || turnEntries.some((entry) => entry.key === selectedKey) || !entries.some((entry) => entry.key === selectedKey)
  const effectiveScope: Scope = scope ?? (turnEntries.length > 0 && selectedInTurn ? 'turn' : 'all')
  const sorted = useMemo(
    () => sortDelegations(effectiveScope === 'turn' ? turnEntries : entries) as LiveDelegation[],
    [effectiveScope, turnEntries, entries],
  )
  const selected = pickDelegation(sorted, selectedKey)

  const groups = (['running', 'failed', 'done'] as const)
    .map((group) => ({ group, items: sorted.filter((entry) => GROUP_OF[entry.status] === group) }))
    .filter(({ items }) => items.length > 0)
  const groupTitle = { running: 'chat.agents.groupRunning', failed: 'chat.agents.groupFailed', done: 'chat.agents.groupDone' }

  const scopeButton = (value: Scope, label: string) => (
    <button
      type="button"
      aria-pressed={effectiveScope === value}
      onClick={() => setScope(value)}
      className={cn(
        'h-6 rounded-md px-2 text-[11px] font-medium transition-colors',
        effectiveScope === value
          ? 'bg-primary/10 text-primary'
          : 'text-muted-foreground hover:bg-foreground/5 hover:text-foreground',
      )}
    >
      {label}
    </button>
  )

  return (
    <div className="flex h-full min-h-0 flex-col" data-testid="agents-inspector">
      <div className="flex h-9 shrink-0 items-center gap-1 border-b border-border/40 px-3" role="group">
        {scopeButton('turn', t('chat.agents.scopeTurn'))}
        {scopeButton('all', t('chat.agents.scopeAll'))}
      </div>

      {sorted.length === 0 ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-3 px-6 text-center text-xs text-muted-foreground">
          <Users className="h-5 w-5 text-muted-foreground/50" aria-hidden="true" />
          {effectiveScope === 'turn' && entries.length > 0 ? (
            <>
              <p>{t('chat.agents.emptyTurn')}</p>
              <button
                type="button"
                onClick={() => setScope('all')}
                className="h-7 rounded-md border border-border px-3 text-xs text-foreground hover:bg-muted/50"
              >
                {t('chat.agents.showAll')}
              </button>
            </>
          ) : (
            <p className="max-w-[260px] leading-relaxed">{t('chat.agents.emptyAll')}</p>
          )}
        </div>
      ) : (
        <>
          <div className="max-h-[40%] shrink-0 overflow-y-auto border-b border-border/40 py-1" role="listbox" aria-label={t('chat.agents.dockLabel')}>
            {groups.map(({ group, items }) => (
              <div key={group} role="group" aria-label={t(groupTitle[group])}>
                <div className="flex h-6 items-center px-3 text-[10px] font-medium uppercase tracking-wide text-muted-foreground/60">
                  {t(groupTitle[group])}
                </div>
                {items.map((entry) => {
                  const active = entry.key === selected?.key
                  return (
                    <div
                      key={entry.key}
                      className={cn(
                        'group flex h-9 items-center border-l-2 pr-1 transition-colors',
                        active ? 'border-signal bg-muted/50' : 'border-transparent hover:bg-muted/30',
                      )}
                    >
                      <button
                        type="button"
                        role="option"
                        aria-selected={active}
                        onClick={() => onSelect(entry.key)}
                        className="flex h-full min-w-0 flex-1 items-center gap-2 pl-2.5 text-left outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary/20"
                      >
                        <DelegationStatusDot status={entry.status} pending={entry.status === 'running' && entry.startedAt == null} />
                        <span className="shrink-0 max-w-[45%] truncate text-xs font-semibold text-foreground/90">{entry.label}</span>
                        <span className="min-w-0 flex-1 truncate text-[11px] text-muted-foreground/60">{entry.task}</span>
                        <span className="shrink-0 text-[10px] tabular-nums text-muted-foreground">{delegationTimeText(entry, now)}</span>
                      </button>
                      <button
                        type="button"
                        onClick={() => onLocate(entry.key)}
                        title={t('chat.agents.locate')}
                        aria-label={`${t('chat.agents.locate')}: ${entry.label}`}
                        className="ml-1 rounded p-1 text-muted-foreground/60 opacity-0 transition-opacity hover:bg-foreground/5 hover:text-foreground focus-visible:opacity-100 group-hover:opacity-100"
                      >
                        <Crosshair className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  )
                })}
              </div>
            ))}
          </div>

          {selected && (
            <div className="flex min-h-0 flex-1 flex-col">
              <div className="flex h-10 shrink-0 items-center gap-2 px-3">
                <DelegationStatusDot status={selected.status} pending={selected.status === 'running' && selected.startedAt == null} />
                <span className="min-w-0 flex-1 truncate text-xs font-semibold" title={selected.label}>
                  {selected.label}
                  <AgentEngine instanceId={selected.agentInstanceId} />
                </span>
                <span className="shrink-0 text-[10px] tabular-nums text-muted-foreground">
                  {t(STATUS_TEXT[selected.status])}
                  {delegationTimeText(selected, now) && ` · ${delegationTimeText(selected, now)}`}
                </span>
                <button
                  type="button"
                  onClick={() => onLocate(selected.key)}
                  title={t('chat.agents.locate')}
                  aria-label={t('chat.agents.locate')}
                  className="shrink-0 rounded-md p-1.5 text-muted-foreground hover:bg-foreground/5 hover:text-foreground"
                >
                  <Crosshair className="h-3.5 w-3.5" aria-hidden="true" />
                </button>
              </div>
              <div className="mx-3 mb-2 shrink-0 empty:hidden">
                <DelegationTaskDetails task={selected.task} />
              </div>
              <DelegationStreamPane
                key={selected.key}
                className="flex-1 px-3 pb-3"
                sessionId={sessionId}
                requestId={selected.requestId}
                callId={selected.callId}
                dispatchId={selected.dispatchId}
                agentInstanceId={selected.agentInstanceId}
                running={selected.status === 'running'}
                result={selected.result}
                error={selected.error}
              />
            </div>
          )}
        </>
      )}
    </div>
  )
}
