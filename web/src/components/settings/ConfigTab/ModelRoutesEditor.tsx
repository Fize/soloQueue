import { useTranslation } from '@/lib/i18n'
import { Select } from '@/components/ui/select'
import type { LLMModel, LLMProvider, ModelRoutesConfig } from '@/types'

/** Closed vocabulary, in the order the session picker renders it. */
const EFFORT_ORDER = ['off', 'low', 'medium', 'high', 'xhigh', 'max']

const AUTO_VALUE = '__auto__'
const SAME_AS_DEFAULT = '__same__'
const EFFORT_AUTO = '__effort_auto__'

/** The efforts a model declares, in render order; empty for a model that never thinks. */
export function declaredEfforts(model: LLMModel | undefined): string[] {
  const declared = model?.thinking?.reasoningEfforts ?? []
  return EFFORT_ORDER.filter((effort) => declared.includes(effort))
}

function enabledModels(providers: LLMProvider[], models: LLMModel[]): LLMModel[] {
  const enabledProviders = new Set(providers.filter((p) => p.enabled).map((p) => p.id))
  return models.filter((m) => m.enabled && enabledProviders.has(m.providerId))
}

/**
 * The model a route resolves to, mirroring the backend: the referenced model if
 * it is enabled, otherwise the first enabled model of the first enabled provider.
 * Used to decide which efforts the route may offer.
 */
export function resolveRouteModel(
  providers: LLMProvider[],
  models: LLMModel[],
  ref: string,
): LLMModel | undefined {
  const usable = enabledModels(providers, models)
  const exact = usable.find((m) => `${m.providerId}:${m.id}` === ref)
  if (exact) return exact
  for (const provider of providers) {
    if (!provider.enabled) continue
    const first = usable.find((m) => m.providerId === provider.id)
    if (first) return first
  }
  return undefined
}

interface ModelRoutesEditorProps {
  providers: LLMProvider[]
  models: LLMModel[]
  value: ModelRoutesConfig
  onChange: (value: ModelRoutesConfig) => void
}

/** Default and background model routes, each with its own thinking effort. */
export function ModelRoutesEditor({ providers, models, value, onChange }: ModelRoutesEditorProps) {
  const { t } = useTranslation()
  const usable = enabledModels(providers, models)
  const modelOptions = usable.map((m) => ({ value: `${m.providerId}:${m.id}`, label: `${m.providerId}:${m.id} (${m.name})` }))
  const isListed = (ref: string) => modelOptions.some((o) => o.value === ref)

  const defaultModel = resolveRouteModel(providers, models, value.default)
  const backgroundModel = value.background && isListed(value.background)
    ? resolveRouteModel(providers, models, value.background)
    : defaultModel

  const defaultEfforts = declaredEfforts(defaultModel)
  // For background work "off" and "not set" mean the same, so it is one choice.
  const backgroundEfforts = declaredEfforts(backgroundModel).filter((effort) => effort !== 'off')

  const defaultEffort = defaultEfforts.includes(value.defaultEffort ?? '') ? (value.defaultEffort ?? '') : ''
  const backgroundEffort = backgroundEfforts.includes(value.backgroundEffort ?? '') ? (value.backgroundEffort ?? '') : ''

  /** An effort is only meaningful for a model that declares it; drop it when the model changes. */
  const keepEffort = (effort: string | undefined, model: LLMModel | undefined) =>
    declaredEfforts(model).includes(effort ?? '') ? (effort ?? '') : ''

  const setDefault = (ref: string) => {
    const next = ref === AUTO_VALUE ? '' : ref
    const model = resolveRouteModel(providers, models, next)
    onChange({ ...value, default: next, defaultEffort: keepEffort(value.defaultEffort, model) })
  }

  const setBackground = (ref: string) => {
    const next = ref === SAME_AS_DEFAULT ? '' : ref
    const model = next ? resolveRouteModel(providers, models, next) : defaultModel
    onChange({ ...value, background: next, backgroundEffort: keepEffort(value.backgroundEffort, model) })
  }

  const effortLabel = (effort: string) => (effort === 'off' ? t('config.modelRouteEffortOff') : effort)

  return (
    <div className="grid gap-3">
      {/* Default model */}
      <div className="grid gap-2 rounded-lg border bg-muted/30 p-3">
        <span className="text-sm font-semibold text-foreground">{t('config.modelRouteDefault')}</span>
        <p className="text-xs text-muted-foreground leading-relaxed">{t('config.modelRouteDefaultDesc')}</p>
        <div className="min-w-0">
          <Select
            aria-label={t('config.modelRouteDefault')}
            value={isListed(value.default) ? value.default : AUTO_VALUE}
            onChange={setDefault}
            placeholder={t('config.llmSelectModel')}
            options={[{ value: AUTO_VALUE, label: t('config.modelRouteAuto') }, ...modelOptions]}
          />
        </div>
        <div className="min-w-0">
          <span className="text-xs font-semibold text-muted-foreground">{t('config.modelRouteEffort')}</span>
          <Select
            aria-label={`${t('config.modelRouteDefault')}: ${t('config.modelRouteEffort')}`}
            value={defaultEffort || EFFORT_AUTO}
            onChange={(v) => onChange({ ...value, defaultEffort: v === EFFORT_AUTO ? '' : v })}
            disabled={defaultEfforts.length === 0}
            options={[
              { value: EFFORT_AUTO, label: t('config.modelRouteEffortAuto') },
              ...defaultEfforts.map((effort) => ({ value: effort, label: effortLabel(effort) })),
            ]}
          />
          <p className="mt-1 text-[10px] text-muted-foreground leading-relaxed">
            {defaultEfforts.length === 0 ? t('config.modelRouteEffortUnsupported') : t('config.modelRouteEffortDefaultHint')}
          </p>
        </div>
      </div>

      {/* Background model */}
      <div className="grid gap-2 rounded-lg border bg-muted/30 p-3">
        <span className="text-sm font-semibold text-foreground">{t('config.modelRouteBackground')}</span>
        <p className="text-xs text-muted-foreground leading-relaxed">{t('config.modelRouteBackgroundDesc')}</p>
        <div className="min-w-0">
          <Select
            aria-label={t('config.modelRouteBackground')}
            value={value.background && isListed(value.background) ? value.background : SAME_AS_DEFAULT}
            onChange={setBackground}
            placeholder={t('config.llmSelectModel')}
            options={[{ value: SAME_AS_DEFAULT, label: t('config.modelRouteBackgroundSame') }, ...modelOptions]}
          />
        </div>
        <div className="min-w-0">
          <span className="text-xs font-semibold text-muted-foreground">{t('config.modelRouteEffort')}</span>
          <Select
            aria-label={`${t('config.modelRouteBackground')}: ${t('config.modelRouteEffort')}`}
            value={backgroundEffort || EFFORT_AUTO}
            onChange={(v) => onChange({ ...value, backgroundEffort: v === EFFORT_AUTO ? '' : v })}
            disabled={backgroundEfforts.length === 0}
            options={[
              { value: EFFORT_AUTO, label: t('config.modelRouteBackgroundEffortOff') },
              ...backgroundEfforts.map((effort) => ({ value: effort, label: effortLabel(effort) })),
            ]}
          />
          <p className="mt-1 text-[10px] text-muted-foreground leading-relaxed">
            {backgroundEfforts.length === 0 ? t('config.modelRouteEffortUnsupported') : t('config.modelRouteBackgroundEffortHint')}
          </p>
        </div>
      </div>
    </div>
  )
}
