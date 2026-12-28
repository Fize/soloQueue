import { useEffect, useRef, useState } from 'react'
import { checkHarness, listHarnesses } from '@/lib/api'
import { HARNESSES, harnessName, type HarnessOption } from '@/lib/harness'
import { useTranslation } from '@/lib/i18n'
import { Select } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import type { HarnessRef, HarnessStatus } from '@/types'

/** Select values for "nothing chosen"; the control has no empty value. */
const BUILTIN = '__builtin__'
const DEFAULT = '__default__'

interface HarnessFieldProps {
  /** null is the built-in engine. */
  value: HarnessRef | null
  onChange: (value: HarnessRef | null) => void
}

/** Keeps a stored value selectable that the CLI does not list (any more). */
function withCurrent(options: { value: string; label: string }[], current?: string) {
  return current && !options.some((o) => o.value === current)
    ? [...options, { value: current, label: current }]
    : options
}

/** Who does a team leader's work: the built-in engine or a CLI on this machine. */
export function HarnessField({ value, onChange }: HarnessFieldProps) {
  const { t } = useTranslation()
  const id = value?.id
  const name = id ? harnessName(id) : ''
  // More of them can be added in settings.yaml.
  const [harnesses, setHarnesses] = useState<readonly HarnessOption[]>(HARNESSES)
  useEffect(() => {
    let active = true
    listHarnesses()
      .then((list) => active && setHarnesses(list))
      .catch(() => {}) // the built-in ones stay on offer
    return () => {
      active = false
    }
  }, [])

  return (
    <div className="grid gap-1.5">
      <span className="text-xs font-semibold text-muted-foreground">{t('harness.engine')}</span>
      <Select
        aria-label={t('harness.engine')}
        value={id ?? BUILTIN}
        onChange={(next) =>
          next !== (id ?? BUILTIN) &&
          onChange(next === BUILTIN ? null : { id: next, cross_team: value?.cross_team })
        }
        options={[
          { value: BUILTIN, label: t('harness.builtin') },
          ...withCurrent(
            harnesses.map((h) => ({
              value: h.id,
              label: h.experimental ? `${h.name} (${t('harness.experimental')})` : h.name,
            })),
            id
          ),
        ]}
      />
      <p className="text-[10px] leading-relaxed text-muted-foreground">{t('harness.engineHint')}</p>
      {value && (
        <>
          <HarnessChoices key={value.id} value={value} onChange={onChange} />
          <p className="text-[10px] leading-relaxed text-muted-foreground">
            {t('harness.help', { name })}
          </p>
          <div className="flex items-start justify-between gap-3 rounded-md border border-border/60 px-3 py-2">
            <div className="grid gap-0.5">
              <span className="text-xs font-medium">{t('harness.delegate')}</span>
              <span className="text-[10px] leading-relaxed text-muted-foreground">
                {t('harness.delegateHelp')}
              </span>
            </div>
            <Switch
              aria-label={t('harness.delegate')}
              checked={value.cross_team !== false}
              onCheckedChange={(on) => onChange({ ...value, cross_team: on ? undefined : false })}
            />
          </div>
        </>
      )}
    </div>
  )
}

export function HarnessChoices({
  value,
  onChange,
  session,
}: {
  value: HarnessRef
  onChange: (value: HarnessRef) => void
  session?: string
}) {
  const { t } = useTranslation()
  const id = value.id
  const [checked, setChecked] = useState<{
    id: string
    status?: HarnessStatus
    error?: string
  } | null>(null)

  const [refresh, setRefresh] = useState(0)
  const consumed = useRef(0)
  useEffect(() => {
    let active = true
    const force = consumed.current !== refresh
    consumed.current = refresh
    checkHarness(id, force, session, value.model)
      .then((status) => {
        if (!active) return
        setChecked((old) =>
          status.state !== 'ready' && old?.status?.state === 'ready'
            ? { ...old, error: status.detail || status.state }
            : { id, status }
        )
      })
      .catch((err) => {
        if (active)
          setChecked((old) => ({
            ...old,
            id,
            error: err instanceof Error ? err.message : String(err),
          }))
      })
    return () => {
      active = false
    }
  }, [id, session, value.model, refresh])

  const current = checked?.id === id ? checked : null
  const models = current?.status?.models ?? []
  const model = models.find((m) => (value.model ? m.id === value.model : m.current))
  const problem =
    current?.error ??
    (current?.status && current.status.state !== 'ready' ? current.status.detail : undefined)
  const name = id ? harnessName(id) : ''

  const setModel = (next: string) => {
    if (next === DEFAULT) return onChange({ ...value, model: undefined, effort: undefined })
    const efforts = models.find((m) => m.id === next)?.efforts ?? []
    onChange({
      ...value,
      model: next,
      effort: value.effort && efforts.includes(value.effort) ? value.effort : undefined,
    })
  }

  const modelOptions = withCurrent(
    models.map((m) => ({ value: m.id, label: m.name || m.id })),
    value?.model
  )
  // Which efforts exist depends on the model.
  const effortOptions = withCurrent(
    (model?.efforts ?? []).map((e) => ({ value: e, label: e })),
    value?.effort
  )

  return (
    <>
      <div
        className={
          effortOptions.length ? 'grid grid-cols-[minmax(0,1fr)_min(40%,10rem)] gap-2' : 'grid'
        }
      >
        <Select
          aria-label={t('harness.model')}
          value={value.model || DEFAULT}
          onChange={setModel}
          options={[{ value: DEFAULT, label: t('harness.modelDefault') }, ...modelOptions]}
        />
        {effortOptions.length > 0 && (
          <Select
            aria-label={`${t('harness.model')}: ${t('config.modelRouteEffort')}`}
            value={value.effort || DEFAULT}
            onChange={(next) => onChange({ ...value, effort: next === DEFAULT ? undefined : next })}
            options={[{ value: DEFAULT, label: t('harness.effortDefault') }, ...effortOptions]}
          />
        )}
      </div>
      {(!current || (model?.efforts === null && !problem)) && (
        <p role="status" className="text-[10px] text-muted-foreground">
          {t('harness.checking')}
        </p>
      )}
      {problem && (
        <p role="alert" className="text-[10px] leading-relaxed text-destructive">
          {t('harness.unavailable', { name, detail: problem })}
        </p>
      )}

      <button
        type="button"
        className="justify-self-start text-xs text-muted-foreground hover:text-foreground"
        onClick={() => setRefresh((n) => n + 1)}
      >
        {t('harness.check')}
      </button>
    </>
  )
}
