import type { ReactNode } from 'react'
import { Bell, Check, Copy, Edit, History, RotateCcw, Trash2 } from 'lucide-react'
import type { CronTask } from '@/types'
import { Switch } from '@/components/ui/switch'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { useTranslation } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import type { TaskKind } from '@/lib/cron-schedule'
import { useScheduleFormat } from './useScheduleFormat'

// ─── Shared pieces ──────────────────────────────────────────────────────────

type Status = CronTask['status']

const STATUS_STYLE: Record<Status, { dot: string; pill: string }> = {
  active: {
    dot: 'bg-[var(--success)]',
    pill: 'bg-[var(--success)]/10 text-[var(--success)] border-[var(--success)]/20',
  },
  running: {
    dot: 'bg-[var(--color-signal)] animate-pulse',
    pill: 'bg-[var(--color-signal)]/10 text-[var(--color-signal)] border-[var(--color-signal)]/20',
  },
  paused: {
    dot: 'bg-muted-foreground',
    pill: 'bg-muted-foreground/10 text-muted-foreground border-muted-foreground/20',
  },
  completed: {
    dot: 'bg-info',
    pill: 'bg-info/10 text-info border-info/20',
  },
  failed: {
    dot: 'bg-destructive',
    pill: 'bg-destructive/10 text-destructive border-destructive/20',
  },
}

export function StatusPill({ status, kind }: { status: Status; kind: TaskKind }) {
  const { t } = useTranslation()
  const style = STATUS_STYLE[status] ?? STATUS_STYLE.paused
  // An active one-time reminder is waiting to fire, not "enabled".
  const label = status === 'active' && kind === 'oneTime' ? t('cron.statusPending') : t(`cron.status_${status}`)
  return (
    <span
      className={cn(
        'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border px-2 py-0.5 text-[10px] font-medium',
        style.pill
      )}
    >
      <span className={cn('h-1.5 w-1.5 shrink-0 rounded-full', style.dot)} />
      {label}
    </span>
  )
}

function IconAction({
  label,
  onClick,
  danger,
  children,
}: {
  label: string
  onClick: () => void
  danger?: boolean
  children: ReactNode
}) {
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            type="button"
            onClick={onClick}
            aria-label={label}
            className={cn(
              'rounded-md p-1.5 text-muted-foreground transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50',
              danger ? 'hover:bg-destructive/10 hover:text-destructive' : 'hover:bg-muted hover:text-foreground'
            )}
          >
            {children}
          </button>
        }
      />
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}

export interface RowHandlers {
  onToggle: (task: CronTask) => void
  onEdit: (task: CronTask) => void
  onReschedule: (task: CronTask) => void
  onDelete: (task: CronTask) => void
  onViewHistory: (task: CronTask) => void
  onCopyId: (id: string) => void
}

interface TableProps extends RowHandlers {
  tasks: CronTask[]
  copiedId: string | null
  togglingIds: Set<string>
  highlightId: string | null
  agentLabel: (task: CronTask) => string
  modelLabel: (task: CronTask) => string
  now: Date
}

function RowActions({
  task,
  copiedId,
  handlers,
  reschedule,
}: {
  task: CronTask
  copiedId: string | null
  handlers: RowHandlers
  reschedule?: boolean
}) {
  const { t } = useTranslation()
  return (
    <div className="flex items-center justify-end gap-0.5">
      {reschedule && (
        <button
          type="button"
          onClick={() => handlers.onReschedule(task)}
          className="mr-1 inline-flex h-7 items-center gap-1 rounded-md border border-border/60 px-2 text-[11px] font-medium text-foreground transition-colors hover:border-primary/40 hover:bg-primary/10 hover:text-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
        >
          <RotateCcw className="h-3 w-3" />
          {t('cron.reschedule')}
        </button>
      )}
      <IconAction label={t('cron.viewHistory')} onClick={() => handlers.onViewHistory(task)}>
        <History className="h-3.5 w-3.5" />
      </IconAction>
      {!reschedule && (
        <IconAction label={t('cron.editTaskTooltip')} onClick={() => handlers.onEdit(task)}>
          <Edit className="h-3.5 w-3.5" />
        </IconAction>
      )}
      <IconAction
        label={copiedId === task.id ? t('cron.copied') : `${t('cron.copyId')}: ${task.id}`}
        onClick={() => handlers.onCopyId(task.id)}
      >
        {copiedId === task.id ? (
          <Check className="h-3.5 w-3.5 text-[var(--success)]" />
        ) : (
          <Copy className="h-3.5 w-3.5" />
        )}
      </IconAction>
      <IconAction label={t('cron.deleteTaskTooltip')} onClick={() => handlers.onDelete(task)} danger>
        <Trash2 className="h-3.5 w-3.5" />
      </IconAction>
    </div>
  )
}

