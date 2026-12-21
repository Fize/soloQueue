import { useEffect, useRef, useState } from 'react'
import { AlarmClock, AlertTriangle, CalendarClock, ChevronRight, Repeat } from 'lucide-react'
import { createCronTask, updateCronTask } from '@/lib/api'
import type { CronTask, LLMModel, LLMProvider } from '@/types'
import { Button } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { ModelSelectField } from '@/components/model-select/ModelSelectField'
import { declaredEfforts } from '@/components/settings/ConfigTab/ModelRoutesEditor'
import { resolveRouteModel } from '@/components/model-select/ModelSelectPanel'
import { useTranslation } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import {
  DEFAULT_RULE,
  expressionToRule,
  formatDateTimeExpression,
  fromPickerValue,
  nextCronRun,
  parseDateTimeExpression,
  ruleToExpression,
  taskKind,
  toPickerValue,
  type RecurringFreq,
  type RecurringRule,
  type TaskKind,
} from '@/lib/cron-schedule'
import { useScheduleFormat } from './useScheduleFormat'

export const L1_VALUE = 'L1'
/** ModelSelectField value for "follow the default model". */
export const DEFAULT_MODEL = '__default__'
const EFFORT_AUTO = '__effort_auto__'

export function taskModelRef(task: Pick<CronTask, 'provider_id' | 'model_id'>): string {
  return task.model_id ? `${task.provider_id}:${task.model_id}` : DEFAULT_MODEL
}

/** Splits a `provider:model` reference; the provider ID never contains ':'. */
function splitModelRef(ref: string): { provider_id: string; model_id: string } {
  if (ref === DEFAULT_MODEL) return { provider_id: '', model_id: '' }
  const i = ref.indexOf(':')
  return { provider_id: ref.slice(0, i), model_id: ref.slice(i + 1) }
}

export function findEnabledModel(providers: LLMProvider[], models: LLMModel[], ref: string): LLMModel | undefined {
  const enabledProviders = new Set(providers.filter((p) => p.enabled).map((p) => p.id))
  return models.find((m) => m.enabled && enabledProviders.has(m.providerId) && `${m.providerId}:${m.id}` === ref)
}

export type DialogMode =
  | { type: 'create'; kind: TaskKind }
  | { type: 'edit'; task: CronTask }
  /** Completed/failed one-time reminder: pick a new time and reactivate. */
  | { type: 'reschedule'; task: CronTask }

interface CronTaskDialogProps {
  open: boolean
  mode: DialogMode
  onOpenChange: (open: boolean) => void
  onSaved: (task: CronTask, kind: TaskKind) => void
  teamOptions: { value: string; label: string }[]
  providers: LLMProvider[]
  models: LLMModel[]
  defaultRef: string
  defaultEffort: string
  defaultModelLabel: string
}

const FREQS: RecurringFreq[] = ['hourly', 'daily', 'weekly', 'monthly', 'custom']
/** Monday-first, matching the zh/en calendar reading order. */
const WEEK_ORDER = [1, 2, 3, 4, 5, 6, 0]

const QUICK_PICKS: { key: string; at: (now: Date) => Date }[] = [
  { key: 'cron.in10m', at: (n) => new Date(n.getTime() + 10 * 60_000) },
  { key: 'cron.in30m', at: (n) => new Date(n.getTime() + 30 * 60_000) },
  { key: 'cron.in1h', at: (n) => new Date(n.getTime() + 60 * 60_000) },
  { key: 'cron.in3h', at: (n) => new Date(n.getTime() + 3 * 60 * 60_000) },
  {
    key: 'cron.tomorrow9',
    at: (n) => new Date(n.getFullYear(), n.getMonth(), n.getDate() + 1, 9, 0),
  },
]

function pad(n: number) {
  return String(n).padStart(2, '0')
}

/** 24-hour pickers; values are unpadded numbers to match RecurringRule. */
const HOUR_OPTIONS = Array.from({ length: 24 }, (_, i) => ({ value: String(i), label: pad(i) }))
const MINUTE_OPTIONS = Array.from({ length: 60 }, (_, i) => ({ value: String(i), label: pad(i) }))

/** Rounds up to the next whole minute so quick picks never land in the past. */
function ceilMinute(d: Date): Date {
  const r = new Date(d)
  if (r.getSeconds() || r.getMilliseconds()) r.setMinutes(r.getMinutes() + 1)
  r.setSeconds(0, 0)
  return r
}

