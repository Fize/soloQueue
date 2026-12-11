import { useEffect, useMemo, useRef, useState } from 'react'
import { listCronTasks, updateCronTask, deleteCronTask, getTeams, getModelRoutes, listModels, listProviders } from '@/lib/api'
import type { CronTask, LLMModel, LLMProvider } from '@/types'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@/components/ui/tooltip'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { GlassCard } from '@/components/ui/glass-card'
import { useTranslation } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { taskKind, type TaskKind } from '@/lib/cron-schedule'
import { CronHistoryDialog } from '@/components/CronHistoryDialog'
import { resolveRouteModel } from '@/components/model-select/ModelSelectPanel'
import {
  CronTaskDialog,
  L1_VALUE,
  findEnabledModel,
  taskModelRef,
  type DialogMode,
} from '@/components/cron/CronTaskDialog'
import { FinishedTable, RecurringTable, TableSkeleton, UpcomingTable } from '@/components/cron/CronTaskTables'
import { toast } from 'sonner'
import { AlarmClock, AlertCircle, ChevronRight, Clock, Plus, RefreshCw, Repeat, Search } from 'lucide-react'

const TAB_KEY = 'soloqueue.cron.tab'

function readStoredTab(): TaskKind | null {
  try {
    const v = localStorage.getItem(TAB_KEY)
    return v === 'oneTime' || v === 'recurring' ? v : null
  } catch {
    return null
  }
}

const STATUS_ORDER: Record<CronTask['status'], number> = { running: 0, active: 1, failed: 2, paused: 3, completed: 4 }

function byTime(field: 'next_run_at' | 'last_run_at', dir: 1 | -1) {
  return (a: CronTask, b: CronTask) =>
    dir * (new Date(a[field] || a.next_run_at).getTime() - new Date(b[field] || b.next_run_at).getTime())
}