function ToggleCell({ task, toggling, onToggle }: { task: CronTask; toggling: boolean; onToggle: (t: CronTask) => void }) {
  const { t } = useTranslation()
  const isOn = task.status === 'active' || task.status === 'running'
  const locked = task.status === 'running' || task.status === 'completed'
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Switch
            id={`cron-switch-${task.id}`}
            aria-label={isOn ? t('cron.clickToPause') : t('cron.clickToActivate')}
            checked={isOn}
            onCheckedChange={() => onToggle(task)}
            disabled={locked || toggling}
          />
        }
      />
      <TooltipContent>
        {task.status === 'running'
          ? t('cron.runningLocked')
          : isOn
            ? t('cron.clickToPause')
            : t('cron.clickToActivate')}
      </TooltipContent>
    </Tooltip>
  )
}

function TaskCell({ task }: { task: CronTask }) {
  const { t } = useTranslation()
  return (
    <div className="min-w-0">
      <div className="flex min-w-0 items-center gap-1.5">
        <span className="truncate text-sm font-medium text-foreground" title={task.title}>
          {task.title}
        </span>
        {task.notify && (
          <span className="shrink-0" role="img" aria-label={t('cron.notifyOn')} title={t('cron.notifyOn')}>
            <Bell className="h-3 w-3 text-muted-foreground" aria-hidden />
          </span>
        )}
      </div>
      <div className="truncate text-[11px] text-muted-foreground" title={task.instruction}>
        {task.instruction}
      </div>
    </div>
  )
}

function AssigneeCell({ agent, model }: { agent: string; model: string }) {
  return (
    <div className="min-w-0">
      <div className="truncate text-xs text-foreground">{agent}</div>
      <div className="truncate text-[11px] text-muted-foreground" title={model}>
        {model}
      </div>
    </div>
  )
}

function TimeCell({
  value,
  now,
  emphasize,
  fallback,
}: {
  value?: string
  now: Date
  emphasize?: boolean
  fallback?: string
}) {
  const { formatAbsolute, formatRelative } = useScheduleFormat()
  if (!value) return <span className="text-xs text-muted-foreground/60">{fallback ?? '—'}</span>
  const d = new Date(value)
  const soon = d.getTime() - now.getTime() < 60 * 60_000 && d.getTime() >= now.getTime() - 60_000
  return (
    <div className="whitespace-nowrap">
      <div className={cn('text-xs tabular-nums', emphasize ? 'font-medium text-foreground' : 'text-foreground')}>
        {formatAbsolute(d)}
      </div>
      <div className={cn('text-[11px]', soon ? 'text-primary' : 'text-muted-foreground')}>
        {formatRelative(d, now)}
      </div>
    </div>
  )
}

const TH = 'px-3 py-2 font-medium whitespace-nowrap'
const TD = 'px-3 py-2.5 align-middle'