const inputClass =
  'flex h-8 w-full rounded-md border border-border bg-transparent px-3 py-1 text-sm text-foreground outline-none placeholder:text-muted-foreground/50 focus-visible:border-primary focus-visible:ring-2 focus-visible:ring-ring/50 transition-colors'

const chipClass = (selected: boolean) =>
  cn(
    'h-7 rounded-md border px-2.5 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50',
    selected
      ? 'border-primary/40 bg-primary/15 text-primary'
      : 'border-border/60 bg-muted/30 text-muted-foreground hover:border-primary/30 hover:text-foreground'
  )

export function CronTaskDialog({
  open,
  mode,
  onOpenChange,
  onSaved,
  teamOptions,
  providers,
  models,
  defaultRef,
  defaultEffort,
  defaultModelLabel,
}: CronTaskDialogProps) {
  const { t } = useTranslation()
  const { describeRule, formatAbsolute, formatRelative, weekdayName } = useScheduleFormat()
  const titleInputRef = useRef<HTMLInputElement>(null)

  const task = mode.type === 'create' ? null : mode.task
  const isReschedule = mode.type === 'reschedule'

  // State is seeded from `mode` once; the page remounts this component (new
  // `key`) every time the dialog opens, so each open starts from a clean form.
  const taskKindAtOpen: TaskKind = task ? taskKind(task.expression) : mode.type === 'create' ? mode.kind : 'oneTime'
  const [kind, setKind] = useState<TaskKind>(taskKindAtOpen)
  // A reschedule needs a fresh time; keep the old one only for plain edits.
  const [runAt, setRunAt] = useState<Date | null>(() =>
    task && mode.type === 'edit' && taskKindAtOpen === 'oneTime' ? parseDateTimeExpression(task.expression) : null
  )
  const [rule, setRule] = useState<RecurringRule>(() =>
    task && taskKindAtOpen === 'recurring' ? expressionToRule(task.expression) : DEFAULT_RULE
  )
  const [title, setTitle] = useState(task?.title ?? '')
  const [instruction, setInstruction] = useState(task?.instruction ?? '')
  const [targetAgent, setTargetAgent] = useState(task?.target_agent || L1_VALUE)
  const [modelRef, setModelRef] = useState(task ? taskModelRef(task) : DEFAULT_MODEL)
  const [effort, setEffort] = useState(task?.reasoning_effort || '')
  // Until the user flips it, a new task's notify follows its kind: one-time
  // tasks are reminders and notify, recurring tasks stay quiet. An edit shows
  // the stored value and never changes it on its own.
  const [notifyChoice, setNotifyChoice] = useState<boolean | null>(null)
  const notify = notifyChoice ?? (task ? task.notify : kind === 'oneTime')
  const [advancedOpen, setAdvancedOpen] = useState(Boolean(task?.model_id || task?.reasoning_effort))
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  // Re-render the preview countdown while the dialog is open.
  const [now, setNow] = useState(() => new Date())

  useEffect(() => {
    if (!open) return
    if (mode.type === 'create') requestAnimationFrame(() => titleInputRef.current?.focus())
    const id = window.setInterval(() => setNow(new Date()), 30_000)
    return () => window.clearInterval(id)
  }, [open, mode.type])

  // ── model selection ──────────────────────────────────────────────────
  const defaultModel = resolveRouteModel(providers, models, defaultRef)
  const effectiveModel = (ref: string) =>
    ref === DEFAULT_MODEL ? defaultModel : findEnabledModel(providers, models, ref)
  const selectedModelUnavailable = modelRef !== DEFAULT_MODEL && models.length > 0 && !effectiveModel(modelRef)
  const selectableEfforts = declaredEfforts(effectiveModel(modelRef))
  const inheritedEffort = modelRef === DEFAULT_MODEL && selectableEfforts.includes(defaultEffort) ? defaultEffort : ''
  const effortLabel = (v: string) => (v === 'off' ? t('config.modelRouteEffortOff') : v)

  function handleModelChange(ref: string) {
    setModelRef(ref)
    if (!declaredEfforts(effectiveModel(ref)).includes(effort)) setEffort('')
  }

  const modelSummary = (() => {
    const name =
      modelRef === DEFAULT_MODEL
        ? defaultModelLabel
        : (() => {
            const m = effectiveModel(modelRef)
            return m ? m.name || m.id : t('cron.modelUnavailable', { model: modelRef })
          })()
    return effort ? `${name} · ${effortLabel(effort)}` : name
  })()

  // ── schedule ─────────────────────────────────────────────────────────
  const expression =
    kind === 'oneTime' ? (runAt ? formatDateTimeExpression(runAt) : '') : ruleToExpression(rule)

  const weeklyEmpty = kind === 'recurring' && rule.freq === 'weekly' && rule.weekdays.length === 0
  const customEmpty = kind === 'recurring' && rule.freq === 'custom' && !rule.cron.trim()
  const scheduleValid = kind === 'oneTime' ? runAt !== null : !weeklyEmpty && !customEmpty
  const runAtPast = kind === 'oneTime' && runAt !== null && runAt.getTime() <= now.getTime()
  const nextRecurring = kind === 'recurring' && scheduleValid ? nextCronRun(expression, now) : null
  const ruleDescription = kind === 'recurring' ? describeRule(rule) : null

  const canSave = scheduleValid && title.trim() !== '' && instruction.trim() !== '' && !saving

  function patchRule(patch: Partial<RecurringRule>) {
    setRule((r) => ({ ...r, ...patch }))
  }

  function handleFreqChange(freq: RecurringFreq) {
    setRule((r) => {
      // Entering custom mode seeds the field with what the builder showed.
      if (freq === 'custom') return { ...r, freq, cron: r.freq === 'custom' ? r.cron : ruleToExpression(r) }
      return { ...r, freq, weekdays: r.weekdays.length ? r.weekdays : [1] }
    })
  }

  function toggleWeekday(d: number) {
    setRule((r) => ({
      ...r,
      weekdays: r.weekdays.includes(d) ? r.weekdays.filter((x) => x !== d) : [...r.weekdays, d],
    }))
  }

  async function handleSave() {
    if (!canSave) {
      setError(t('cron.requiredFields'))
      return
    }
    setSaving(true)
    setError(null)
    try {
      const selection = { ...splitModelRef(modelRef), reasoning_effort: effort }
      let saved: CronTask
      if (task) {
        // Send the model only when it changed, so a task whose model was later
        // disabled can still be edited in other ways.
        const modelChanged =
          modelRef !== taskModelRef(task) || selection.reasoning_effort !== (task.reasoning_effort || '')
        saved = await updateCronTask(task.id, {
          title: title.trim(),
          ...(modelChanged ? selection : {}),
          expression,
          instruction: instruction.trim(),
          target_agent: targetAgent,
          notify,
          // The backend keeps completed/failed tasks unscheduled unless reactivated.
          // A plain edit of a finished one-time task must not revive it: its old
          // time is in the past, so it would run again immediately.
          ...(isReschedule || (kind === 'recurring' && (task.status === 'completed' || task.status === 'failed'))
            ? { status: 'active' as const }
            : {}),
        })
      } else {
        saved = await createCronTask({
          title: title.trim(),
          ...selection,
          expression,
          instruction: instruction.trim(),
          target_agent: targetAgent,
          notify,
        })
      }
      onSaved(saved, kind)
    } catch (err) {
      setError(err instanceof Error ? err.message : t('cron.failedToSave'))
    } finally {
      setSaving(false)
    }
  }

  const dialogTitle = isReschedule
    ? t('cron.reschedule')
    : task
      ? t('cron.editTask')
      : kind === 'oneTime'
        ? t('cron.newOneTime')
        : t('cron.newRecurring')

  const saveLabel = saving
    ? t('cron.saving')
    : isReschedule
      ? t('cron.reschedule')
      : task
        ? t('cron.saveChanges')
        : kind === 'oneTime'
          ? t('cron.createOneTime')
          : t('cron.createRecurring')

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2 text-base">
            {kind === 'oneTime' ? (
              <AlarmClock className="h-4 w-4 text-primary" />
            ) : (
              <Repeat className="h-4 w-4 text-primary" />
            )}
            {dialogTitle}
          </DialogTitle>
        </DialogHeader>

        <form
          className="space-y-5 py-1"
          onSubmit={(e) => {
            e.preventDefault()
            void handleSave()
          }}
        >
          {/* ── Kind ─────────────────────────────────────────────── */}
          {!isReschedule && (
            <div role="radiogroup" aria-label={t('cron.kindLabel')} className="grid grid-cols-2 gap-2">
              {(['oneTime', 'recurring'] as const).map((k) => {
                const selected = kind === k
                const Icon = k === 'oneTime' ? AlarmClock : Repeat
                return (
                  <button
                    key={k}
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    onClick={() => setKind(k)}
                    className={cn(
                      'flex items-start gap-2.5 rounded-lg border px-3 py-2.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50',
                      selected
                        ? 'border-primary/50 bg-primary/10'
                        : 'border-border/60 hover:border-primary/30 hover:bg-muted/30'
                    )}
                  >
                    <Icon className={cn('mt-0.5 h-4 w-4 shrink-0', selected ? 'text-primary' : 'text-muted-foreground')} />
                    <span className="min-w-0">
                      <span className={cn('block text-sm font-medium', selected ? 'text-foreground' : 'text-muted-foreground')}>
                        {k === 'oneTime' ? t('cron.kindOneTime') : t('cron.kindRecurring')}
                      </span>
                      <span className="block text-[11px] leading-snug text-muted-foreground">
                        {k === 'oneTime' ? t('cron.kindOneTimeDesc') : t('cron.kindRecurringDesc')}
                      </span>
                    </span>
                  </button>
                )
              })}
            </div>
          )}

          {/* ── When ─────────────────────────────────────────────── */}
          <fieldset className="space-y-2">
            <legend className="mb-1.5 text-xs font-medium text-muted-foreground">
              {kind === 'oneTime' ? t('cron.runAtLabel') : t('cron.repeatLabel')}
            </legend>

            {kind === 'oneTime' ? (
              <>
                <input
                  id="cron-runat-input"
                  type="datetime-local"
                  aria-label={t('cron.runAtLabel')}
                  value={toPickerValue(runAt)}
                  onChange={(e) => setRunAt(fromPickerValue(e.target.value))}
                  className={cn(inputClass, 'font-mono [color-scheme:light] dark:[color-scheme:dark]')}
                />
                <div className="flex flex-wrap gap-1.5">
                  {QUICK_PICKS.map(({ key, at }) => (
                    <button
                      key={key}
                      type="button"
                      className={chipClass(false)}
                      onClick={() => {
                        const n = new Date()
                        setNow(n)
                        setRunAt(ceilMinute(at(n)))
                      }}
                    >
                      {t(key)}
                    </button>
                  ))}
                </div>
              </>
            ) : (
              <>
                <div role="radiogroup" aria-label={t('cron.repeatLabel')} className="flex flex-wrap gap-1.5">
                  {FREQS.map((f) => (
                    <button
                      key={f}
                      type="button"
                      role="radio"
                      aria-checked={rule.freq === f}
                      className={chipClass(rule.freq === f)}
                      onClick={() => handleFreqChange(f)}
                    >
                      {t(`cron.freq_${f}`)}
                    </button>
                  ))}
                </div>

                {rule.freq === 'weekly' && (
                  <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label={t('cron.onWeekdays')}>
                    {WEEK_ORDER.map((d) => (
                      <button
                        key={d}
                        type="button"
                        aria-pressed={rule.weekdays.includes(d)}
                        className={cn(chipClass(rule.weekdays.includes(d)), 'w-11 px-0')}
                        onClick={() => toggleWeekday(d)}
                      >
                        {weekdayName(d)}
                      </button>
                    ))}
                  </div>
                )}

                {rule.freq !== 'custom' && (
                  <div className="flex flex-wrap items-center gap-2">
                    {rule.freq === 'monthly' && (
                      <label className="flex items-center gap-2 text-xs text-muted-foreground">
                        {t('cron.onMonthDay')}
                        <Select
                          aria-label={t('cron.onMonthDay')}
                          className="w-20"
                          options={Array.from({ length: 31 }, (_, i) => ({ value: String(i + 1), label: String(i + 1) }))}
                          value={String(rule.monthDay)}
                          onChange={(v) => patchRule({ monthDay: Number(v) })}
                        />
                      </label>
                    )}
                    {rule.freq === 'hourly' ? (
                      <div className="flex items-center gap-2 text-xs text-muted-foreground">
                        {t('cron.atMinute')}
                        <Select
                          aria-label={t('cron.atMinute')}
                          className="w-20 font-mono"
                          options={MINUTE_OPTIONS}
                          value={String(rule.minute)}
                          onChange={(v) => patchRule({ minute: Number(v) })}
                        />
                      </div>
                    ) : (
                      <div className="flex items-center gap-2 text-xs text-muted-foreground">
                        {t('cron.atTime')}
                        <Select
                          aria-label={t('cron.hourLabel')}
                          className="w-20 font-mono"
                          options={HOUR_OPTIONS}
                          value={String(rule.hour)}
                          onChange={(v) => patchRule({ hour: Number(v) })}
                        />
                        <span className="font-mono text-sm text-foreground">:</span>
                        <Select
                          aria-label={t('cron.minuteLabel')}
                          className="w-20 font-mono"
                          options={MINUTE_OPTIONS}
                          value={String(rule.minute)}
                          onChange={(v) => patchRule({ minute: Number(v) })}
                        />
                      </div>
                    )}
                  </div>
                )}

                {rule.freq === 'custom' && (
                  <div className="space-y-1">
                    <input
                      id="cron-expr-input"
                      type="text"
                      aria-label={t('cron.cronLabel')}
                      value={rule.cron}
                      onChange={(e) => patchRule({ cron: e.target.value })}
                      placeholder="*/15 9-18 * * 1-5"
                      className={cn(inputClass, 'font-mono')}
                      autoComplete="off"
                      spellCheck={false}
                    />
                    <p className="px-0.5 text-[11px] leading-relaxed text-muted-foreground">{t('cron.cronHelp')}</p>
                  </div>
                )}
              </>
            )}

            {/* Live preview — answers "when will this actually run?" */}
            <SchedulePreview
              tone={
                runAtPast
                  ? 'warning'
                  : weeklyEmpty
                    ? 'error'
                    : (kind === 'oneTime' && runAt) || nextRecurring
                      ? 'ok'
                      : 'muted'
              }
            >
              {kind === 'oneTime'
                ? runAt === null
                  ? t('cron.pickTimeHint')
                  : runAtPast
                    ? t('cron.previewPast')
                    : t('cron.previewOneTime', { time: formatAbsolute(runAt), relative: formatRelative(runAt, now) })
                : weeklyEmpty
                  ? t('cron.pickWeekday')
                  : customEmpty
                    ? t('cron.cronHelpShort')
                    : nextRecurring
                      ? [
                          ruleDescription,
                          t('cron.previewNext', {
                            time: formatAbsolute(nextRecurring),
                            relative: formatRelative(nextRecurring, now),
                          }),
                        ]
                          .filter(Boolean)
                          .join(' · ')
                      : t('cron.previewUnknown')}
            </SchedulePreview>
            {kind === 'recurring' && rule.freq === 'monthly' && rule.monthDay > 28 && (
              <p className="px-0.5 text-[11px] text-muted-foreground">{t('cron.monthDayHint')}</p>
            )}
          </fieldset>

          {/* ── What ─────────────────────────────────────────────── */}
          <div className="space-y-4 border-t border-border/40 pt-4">
            <div className="flex flex-col gap-1.5">
              <label htmlFor="cron-title-input" className="text-xs font-medium text-muted-foreground">
                {t('cron.taskTitle')}
              </label>
              <input
                id="cron-title-input"
                ref={titleInputRef}
                type="text"
                value={title}
                onChange={(e) => setTitle(e.target.value)}
                maxLength={100}
                placeholder={kind === 'oneTime' ? t('cron.titlePlaceholderOneTime') : t('cron.titlePlaceholder')}
                className={inputClass}
                autoComplete="off"
              />
            </div>

            <Textarea
              id="cron-instr-input"
              label={t('cron.instruction')}
              // ui/Textarea's Field.Label is not wired to the native control.
              aria-label={t('cron.instruction')}
              value={instruction}
              onChange={(e) => setInstruction(e.target.value)}
              placeholder={t('cron.instrPlaceholder')}
              rows={5}
              className="field-sizing-content min-h-28 max-h-[40vh]"
            />

            <Select
              label={t('cron.target')}
              options={teamOptions}
              value={targetAgent}
              onChange={setTargetAgent}
              id="cron-agent-select"
            />

            <div className="flex items-start justify-between gap-3">
              <div className="min-w-0">
                <label htmlFor="cron-notify-switch" className="block text-xs font-medium text-muted-foreground">
                  {t('cron.notify')}
                </label>
                <p className="text-[11px] leading-snug text-muted-foreground/80">{t('cron.notifyHint')}</p>
              </div>
              <Switch id="cron-notify-switch" checked={notify} onCheckedChange={setNotifyChoice} />
            </div>
          </div>

          {/* ── Advanced: model + effort ─────────────────────────── */}
          <div className="rounded-lg border border-border/40">
            <button
              type="button"
              aria-expanded={advancedOpen}
              onClick={() => setAdvancedOpen((v) => !v)}
              className="flex w-full items-center gap-2 px-3 py-2 text-left text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50 rounded-lg"
            >
              <ChevronRight
                className={cn('h-3.5 w-3.5 text-muted-foreground transition-transform duration-150', advancedOpen && 'rotate-90')}
              />
              <span className="font-medium text-foreground">{t('cron.advanced')}</span>
              {!advancedOpen && (
                <span
                  className={cn('ml-auto truncate', selectedModelUnavailable ? 'text-destructive' : 'text-muted-foreground')}
                >
                  {modelSummary}
                </span>
              )}
            </button>
            {advancedOpen && (
              <div className="grid gap-1.5 border-t border-border/40 px-3 py-3">
                <span className="text-xs font-medium text-muted-foreground">{t('cron.model')}</span>
                <div className="grid grid-cols-[minmax(0,1fr)_10rem] gap-2">
                  <ModelSelectField
                    aria-label={t('cron.model')}
                    providers={providers}
                    models={models}
                    value={modelRef}
                    onChange={handleModelChange}
                    extraOption={{ value: DEFAULT_MODEL, label: defaultModelLabel }}
                  />
                  <Select
                    aria-label={t('cron.modelEffort')}
                    id="cron-effort-select"
                    disabled={selectableEfforts.length === 0}
                    options={[
                      {
                        value: EFFORT_AUTO,
                        label:
                          selectableEfforts.length === 0
                            ? t('cron.effortUnsupported')
                            : inheritedEffort
                              ? t('cron.effortInherit', { effort: effortLabel(inheritedEffort) })
                              : t('cron.effortAuto'),
                      },
                      ...selectableEfforts.map((value) => ({ value, label: effortLabel(value) })),
                    ]}
                    value={selectableEfforts.includes(effort) ? effort : EFFORT_AUTO}
                    onChange={(value) => setEffort(value === EFFORT_AUTO ? '' : value)}
                  />
                </div>
                {selectedModelUnavailable ? (
                  <p className="px-0.5 text-[11px] leading-relaxed text-destructive">
                    {t('cron.modelUnavailable', { model: modelRef })} — {t('cron.modelUnavailableHint')}
                  </p>
                ) : (
                  <p className="px-0.5 text-[11px] leading-relaxed text-muted-foreground">{t('cron.modelHelp')}</p>
                )}
              </div>
            )}
          </div>

          {error && (
            <p role="alert" className="text-xs font-medium text-destructive">
              {error}
            </p>
          )}

          {/* Hidden submit so Enter in a text input saves. */}
          <button type="submit" hidden aria-hidden tabIndex={-1} />
        </form>

        <DialogFooter>
          <Button size="sm" onClick={handleSave} disabled={!canSave} id="cron-save-btn">
            {saveLabel}
          </Button>
          <Button variant="outline" size="sm" onClick={() => onOpenChange(false)} disabled={saving}>
            {t('common.cancel')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function SchedulePreview({
  tone,
  children,
}: {
  tone: 'ok' | 'warning' | 'error' | 'muted'
  children: React.ReactNode
}) {
  const Icon = tone === 'warning' || tone === 'error' ? AlertTriangle : CalendarClock
  return (
    <p
      aria-live="polite"
      data-testid="cron-schedule-preview"
      className={cn(
        'flex items-start gap-1.5 rounded-md px-2.5 py-2 text-xs leading-relaxed',
        tone === 'ok' && 'bg-primary/5 text-foreground',
        tone === 'warning' && 'bg-[var(--warning)]/10 text-[var(--warning)]',
        tone === 'error' && 'bg-destructive/10 text-destructive',
        tone === 'muted' && 'bg-muted/30 text-muted-foreground'
      )}
    >
      <Icon className="mt-0.5 h-3.5 w-3.5 shrink-0" />
      <span>{children}</span>
    </p>
  )
}
