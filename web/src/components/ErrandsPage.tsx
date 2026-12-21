import { useCallback, useEffect, useMemo, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { toast } from 'sonner'
import {
  ChevronRight,
  GitBranch,
  ListTodo,
  MessageSquare,
  Plus,
  RefreshCw,
  Trash2,
} from 'lucide-react'
import {
  commentOnErrand,
  createErrand,
  deleteErrand,
  getErrand,
  getErrandSettings,
  listProjects,
  listL2Groups,
  mergeErrand,
  pushErrand,
  removeErrandWorktree,
  setErrandStatus,
  updateErrand,
  updateErrandSettings,
} from '@/lib/api'
import type { Errand, ErrandEvent, ErrandSettings, ErrandStatus, Project } from '@/types'
import { useErrandStore } from '@/stores/errandStore'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { GlassCard } from '@/components/ui/glass-card'
import { useTranslation } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import {
  ACTION_TARGET,
  SECTION_ORDER,
  WEEKDAYS,
  canDelete,
  errandSessionPath,
  gitActions,
  groupErrands,
  partsOf,
  parseHoursInput,
  userActions,
  type ErrandAction,
  type ErrandSection,
  type GitAction,
} from '@/lib/errands'

const STATUS_TONE: Record<ErrandStatus, string> = {
  waiting_user: 'bg-amber-500/15 text-amber-700 dark:text-amber-300',
  blocked: 'bg-destructive/10 text-destructive',
  doing: 'bg-primary/10 text-primary',
  takeover: 'bg-violet-500/15 text-violet-700 dark:text-violet-300',
  todo: 'bg-sky-500/10 text-sky-700 dark:text-sky-300',
  inbox: 'bg-muted text-muted-foreground',
  paused: 'bg-muted text-muted-foreground',
  split: 'bg-sky-500/10 text-sky-700 dark:text-sky-300',
  done: 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300',
  cancelled: 'bg-muted text-muted-foreground/70 line-through',
}

const fieldClass =
  'h-8 w-full rounded-md border border-border bg-transparent px-3 text-sm text-foreground outline-none focus-visible:border-primary focus-visible:ring-2 focus-visible:ring-ring/50'

function StatusBadge({ status }: { status: ErrandStatus }) {
  const { t } = useTranslation()
  return (
    <span
      className={cn(
        'shrink-0 rounded-full px-2 py-0.5 text-[10px] font-medium',
        STATUS_TONE[status]
      )}
    >
      {t(`errands.status.${status}`)}
    </span>
  )
}

function formatDue(iso?: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '' : d.toLocaleDateString()
}

/** Date input value (YYYY-MM-DD, local) for an RFC3339 time. */
function toDateInput(iso?: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

/** End of the chosen local day, as RFC3339. */
function fromDateInput(value: string): string | null {
  if (!value) return null
  const [y, m, d] = value.split('-').map(Number)
  if (!y || !m || !d) return null
  return new Date(y, m - 1, d, 23, 59, 59).toISOString()
}

export function ErrandsPage() {
  const { t } = useTranslation()
  const errands = useErrandStore((s) => s.errands)
  const loading = useErrandStore((s) => s.loading)
  const loaded = useErrandStore((s) => s.loaded)
  const error = useErrandStore((s) => s.error)
  const fetchErrands = useErrandStore((s) => s.fetchErrands)
  const upsert = useErrandStore((s) => s.upsert)
  const remove = useErrandStore((s) => s.remove)

  const [projects, setProjects] = useState<Project[]>([])
  const [teams, setTeams] = useState<string[]>([])
  const [closedOpen, setClosedOpen] = useState(false)
  const [editing, setEditing] = useState<{ open: boolean; errand: Errand | null; key: number }>({
    open: false,
    errand: null,
    key: 0,
  })
  // The open errand lives in the URL (/errands?id=<id>), so links such as an
  // errand session's status bar open it even while this page is shown.
  const [searchParams, setSearchParams] = useSearchParams()
  const detailId = searchParams.get('id')
  const setDetailId = useCallback(
    (id: string | null) => setSearchParams(id ? { id } : {}, { replace: true }),
    [setSearchParams]
  )
  const [deleteTarget, setDeleteTarget] = useState<Errand | null>(null)

  useEffect(() => {
    void fetchErrands()
    void Promise.allSettled([listProjects(), listL2Groups()]).then(([p, g]) => {
      if (p.status === 'fulfilled')
        setProjects([...p.value].sort((a, b) => a.name.localeCompare(b.name)))
      if (g.status === 'fulfilled') setTeams(g.value)
    })
  }, [fetchErrands])

  const groups = useMemo(() => groupErrands(errands), [errands])
  const projectName = (id: string) => projects.find((p) => p.id === id)?.name || id

  const openCreate = () => setEditing((s) => ({ open: true, errand: null, key: s.key + 1 }))
  const openEdit = (e: Errand) => setEditing((s) => ({ open: true, errand: e, key: s.key + 1 }))

  async function confirmDelete() {
    if (!deleteTarget) return
    const target = deleteTarget
    setDeleteTarget(null)
    try {
      await deleteErrand(target.id)
      remove(target.id)
      if (detailId === target.id) setDetailId(null)
      toast.success(t('errands.deleted'))
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t('errands.actionFailed'))
    }
  }

  const sectionTitle = (s: ErrandSection, count: number) => t(`errands.section.${s}`, { count })
  const openCount = errands.length - groups.closed.length

  function renderBody() {
    if (!loaded && loading) {
      return (
        <div className="py-14 text-center text-sm text-muted-foreground">
          {t('errands.loading')}
        </div>
      )
    }
    if (!loaded && error) {
      return (
        <GlassCard
          variant="ghost"
          className="flex flex-col items-center border-dashed py-14 text-center"
        >
          <p className="text-sm text-muted-foreground">{t('errands.loadError')}</p>
          <Button
            size="sm"
            variant="outline"
            className="mt-4 gap-1.5"
            onClick={() => void fetchErrands()}
          >
            <RefreshCw className="h-3.5 w-3.5" />
            {t('errands.retry')}
          </Button>
        </GlassCard>
      )
    }
    if (errands.length === 0) {
      return (
        <GlassCard
          variant="ghost"
          className="flex flex-col items-center border-dashed py-14 text-center"
        >
          <div className="mb-4 flex h-12 w-12 items-center justify-center rounded-2xl bg-primary/10 text-primary">
            <ListTodo className="h-6 w-6" />
          </div>
          <h3 className="text-base font-semibold text-foreground">{t('errands.emptyTitle')}</h3>
          <p className="mt-2 max-w-md text-sm leading-relaxed text-muted-foreground">
            {t('errands.emptyDesc')}
          </p>
          <Button size="sm" onClick={openCreate} className="mt-6 gap-1.5">
            <Plus className="h-4 w-4" />
            {t('errands.new')}
          </Button>
        </GlassCard>
      )
    }
    return (
      <div className="space-y-5">
        {SECTION_ORDER.map((section) => {
          const items = groups[section]
          if (items.length === 0) return null
          const collapsible = section === 'closed'
          const open = !collapsible || closedOpen
          return (
            <section key={section} aria-label={sectionTitle(section, items.length)}>
              {collapsible ? (
                <button
                  type="button"
                  aria-expanded={open}
                  onClick={() => setClosedOpen((v) => !v)}
                  className="mb-2 flex items-center gap-1.5 px-1 text-xs font-medium text-muted-foreground hover:text-foreground"
                >
                  <ChevronRight
                    className={cn('h-3.5 w-3.5 transition-transform', open && 'rotate-90')}
                  />
                  {sectionTitle(section, items.length)}
                </button>
              ) : (
                <h2 className="mb-2 px-1 text-xs font-medium text-muted-foreground">
                  {sectionTitle(section, items.length)}
                </h2>
              )}
              {open && (
                <ul className="divide-y divide-border/60 overflow-hidden rounded-xl border border-border/60 bg-card/40">
                  {items.map((e) => (
                    <li key={e.id}>
                      <button
                        type="button"
                        data-errand-id={e.id}
                        onClick={() => setDetailId(e.id)}
                        className="flex w-full items-center gap-3 px-4 py-2.5 text-left transition-colors hover:bg-muted/30"
                      >
                        <StatusBadge status={e.status} />
                        <span className="min-w-0 flex-1 truncate text-sm text-foreground">
                          {e.title}
                        </span>
                        {e.project_id ? (
                          <span className="hidden shrink-0 text-xs text-muted-foreground sm:inline">
                            {projectName(e.project_id)}
                            {e.target_team ? ` · ${e.target_team}` : ''}
                          </span>
                        ) : (
                          <span className="shrink-0 text-xs text-muted-foreground/70">
                            {t('errands.unassigned')}
                          </span>
                        )}
                        {e.due_at && (
                          <span className="shrink-0 text-xs tabular-nums text-muted-foreground">
                            {formatDue(e.due_at)}
                          </span>
                        )}
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          )
        })}
      </div>
    )
  }

  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto max-w-5xl space-y-5 px-4 py-6 pb-12 md:px-8 md:py-8">
        <div className="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <h1 className="flex items-center gap-2 text-2xl font-bold tracking-tight text-foreground">
              <ListTodo className="h-6 w-6 text-primary" />
              {t('errands.title')}
            </h1>
            <p className="mt-0.5 text-sm text-muted-foreground">
              {errands.length > 0
                ? t('errands.summary', { count: openCount })
                : t('errands.subtitle')}
            </p>
          </div>
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              size="icon-sm"
              onClick={() => void fetchErrands()}
              disabled={loading}
              aria-label={t('errands.refresh')}
            >
              <RefreshCw className={cn('h-3.5 w-3.5', loading && 'animate-spin')} />
            </Button>
            <Button size="sm" onClick={openCreate} className="gap-1.5" id="errands-new-btn">
              <Plus className="h-4 w-4" />
              {t('errands.new')}
            </Button>
          </div>
        </div>

        <WorkHoursCard />

        {renderBody()}
      </div>

      <ErrandDialog
        key={editing.key}
        open={editing.open}
        errand={editing.errand}
        projects={projects}
        teams={teams}
        onOpenChange={(open) => setEditing((s) => ({ ...s, open }))}
        onSaved={(e) => {
          upsert(e)
          setEditing((s) => ({ ...s, open: false }))
        }}
      />

      <ErrandDrawer
        errandId={detailId}
        projectName={projectName}
        onClose={() => setDetailId(null)}
        onEdit={openEdit}
        onDelete={setDeleteTarget}
        onOpen={setDetailId}
      />

      <ConfirmDialog
        open={!!deleteTarget}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title={t('errands.deleteTitle')}
        message={t('errands.deleteMessage', { title: deleteTarget?.title ?? '' })}
        destructive
        onConfirm={confirmDelete}
        confirmLabel={t('errands.delete')}
      />
    </div>
  )
}

// ─── Working hours ──────────────────────────────────────────────────────────

function WorkHoursCard() {
  const { t } = useTranslation()
  const [settings, setSettings] = useState<ErrandSettings | null>(null)
  const [hours, setHours] = useState('')
  const [days, setDays] = useState<string[]>([])
  const [enabled, setEnabled] = useState(false)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    getErrandSettings()
      .then((s) => {
        setSettings(s)
        setHours(s.workHours.join(', '))
        setDays(s.workDays)
        setEnabled(s.enabled)
      })
      .catch(() => {
        // Settings are optional context; the list stays usable.
      })
  }, [])

  if (!settings) return null

  const dirty =
    enabled !== settings.enabled ||
    parseHoursInput(hours).join(',') !== settings.workHours.join(',') ||
    [...days].sort().join(',') !== [...settings.workDays].sort().join(',')

  const toggleDay = (d: string) =>
    setDays((prev) => (prev.includes(d) ? prev.filter((x) => x !== d) : [...prev, d]))

  async function save() {
    if (!settings) return
    setSaving(true)
    try {
      const ordered = WEEKDAYS.filter((d) => days.includes(d))
      const next = await updateErrandSettings({
        ...settings,
        enabled,
        workHours: parseHoursInput(hours),
        workDays: ordered,
      })
      setSettings(next)
      setHours(next.workHours.join(', '))
      setDays(next.workDays)
      setEnabled(next.enabled)
      toast.success(t('errands.settingsSaved'))
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t('errands.actionFailed'))
    } finally {
      setSaving(false)
    }
  }

  return (
    <GlassCard variant="ghost" className="space-y-3 p-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <label className="flex items-center gap-2 text-sm font-medium text-foreground">
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          {t('errands.autoWork')}
        </label>
        <span className="text-xs text-muted-foreground">
          {enabled ? t('errands.autoWorkOn') : t('errands.autoWorkOff')}
        </span>
      </div>
      <div className="flex flex-col gap-3 sm:flex-row sm:items-end">
        <label className="flex flex-1 flex-col gap-1.5 text-xs text-muted-foreground">
          {t('errands.workHours')}
          <input
            className={fieldClass}
            value={hours}
            placeholder={t('errands.workHoursPlaceholder')}
            onChange={(e) => setHours(e.target.value)}
          />
        </label>
        <div className="flex flex-col gap-1.5">
          <span className="text-xs text-muted-foreground">{t('errands.workDays')}</span>
          <div className="flex gap-1" role="group" aria-label={t('errands.workDays')}>
            {WEEKDAYS.map((d) => (
              <button
                key={d}
                type="button"
                aria-pressed={days.includes(d)}
                onClick={() => toggleDay(d)}
                className={cn(
                  'h-8 w-9 rounded-md border text-xs transition-colors',
                  days.includes(d)
                    ? 'border-primary bg-primary/10 text-primary'
                    : 'border-border text-muted-foreground hover:text-foreground'
                )}
              >
                {t(`errands.day.${d}`)}
              </button>
            ))}
          </div>
        </div>
        <Button size="sm" onClick={save} disabled={!dirty || saving}>
          {t('errands.saveSettings')}
        </Button>
      </div>
      <p className="text-[11px] text-muted-foreground/80">{t('errands.workHoursHint')}</p>
    </GlassCard>
  )
}

// ─── Create / edit ──────────────────────────────────────────────────────────

interface ErrandDialogProps {
  open: boolean
  errand: Errand | null
  projects: Project[]
  teams: string[]
  onOpenChange: (open: boolean) => void
  onSaved: (e: Errand) => void
}

function ErrandDialog({ open, errand, projects, teams, onOpenChange, onSaved }: ErrandDialogProps) {
  const { t } = useTranslation()
  const [title, setTitle] = useState(errand?.title ?? '')
  const [notes, setNotes] = useState(errand?.notes ?? '')
  const [projectId, setProjectId] = useState(errand?.project_id ?? '')
  const [team, setTeam] = useState(errand?.target_team ?? '')
  const [priority, setPriority] = useState(errand?.priority ?? 0)
  const [due, setDue] = useState(toDateInput(errand?.due_at))
  const [queue, setQueue] = useState(false)
  const [saving, setSaving] = useState(false)

  // A started errand keeps its project and team: its session already works there.
  const locked = !!errand?.session_id
  const canQueue = !!projectId && !!team

  async function save() {
    setSaving(true)
    try {
      if (errand) {
        const saved = await updateErrand(errand.id, {
          title,
          notes,
          priority,
          due_at: fromDateInput(due),
          ...(locked ? {} : { project_id: projectId, target_team: team }),
        })
        toast.success(t('errands.updated'))
        onSaved(saved)
      } else {
        const res = await createErrand({
          title,
          notes,
          priority,
          due_at: fromDateInput(due) ?? undefined,
          project_id: projectId,
          target_team: team,
          status: queue && canQueue ? 'todo' : 'inbox',
        })
        if (res.warning) toast.warning(t('errands.createdNotQueued', { reason: res.warning }))
        else toast.success(t('errands.created'))
        onSaved(res.errand)
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t('errands.actionFailed'))
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="md">
        <DialogHeader>
          <DialogTitle>{errand ? t('errands.edit') : t('errands.new')}</DialogTitle>
        </DialogHeader>
        <div className="space-y-3">
          <label className="flex flex-col gap-1.5 text-xs text-muted-foreground">
            {t('errands.fieldTitle')}
            <input
              className={fieldClass}
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              autoFocus
            />
          </label>
          <label className="flex flex-col gap-1.5 text-xs text-muted-foreground">
            {t('errands.fieldNotes')}
            <textarea
              className={cn(fieldClass, 'h-24 py-2')}
              value={notes}
              placeholder={t('errands.notesPlaceholder')}
              onChange={(e) => setNotes(e.target.value)}
            />
          </label>
          <div className="grid grid-cols-2 gap-3">
            <label className="flex flex-col gap-1.5 text-xs text-muted-foreground">
              {t('errands.fieldProject')}
              <select
                className={fieldClass}
                value={projectId}
                disabled={locked}
                onChange={(e) => setProjectId(e.target.value)}
              >
                <option value="">{t('errands.none')}</option>
                {projects.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                  </option>
                ))}
              </select>
            </label>
            <label className="flex flex-col gap-1.5 text-xs text-muted-foreground">
              {t('errands.fieldTeam')}
              <select
                className={fieldClass}
                value={team}
                disabled={locked}
                onChange={(e) => setTeam(e.target.value)}
              >
                <option value="">{t('errands.none')}</option>
                {teams.map((name) => (
                  <option key={name} value={name}>
                    {name}
                  </option>
                ))}
              </select>
            </label>
            <label className="flex flex-col gap-1.5 text-xs text-muted-foreground">
              {t('errands.fieldPriority')}
              <input
                type="number"
                min={0}
                max={9}
                className={fieldClass}
                value={priority}
                onChange={(e) => setPriority(Math.max(0, Math.min(9, Number(e.target.value) || 0)))}
              />
            </label>
            <label className="flex flex-col gap-1.5 text-xs text-muted-foreground">
              {t('errands.fieldDue')}
              <input
                type="date"
                className={fieldClass}
                value={due}
                onChange={(e) => setDue(e.target.value)}
              />
            </label>
          </div>
          {locked && (
            <p className="text-[11px] text-muted-foreground">{t('errands.assignmentLocked')}</p>
          )}
          {!errand && (
            <label
              className={cn(
                'flex items-center gap-2 text-sm',
                !canQueue && 'text-muted-foreground'
              )}
            >
              <input
                type="checkbox"
                checked={queue && canQueue}
                disabled={!canQueue}
                onChange={(e) => setQueue(e.target.checked)}
              />
              {canQueue ? t('errands.queueNow') : t('errands.queueNeedsAssignment')}
            </label>
          )}
        </div>
        <DialogFooter>
          <Button onClick={save} disabled={saving || !title.trim()}>
            {errand ? t('errands.save') : t('errands.create')}
          </Button>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            {t('errands.cancelEdit')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

// ─── Detail drawer ──────────────────────────────────────────────────────────

interface ErrandDrawerProps {
  errandId: string | null
  projectName: (id: string) => string
  onClose: () => void
  onEdit: (e: Errand) => void
  onDelete: (e: Errand) => void
  onOpen: (id: string) => void
}

function ErrandDrawer({
  errandId,
  projectName,
  onClose,
  onEdit,
  onDelete,
  onOpen,
}: ErrandDrawerProps) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const upsert = useErrandStore((s) => s.upsert)
  // The list entry follows live updates; the drawer reloads events when it changes.
  const listed = useErrandStore((s) => s.errands.find((e) => e.id === errandId) ?? null)
  const all = useErrandStore((s) => s.errands)
  const parts = useMemo(() => (errandId ? partsOf(all, errandId) : []), [all, errandId])
  const parentId = listed?.parent_id
  const parent = useMemo(
    () => (parentId ? (all.find((e) => e.id === parentId) ?? null) : null),
    [all, parentId]
  )
  // Loaded detail, tagged with the errand it belongs to so a switch never
  // shows the previous errand's timeline.
  const [detail, setDetail] = useState<{ errand: Errand; events: ErrandEvent[] } | null>(null)
  const [comment, setComment] = useState('')
  const [busy, setBusy] = useState(false)
  // Worktree removal asks first; a refusal because of uncommitted changes
  // asks again before forcing it.
  // The mode outlives `open` so the dialog keeps its wording while closing.
  const [removal, setRemoval] = useState<{ open: boolean; force: boolean }>({
    open: false,
    force: false,
  })

  const version = listed?.updated_at
  useEffect(() => {
    if (!errandId) return
    let cancelled = false
    getErrand(errandId)
      .then((res) => {
        if (!cancelled) setDetail(res)
      })
      .catch((err) => {
        if (!cancelled) toast.error(err instanceof Error ? err.message : t('errands.actionFailed'))
      })
    return () => {
      cancelled = true
    }
  }, [errandId, version, t])

  const current = detail && detail.errand.id === errandId ? detail : null
  const shown = current?.errand ?? listed
  const events = current?.events ?? []

  async function run(fn: () => Promise<Errand>) {
    setBusy(true)
    try {
      const saved = await fn()
      upsert(saved)
      setDetail(await getErrand(saved.id))
      return true
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t('errands.actionFailed'))
      return false
    } finally {
      setBusy(false)
    }
  }

  const act = (a: ErrandAction) => shown && run(() => setErrandStatus(shown.id, ACTION_TARGET[a]))
  async function git(a: GitAction) {
    if (!shown) return
    if (a === 'removeWorktree') {
      setRemoval({ open: true, force: false })
      return
    }
    const ok = await run(() => (a === 'merge' ? mergeErrand(shown.id) : pushErrand(shown.id)))
    if (ok) toast.success(t(`errands.git.${a}Done`, { base: shown.base_ref ?? '' }))
  }
  async function removeWorktree(force: boolean) {
    if (!shown) return
    setRemoval((r) => ({ ...r, open: false }))
    setBusy(true)
    try {
      const saved = await removeErrandWorktree(shown.id, force)
      upsert(saved)
      setDetail(await getErrand(saved.id))
      toast.success(t('errands.git.removeWorktreeDone'))
    } catch (err) {
      const message = err instanceof Error ? err.message : ''
      if (!force && message.includes('uncommitted')) setRemoval({ open: true, force: true })
      else toast.error(message || t('errands.actionFailed'))
    } finally {
      setBusy(false)
    }
  }
  async function sendComment() {
    if (!shown || !comment.trim()) return
    if (await run(() => commentOnErrand(shown.id, comment.trim()))) setComment('')
  }

  const sessionPath = shown ? errandSessionPath(shown) : null

  return (
    <Dialog open={!!errandId} onOpenChange={(open) => !open && onClose()}>
      <DialogContent placement="right" className="sm:max-w-[min(92vw,560px)]">
        {shown && (
          <div className="flex h-full flex-col">
            <div className="space-y-2 border-b border-border/60 p-5 pr-12">
              <div className="flex items-center gap-2">
                <StatusBadge status={shown.status} />
                {shown.priority > 0 && (
                  <span className="text-[10px] text-muted-foreground">P{shown.priority}</span>
                )}
              </div>
              <DialogTitle className="text-lg font-semibold leading-snug">
                {shown.title}
              </DialogTitle>
              <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-xs">
                <dt className="text-muted-foreground">{t('errands.fieldProject')}</dt>
                <dd>
                  {shown.project_id ? projectName(shown.project_id) : t('errands.unassigned')}
                </dd>
                <dt className="text-muted-foreground">{t('errands.fieldTeam')}</dt>
                <dd>{shown.target_team || t('errands.unassigned')}</dd>
                {shown.due_at && (
                  <>
                    <dt className="text-muted-foreground">{t('errands.fieldDue')}</dt>
                    <dd>{formatDue(shown.due_at)}</dd>
                  </>
                )}
                {shown.source && shown.source !== 'local' && shown.source !== 'chat' && (
                  <>
                    <dt className="text-muted-foreground">{t('errands.fieldSource')}</dt>
                    <dd>
                      {shown.external_url && /^https?:\/\//.test(shown.external_url) ? (
                        <a
                          href={shown.external_url}
                          target="_blank"
                          rel="noreferrer"
                          className="underline underline-offset-2"
                        >
                          {shown.source}
                        </a>
                      ) : (
                        shown.source
                      )}
                      {shown.source_state && shown.source_state !== 'active' && (
                        <span className="text-muted-foreground">
                          {' '}
                          · {t(`errands.sourceState.${shown.source_state}`)}
                        </span>
                      )}
                    </dd>
                  </>
                )}
                {shown.branch && (
                  <>
                    <dt className="text-muted-foreground">{t('errands.branch')}</dt>
                    <dd className="font-mono">{shown.branch}</dd>
                  </>
                )}
              </dl>
              <div className="flex flex-wrap gap-1.5 pt-1">
                {userActions(shown, parts.length > 0).map((a) => (
                  <Button
                    key={a}
                    size="sm"
                    variant={a === 'cancel' ? 'outline' : 'secondary'}
                    disabled={busy}
                    onClick={() => act(a)}
                  >
                    {t(`errands.action.${a}`)}
                  </Button>
                ))}
                {sessionPath && (
                  <Button
                    size="sm"
                    variant="outline"
                    className="gap-1.5"
                    onClick={() => navigate(sessionPath)}
                  >
                    <MessageSquare className="h-3.5 w-3.5" />
                    {t('errands.openSession')}
                  </Button>
                )}
                <Button size="sm" variant="ghost" onClick={() => onEdit(shown)}>
                  {t('errands.edit')}
                </Button>
                {canDelete(shown, parts.length > 0) && (
                  <Button
                    size="sm"
                    variant="ghost"
                    className="text-destructive"
                    aria-label={t('errands.delete')}
                    onClick={() => onDelete(shown)}
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                )}
              </div>
              {gitActions(shown).length > 0 && (
                <div className="flex flex-wrap items-center gap-1.5">
                  <GitBranch className="h-3.5 w-3.5 text-muted-foreground" />
                  {gitActions(shown).map((a) => (
                    <Button
                      key={a}
                      size="sm"
                      variant="ghost"
                      disabled={busy}
                      onClick={() => void git(a)}
                    >
                      {t(`errands.git.${a}`, { base: shown.base_ref ?? '' })}
                    </Button>
                  ))}
                  {shown.worktree_state === 'removed' && (
                    <span className="text-[11px] text-muted-foreground">
                      {t('errands.git.worktreeRemoved')}
                    </span>
                  )}
                </div>
              )}
            </div>

            <div className="flex-1 space-y-4 overflow-y-auto p-5">
              {parent && (
                <p className="text-xs text-muted-foreground">
                  {t('errands.partOf')}{' '}
                  <button
                    type="button"
                    className="underline underline-offset-2 hover:text-foreground"
                    onClick={() => onOpen(parent.id)}
                  >
                    {parent.title}
                  </button>
                </p>
              )}
              {parts.length > 0 && (
                <div>
                  <h3 className="mb-2 text-xs font-medium text-muted-foreground">
                    {t('errands.parts', { count: parts.length })}
                  </h3>
                  <ul className="space-y-1">
                    {parts.map((p) => (
                      <li key={p.id}>
                        <button
                          type="button"
                          className="flex w-full items-center gap-2 rounded-md px-2 py-1 text-left text-sm hover:bg-muted/60"
                          onClick={() => onOpen(p.id)}
                        >
                          <StatusBadge status={p.status} />
                          <span className="truncate">{p.title}</span>
                        </button>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
              {shown.notes && (
                <p className="whitespace-pre-wrap text-sm text-foreground">{shown.notes}</p>
              )}
              <div>
                <h3 className="mb-2 text-xs font-medium text-muted-foreground">
                  {t('errands.timeline')}
                </h3>
                <ol className="space-y-2">
                  {events.map((ev) => (
                    <li key={ev.id} className="text-xs">
                      <div className="flex items-center gap-2 text-muted-foreground">
                        <span className="font-medium">{t(`errands.actor.${ev.actor}`)}</span>
                        <span>·</span>
                        <span>{t(`errands.kind.${ev.kind}`)}</span>
                        <time className="ml-auto tabular-nums">
                          {new Date(ev.at).toLocaleString()}
                        </time>
                      </div>
                      {ev.body && (
                        <p className="mt-0.5 whitespace-pre-wrap text-foreground">{ev.body}</p>
                      )}
                    </li>
                  ))}
                </ol>
              </div>
            </div>

            <div className="space-y-2 border-t border-border/60 p-4">
              {shown.status === 'waiting_user' && (
                <p className="text-[11px] text-amber-700 dark:text-amber-300">
                  {t('errands.replyHint')}
                </p>
              )}
              <textarea
                aria-label={t('errands.comment')}
                className={cn(fieldClass, 'h-20 py-2')}
                value={comment}
                placeholder={t('errands.commentPlaceholder')}
                onChange={(e) => setComment(e.target.value)}
              />
              <div className="flex justify-end">
                <Button size="sm" disabled={busy || !comment.trim()} onClick={sendComment}>
                  {shown.status === 'waiting_user' ? t('errands.reply') : t('errands.comment')}
                </Button>
              </div>
            </div>
          </div>
        )}
      </DialogContent>
      <ConfirmDialog
        open={removal.open}
        onOpenChange={(open) => {
          if (!open) setRemoval((r) => ({ ...r, open: false }))
        }}
        title={t('errands.git.removeTitle')}
        message={
          removal.force ? t('errands.git.removeForceMessage') : t('errands.git.removeMessage')
        }
        destructive
        onConfirm={() => removeWorktree(removal.force)}
        confirmLabel={
          removal.force ? t('errands.git.removeForce') : t('errands.git.removeWorktree')
        }
      />
    </Dialog>
  )
}