function TableShell({ head, children, minWidth }: { head: ReactNode; children: ReactNode; minWidth: string }) {
  return (
    <div className="overflow-x-auto rounded-xl border border-border/50 bg-card/40">
      <table className={cn('w-full table-fixed text-left text-xs', minWidth)}>
        <thead className="border-b border-border text-[10px] uppercase tracking-wider text-muted-foreground">
          {head}
        </thead>
        <tbody className="divide-y divide-border/70">{children}</tbody>
      </table>
    </div>
  )
}

function rowClass(task: CronTask, highlightId: string | null, muted?: boolean) {
  return cn(
    'transition-colors duration-700 hover:bg-muted/30',
    highlightId === task.id && 'bg-primary/10',
    muted && 'opacity-70'
  )
}

// ─── Recurring ──────────────────────────────────────────────────────────────

export function RecurringTable(props: TableProps) {
  const { t } = useTranslation()
  const { describeExpression } = useScheduleFormat()
  const { tasks, copiedId, togglingIds, highlightId, agentLabel, modelLabel, now } = props
  return (
    <TableShell
      minWidth="min-w-[720px]"
      head={
        <tr>
          <th className={cn(TH, 'w-14')}>
            <span className="sr-only">{t('cron.colEnabled')}</span>
          </th>
          <th className={TH}>{t('cron.colTask')}</th>
          <th className={cn(TH, 'w-36')}>{t('cron.colSchedule')}</th>
          <th className={cn(TH, 'w-32')}>{t('cron.colNextRun')}</th>
          <th className={cn(TH, 'hidden w-32 xl:table-cell')}>{t('cron.colLastRun')}</th>
          <th className={cn(TH, 'hidden w-40 md:table-cell')}>{t('cron.colAssignee')}</th>
          <th className={cn(TH, 'w-20')}>{t('cron.colStatus')}</th>
          <th className={cn(TH, 'w-36 text-right')}>
            <span className="sr-only">{t('cron.colActions')}</span>
          </th>
        </tr>
      }
    >
      {tasks.map((task) => {
        const description = describeExpression(task.expression)
        const scheduled = task.status === 'active' || task.status === 'running'
        return (
          <tr key={task.id} data-task-id={task.id} className={rowClass(task, highlightId)}>
            <td className={TD}>
              <ToggleCell task={task} toggling={togglingIds.has(task.id)} onToggle={props.onToggle} />
            </td>
            <td className={TD}>
              <TaskCell task={task} />
            </td>
            <td className={TD}>
              <div className="min-w-0">
                <div className="truncate text-xs text-foreground">{description ?? t('cron.customSchedule')}</div>
                <div className="truncate font-mono text-[10px] text-muted-foreground/80" title={task.expression}>
                  {task.expression}
                </div>
              </div>
            </td>
            <td className={TD}>
              {scheduled ? (
                <TimeCell value={task.next_run_at} now={now} emphasize />
              ) : (
                <span className="text-xs text-muted-foreground/60">—</span>
              )}
            </td>
            <td className={cn(TD, 'hidden xl:table-cell')}>
              <TimeCell value={task.last_run_at} now={now} fallback={t('cron.neverRun')} />
            </td>
            <td className={cn(TD, 'hidden md:table-cell')}>
              <AssigneeCell agent={agentLabel(task)} model={modelLabel(task)} />
            </td>
            <td className={TD}>
              <StatusPill status={task.status} kind="recurring" />
            </td>
            <td className={TD}>
              <RowActions task={task} copiedId={copiedId} handlers={props} />
            </td>
          </tr>
        )
      })}
    </TableShell>
  )
}

// ─── One-time ───────────────────────────────────────────────────────────────