export function CronPage() {
  const { t } = useTranslation()
  const assistantOption = { value: L1_VALUE, label: t('sidebar.assistant') }

  const [tasks, setTasks] = useState<CronTask[]>([])
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState(false)
  const [searchQuery, setSearchQuery] = useState('')
  const [tab, setTab] = useState<TaskKind | null>(readStoredTab)
  const [finishedOpen, setFinishedOpen] = useState(false)
  const [now, setNow] = useState(() => new Date())

  const [dialogOpen, setDialogOpen] = useState(false)
  const [dialogMode, setDialogMode] = useState<DialogMode>({ type: 'create', kind: 'recurring' })
  /** Bumped on every open so the dialog remounts with a fresh form. */
  const [dialogKey, setDialogKey] = useState(0)
  const [deleteTarget, setDeleteTarget] = useState<CronTask | null>(null)
  const [copiedId, setCopiedId] = useState<string | null>(null)
  const [historyTask, setHistoryTask] = useState<CronTask | null>(null)
  const [togglingIds, setTogglingIds] = useState<Set<string>>(new Set())
  const [highlightId, setHighlightId] = useState<string | null>(null)

  const [teamOptions, setTeamOptions] = useState<{ value: string; label: string }[]>([assistantOption])
  const [defaultRef, setDefaultRef] = useState('')
  const [defaultEffort, setDefaultEffort] = useState('')
  const [providers, setProviders] = useState<LLMProvider[]>([])
  const [models, setModels] = useState<LLMModel[]>([])

  const activeTabRef = useRef<TaskKind>('recurring')

  useEffect(() => {
    fetchTasks()
    fetchTeams()
    fetchModels()
    // Keep countdowns ("in 25 minutes") honest without refetching.
    const id = window.setInterval(() => setNow(new Date()), 30_000)
    return () => window.clearInterval(id)
  }, [])

  // Keyboard shortcut: N = new task in the current tab. Browser-reserved chords
  // (⌘R reload, ⌘N new window, …) are left alone.
  useEffect(() => {
    function handleKeyDown(e: KeyboardEvent) {
      if (e.metaKey || e.ctrlKey || e.altKey || e.repeat || e.isComposing) return
      const target = e.target as HTMLElement
      if (
        target.tagName === 'INPUT' ||
        target.tagName === 'TEXTAREA' ||
        target.tagName === 'SELECT' ||
        target.isContentEditable ||
        target.closest('[role="dialog"]')
      )
        return
      if (e.key === 'n' || e.key === 'N') {
        e.preventDefault()
        openCreate(activeTabRef.current)
      }
    }
    window.addEventListener('keydown', handleKeyDown)
    return () => window.removeEventListener('keydown', handleKeyDown)
  }, [])

  async function fetchTeams() {
    try {
      const data = await getTeams()
      if (data?.teams) {
        const leaderTeams = data.teams
          .filter((team) => team.agents?.some((a) => a.is_leader))
          .map((team) => ({ value: team.name, label: `${team.name} Team` }))
        setTeamOptions([assistantOption, ...leaderTeams])
      }
    } catch {
      // Silently fall back to L1-only
    }
  }

  async function fetchModels() {
    try {
      const [defaults, modelList, providerList] = await Promise.all([getModelRoutes(), listModels(), listProviders()])
      setModels(modelList)
      setProviders(providerList)
      setDefaultRef(defaults.default ?? '')
      setDefaultEffort(defaults.defaultEffort ?? '')
    } catch {
      // Model labels are supporting context; task management remains available.
    }
  }

  async function fetchTasks() {
    setLoading(true)
    setLoadError(false)
    try {
      setTasks(await listCronTasks())
      setNow(new Date())
    } catch (err) {
      setLoadError(true)
      toast.error(err instanceof Error ? err.message : t('cron.failedToFetch'))
    } finally {
      setLoading(false)
    }
  }

  // ── labels ───────────────────────────────────────────────────────────
  const defaultModel = resolveRouteModel(providers, models, defaultRef)
  const defaultModelName = defaultModel ? defaultModel.name || defaultModel.id : ''
  const defaultModelLabel = defaultModelName ? t('cron.modelDefaultNamed', { name: defaultModelName }) : t('cron.modelDefault')

  function modelLabel(task: CronTask): string {
    if (!task.model_id) {
      return task.reasoning_effort ? `${defaultModelLabel} · ${task.reasoning_effort}` : defaultModelLabel
    }
    const ref = taskModelRef(task)
    const model = findEnabledModel(providers, models, ref)
    // Before the model list loads, show the stored reference rather than "unavailable".
    const name = model ? model.name || model.id : ref
    const label = models.length > 0 && !model ? t('cron.modelUnavailable', { model: name }) : name
    return task.reasoning_effort ? `${label} · ${task.reasoning_effort}` : label
  }

  function agentLabel(task: CronTask): string {
    return !task.target_agent || task.target_agent.toUpperCase() === L1_VALUE ? t('sidebar.assistant') : task.target_agent
  }

  // ── partition ────────────────────────────────────────────────────────
  const q = searchQuery.trim().toLowerCase()
  const matches = (task: CronTask) =>
    !q ||
    task.title.toLowerCase().includes(q) ||
    task.instruction.toLowerCase().includes(q) ||
    task.expression.toLowerCase().includes(q) ||
    agentLabel(task).toLowerCase().includes(q) ||
    modelLabel(task).toLowerCase().includes(q)

  const { recurring, upcoming, finished } = useMemo(() => {
    const recurring: CronTask[] = []
    const upcoming: CronTask[] = []
    const finished: CronTask[] = []
    for (const task of tasks) {
      if (taskKind(task.expression) === 'recurring') recurring.push(task)
      else if (task.status === 'completed' || task.status === 'failed') finished.push(task)
      else upcoming.push(task)
    }
    recurring.sort((a, b) => STATUS_ORDER[a.status] - STATUS_ORDER[b.status] || byTime('next_run_at', 1)(a, b))
    upcoming.sort(byTime('next_run_at', 1))
    finished.sort(byTime('last_run_at', -1))
    return { recurring, upcoming, finished }
  }, [tasks])

  // Default to the tab that has something in it; remember explicit choices.
  const activeTab: TaskKind = tab ?? (recurring.length === 0 && upcoming.length + finished.length > 0 ? 'oneTime' : 'recurring')
  activeTabRef.current = activeTab

  function selectTab(value: TaskKind) {
    setTab(value)
    try {
      localStorage.setItem(TAB_KEY, value)
    } catch {
      // Preference only.
    }
  }

  const shownRecurring = recurring.filter(matches)
  const shownUpcoming = upcoming.filter(matches)
  const shownFinished = finished.filter(matches)
  const activeRecurring = recurring.filter((task) => task.status === 'active' || task.status === 'running').length

  // ── actions ──────────────────────────────────────────────────────────
  function openDialog(mode: DialogMode) {
    setDialogMode(mode)
    setDialogKey((k) => k + 1)
    setDialogOpen(true)
  }

  const openCreate = (kind: TaskKind) => openDialog({ type: 'create', kind })
  const openEdit = (task: CronTask) => openDialog({ type: 'edit', task })
  const openReschedule = (task: CronTask) => openDialog({ type: 'reschedule', task })

  function handleSaved(saved: CronTask, kind: TaskKind) {
    const wasCreate = dialogMode.type === 'create'
    const wasReschedule = dialogMode.type === 'reschedule'
    setDialogOpen(false)
    toast.success(wasReschedule ? t('cron.rescheduled') : wasCreate ? t('cron.taskScheduled') : t('cron.taskUpdated'))
    selectTab(kind)
    setSearchQuery('')
    setHighlightId(saved.id)
    window.setTimeout(() => setHighlightId((id) => (id === saved.id ? null : id)), 2000)
    void fetchTasks()
  }

  // Bring a newly saved/rescheduled row into view once it renders.
  useEffect(() => {
    if (!highlightId) return
    document.querySelector(`[data-task-id="${CSS.escape(highlightId)}"]`)?.scrollIntoView?.({ block: 'nearest' })
  }, [highlightId, tasks])

  async function handleToggleStatus(task: CronTask) {
    if (togglingIds.has(task.id)) return
    const newStatus = task.status === 'active' ? 'paused' : 'active'
    const previousStatus = task.status

    setTogglingIds((prev) => new Set(prev).add(task.id))
    setTasks((prev) => prev.map((x) => (x.id === task.id ? { ...x, status: newStatus } : x)))
    try {
      const saved = await updateCronTask(task.id, { status: newStatus })
      setTasks((prev) => prev.map((x) => (x.id === task.id ? saved : x)))
    } catch (err) {
      setTasks((prev) => prev.map((x) => (x.id === task.id ? { ...x, status: previousStatus } : x)))
      toast.error(err instanceof Error ? err.message : t('cron.failedToUpdate'))
    } finally {
      setTogglingIds((prev) => {
        const s = new Set(prev)
        s.delete(task.id)
        return s
      })
    }
  }

  async function confirmDeleteTask() {
    if (!deleteTarget) return
    const target = deleteTarget
    setDeleteTarget(null)
    try {
      await deleteCronTask(target.id)
      setTasks((prev) => prev.filter((x) => x.id !== target.id))
      toast.success(t('cron.taskDeleted'))
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t('cron.failedToDelete'))
    }
  }

  function copyToClipboard(id: string) {
    void navigator.clipboard?.writeText(id)
    setCopiedId(id)
    window.setTimeout(() => setCopiedId(null), 2000)
  }

  const tableProps = {
    copiedId,
    togglingIds,
    highlightId,
    agentLabel,
    modelLabel,
    now,
    onToggle: handleToggleStatus,
    onEdit: openEdit,
    onReschedule: openReschedule,
    onDelete: setDeleteTarget,
    onViewHistory: setHistoryTask,
    onCopyId: copyToClipboard,
  }

  // ── render ───────────────────────────────────────────────────────────
  function renderBody() {
    if (loading && tasks.length === 0) return <TableSkeleton />
    if (loadError && tasks.length === 0) {
      return (
        <GlassCard variant="ghost" className="flex flex-col items-center justify-center border-dashed py-16 text-center">
          <AlertCircle className="mb-3 h-9 w-9 text-destructive/70" />
          <h3 className="text-base font-semibold text-foreground">{t('cron.loadErrorTitle')}</h3>
          <p className="mt-2 text-sm text-muted-foreground">{t('cron.loadErrorDesc')}</p>
          <Button size="sm" variant="outline" onClick={fetchTasks} className="mt-5 gap-1.5">
            <RefreshCw className="h-3.5 w-3.5" />
            {t('cron.retry')}
          </Button>
        </GlassCard>
      )
    }

    if (activeTab === 'recurring') {
      if (recurring.length === 0) return <EmptyTab kind="recurring" onCreate={() => openCreate('recurring')} />
      if (shownRecurring.length === 0) return <NoMatches query={searchQuery} onClear={() => setSearchQuery('')} />
      return <RecurringTable tasks={shownRecurring} {...tableProps} />
    }

    if (upcoming.length + finished.length === 0) return <EmptyTab kind="oneTime" onCreate={() => openCreate('oneTime')} />
    if (shownUpcoming.length + shownFinished.length === 0)
      return <NoMatches query={searchQuery} onClear={() => setSearchQuery('')} />

    // A search reveals matching history; otherwise it stays folded away.
    const showFinished = finishedOpen || (q !== '' && shownFinished.length > 0)
    return (
      <div className="space-y-4">
        {shownUpcoming.length > 0 ? (
          <UpcomingTable tasks={shownUpcoming} {...tableProps} />
        ) : (
          !q && (
            <div className="flex items-center justify-between rounded-xl border border-dashed border-border/60 px-4 py-3 text-sm text-muted-foreground">
              {t('cron.noUpcoming')}
              <Button size="sm" variant="outline" className="gap-1.5" onClick={() => openCreate('oneTime')}>
                <Plus className="h-3.5 w-3.5" />
                {t('cron.newOneTime')}
              </Button>
            </div>
          )
        )}

        {shownFinished.length > 0 && (
          <section>
            <button
              type="button"
              aria-expanded={showFinished}
              onClick={() => setFinishedOpen((v) => !v)}
              className="mb-2 flex items-center gap-1.5 rounded-md px-1 py-1 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
            >
              <ChevronRight className={cn('h-3.5 w-3.5 transition-transform duration-150', showFinished && 'rotate-90')} />
              {t('cron.finishedSection', { count: shownFinished.length })}
              <span className="font-normal text-muted-foreground/70">· {t('cron.finishedHint')}</span>
            </button>
            {showFinished && <FinishedTable tasks={shownFinished} {...tableProps} />}
          </section>
        )}
      </div>
    )
  }

  return (
    <TooltipProvider delay={400}>
      <div className="h-full overflow-y-auto">
        <div className="mx-auto max-w-6xl space-y-5 px-4 py-6 pb-12 md:px-8 md:py-8">
          {/* ── Header ───────────────────────────────────────── */}
          <div className="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
            <div>
              <h1 className="flex items-center gap-2 text-2xl font-bold tracking-tight text-foreground">
                <Clock className="h-6 w-6 text-primary" />
                {t('cron.title')}
              </h1>
              <p className="mt-0.5 text-sm text-muted-foreground">
                {tasks.length > 0
                  ? t('cron.summary', { recurring: activeRecurring, upcoming: upcoming.length })
                  : t('cron.automateDesc')}
              </p>
            </div>
            <div className="flex items-center gap-2">
              <Tooltip>
                <TooltipTrigger
                  render={
                    <Button
                      variant="outline"
                      size="icon-sm"
                      onClick={fetchTasks}
                      disabled={loading}
                      id="cron-refresh-btn"
                      aria-label={t('cron.refreshTooltip')}
                    >
                      <RefreshCw className={cn('h-3.5 w-3.5', loading && 'animate-spin')} />
                    </Button>
                  }
                />
                <TooltipContent>{t('cron.refreshTooltip')}</TooltipContent>
              </Tooltip>
              <Button size="sm" onClick={() => openCreate(activeTab)} className="gap-1.5 shadow-sm" id="cron-new-task-btn">
                <Plus className="h-4 w-4" />
                {activeTab === 'oneTime' ? t('cron.newOneTime') : t('cron.newRecurring')}
              </Button>
            </div>
          </div>

          {/* ── Tabs + search ────────────────────────────────── */}
          <div className="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
            <Tabs value={activeTab} onValueChange={(v) => selectTab(v as TaskKind)}>
              <TabsList>
                <TabsTrigger value="recurring">
                  <Repeat />
                  {t('cron.tabRecurring')}
                  <CountBadge count={recurring.length} />
                </TabsTrigger>
                <TabsTrigger value="oneTime">
                  <AlarmClock />
                  {t('cron.tabOneTime')}
                  <CountBadge count={upcoming.length} />
                </TabsTrigger>
              </TabsList>
            </Tabs>
            {tasks.length > 0 && (
              <div className="relative sm:w-72">
                <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
                <input
                  type="search"
                  aria-label={t('cron.searchPlaceholder')}
                  placeholder={t('cron.searchPlaceholder')}
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                  className="h-8 w-full rounded-md border border-border bg-card/40 pl-9 pr-3 text-xs text-foreground outline-none transition-colors placeholder:text-muted-foreground/50 focus-visible:border-primary focus-visible:ring-2 focus-visible:ring-ring/50"
                />
              </div>
            )}
          </div>

          {renderBody()}
        </div>
      </div>

      <CronTaskDialog
        key={dialogKey}
        open={dialogOpen}
        mode={dialogMode}
        onOpenChange={setDialogOpen}
        onSaved={handleSaved}
        teamOptions={teamOptions}
        providers={providers}
        models={models}
        defaultRef={defaultRef}
        defaultEffort={defaultEffort}
        defaultModelLabel={defaultModelLabel}
      />

      <ConfirmDialog
        open={!!deleteTarget}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title={t('cron.deleteTask')}
        message={t('cron.deleteConfirmMsg', { title: deleteTarget?.title || '' })}
        destructive
        onConfirm={confirmDeleteTask}
        confirmLabel={t('cron.deleteTaskLabel')}
      />

      <CronHistoryDialog open={historyTask !== null} task={historyTask} onClose={() => setHistoryTask(null)} />
    </TooltipProvider>
  )
}