/** Upcoming one-time reminders (active / paused / running), soonest first. */
export function UpcomingTable(props: TableProps) {
  const { t } = useTranslation()
  const { tasks, copiedId, togglingIds, highlightId, agentLabel, modelLabel, now } = props
  return (
    <TableShell
      minWidth="min-w-[600px]"
      head={
        <tr>
          <th className={cn(TH, 'w-14')}>
            <span className="sr-only">{t('cron.colEnabled')}</span>
          </th>
          <th className={cn(TH, 'w-40')}>{t('cron.colRunAt')}</th>
          <th className={TH}>{t('cron.colTask')}</th>
          <th className={cn(TH, 'hidden w-48 md:table-cell')}>{t('cron.colAssignee')}</th>
          <th className={cn(TH, 'w-24')}>{t('cron.colStatus')}</th>
          <th className={cn(TH, 'w-36 text-right')}>
            <span className="sr-only">{t('cron.colActions')}</span>
          </th>
        </tr>
      }
    >
      {tasks.map((task) => (
        <tr key={task.id} data-task-id={task.id} className={rowClass(task, highlightId, task.status === 'paused')}>
          <td className={TD}>
            <ToggleCell task={task} toggling={togglingIds.has(task.id)} onToggle={props.onToggle} />
          </td>
          <td className={TD}>
            <TimeCell value={task.next_run_at} now={now} emphasize />
          </td>
          <td className={TD}>
            <TaskCell task={task} />
          </td>
          <td className={cn(TD, 'hidden md:table-cell')}>
            <AssigneeCell agent={agentLabel(task)} model={modelLabel(task)} />
          </td>
          <td className={TD}>
            <StatusPill status={task.status} kind="oneTime" />
          </td>
          <td className={TD}>
            <RowActions task={task} copiedId={copiedId} handlers={props} />
          </td>
        </tr>
      ))}
    </TableShell>
  )
}

/** Finished one-time reminders (completed / failed), most recent first. */
export function FinishedTable(props: TableProps) {
  const { t } = useTranslation()
  const { tasks, copiedId, highlightId, agentLabel, modelLabel, now } = props
  return (
    <TableShell
      minWidth="min-w-[600px]"
      head={
        <tr>
          <th className={cn(TH, 'w-40')}>{t('cron.colRanAt')}</th>
          <th className={TH}>{t('cron.colTask')}</th>
          <th className={cn(TH, 'hidden w-48 md:table-cell')}>{t('cron.colAssignee')}</th>
          <th className={cn(TH, 'w-24')}>{t('cron.colResult')}</th>
          <th className={cn(TH, 'w-52 text-right')}>
            <span className="sr-only">{t('cron.colActions')}</span>
          </th>
        </tr>
      }
    >
      {tasks.map((task) => (
        <tr key={task.id} data-task-id={task.id} className={rowClass(task, highlightId)}>
          <td className={TD}>
            <TimeCell value={task.last_run_at || task.next_run_at} now={now} />
          </td>
          <td className={TD}>
            <TaskCell task={task} />
          </td>
          <td className={cn(TD, 'hidden md:table-cell')}>
            <AssigneeCell agent={agentLabel(task)} model={modelLabel(task)} />
          </td>
          <td className={TD}>
            <StatusPill status={task.status} kind="oneTime" />
          </td>
          <td className={TD}>
            <RowActions task={task} copiedId={copiedId} handlers={props} reschedule />
          </td>
        </tr>
      ))}
    </TableShell>
  )
}

// ─── Skeleton ───────────────────────────────────────────────────────────────

export function TableSkeleton({ rows = 4 }: { rows?: number }) {
  return (
    <div className="overflow-hidden rounded-xl border border-border/50 bg-card/40" aria-busy="true">
      <div className="h-8 border-b border-border bg-muted/10" />
      <div className="divide-y divide-border/70">
        {Array.from({ length: rows }).map((_, i) => (
          <div key={i} className="flex animate-pulse items-center gap-4 px-3 py-3">
            <div className="h-5 w-9 rounded-full bg-muted/60" />
            <div className="flex-1 space-y-1.5">
              <div className="h-3.5 w-40 rounded bg-muted/60" />
              <div className="h-3 w-64 max-w-full rounded bg-muted/40" />
            </div>
            <div className="hidden h-3.5 w-24 rounded bg-muted/40 sm:block" />
            <div className="h-5 w-14 rounded-full bg-muted/40" />
          </div>
        ))}
      </div>
    </div>
  )
}