function CountBadge({ count }: { count: number }) {
  return (
    <span className="ml-0.5 min-w-5 rounded-full bg-muted px-1.5 text-center text-[10px] font-medium tabular-nums text-muted-foreground">
      {count}
    </span>
  )
}

function EmptyTab({ kind, onCreate }: { kind: TaskKind; onCreate: () => void }) {
  const { t } = useTranslation()
  const Icon = kind === 'oneTime' ? AlarmClock : Repeat
  return (
    <GlassCard variant="ghost" className="flex flex-col items-center justify-center border-dashed py-14 text-center">
      <div className="mb-4 flex h-12 w-12 items-center justify-center rounded-2xl bg-primary/10 text-primary">
        <Icon className="h-6 w-6" />
      </div>
      <h3 className="text-base font-semibold text-foreground">
        {kind === 'oneTime' ? t('cron.emptyOneTimeTitle') : t('cron.emptyRecurringTitle')}
      </h3>
      <p className="mt-2 max-w-sm text-sm leading-relaxed text-muted-foreground">
        {kind === 'oneTime' ? t('cron.emptyOneTimeDesc') : t('cron.emptyRecurringDesc')}
      </p>
      <p className="mt-3 text-xs text-muted-foreground">
        {t('cron.chatHint')}{' '}
        <span className="rounded bg-primary/5 px-1.5 py-0.5 font-mono text-primary">
          {kind === 'oneTime' ? t('cron.chatExampleOneTime') : t('cron.chatExampleRecurring')}
        </span>
      </p>
      <Button size="sm" onClick={onCreate} className="mt-6 gap-1.5">
        <Plus className="h-4 w-4" />
        {kind === 'oneTime' ? t('cron.newOneTime') : t('cron.newRecurring')}
      </Button>
    </GlassCard>
  )
}

function NoMatches({ query, onClear }: { query: string; onClear: () => void }) {
  const { t } = useTranslation()
  return (
    <div className="flex flex-col items-center justify-center py-14 text-center">
      <Search className="mb-3 h-8 w-8 text-muted-foreground/30" />
      <p className="text-sm text-muted-foreground">
        {t('cron.noSearchResults')} <span className="font-medium text-foreground">"{query}"</span>
      </p>
      <button
        type="button"
        onClick={onClear}
        className="mt-2 text-xs text-primary underline-offset-2 hover:underline"
      >
        {t('cron.clearFilter')}
      </button>
    </div>
  )
}
