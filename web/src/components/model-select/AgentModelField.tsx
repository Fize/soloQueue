import { useTranslation } from '@/lib/i18n'
import { Select } from '@/components/ui/select'
import type { LLMModel, LLMProvider } from '@/types'
import { ModelSelectField } from './ModelSelectField'
import { resolveRouteModel } from './ModelSelectPanel'
import { declaredEfforts, keepEffort } from './efforts'

/** ModelSelectField value for "inherit the leader's model". */
const INHERIT = '__inherit__'
const EFFORT_AUTO = '__effort_auto__'

export interface AgentModelValue {
  /** `provider:id`, or '' when none is configured. */
  model: string
  /** One of the model's declared efforts, or '' to let the provider decide. */
  effort: string
}

interface AgentModelFieldProps {
  providers: LLMProvider[]
  models: LLMModel[]
  isLeader: boolean
  value: AgentModelValue
  onChange: (value: AgentModelValue) => void
  /** The leader's own work runs on a local CLI, so it needs no model. */
  optional?: boolean
  /** Flag a leader that has no model yet (after a save attempt). */
  showRequired?: boolean
}

/**
 * Model and thinking effort an agent runs on. A team leader must configure a
 * model; a member may leave it empty to inherit its leader's model and effort,
 * so the effort is only offered once a model is chosen.
 */
export function AgentModelField({ providers, models, isLeader, value, onChange, optional = false, showRequired = false }: AgentModelFieldProps) {
  const { t } = useTranslation()
  const chosen = value.model ? resolveRouteModel(providers, models, value.model) : undefined
  const chosenAvailable = !!chosen && `${chosen.providerId}:${chosen.id}` === value.model
  const unavailable = !!value.model && models.length > 0 && !chosenAvailable
  const efforts = chosenAvailable ? declaredEfforts(chosen) : []
  const effortLabel = (effort: string) => (effort === 'off' ? t('config.modelRouteEffortOff') : effort)

  const setModel = (ref: string) => {
    const next = ref === INHERIT ? '' : ref
    const model = next ? resolveRouteModel(providers, models, next) : undefined
    onChange({ model: next, effort: next ? keepEffort(value.effort, model) : '' })
  }

  const required = isLeader && !optional
  let hint = isLeader && optional ? t('teams.modelHarnessHelp') : isLeader ? t('teams.modelLeaderHelp') : t('teams.modelMemberHelp')
  let hintIsError = false
  if (unavailable) {
    hint = t('teams.modelUnavailable', { model: value.model })
    hintIsError = true
  } else if (required && !value.model && showRequired) {
    hint = t('teams.modelLeaderRequired')
    hintIsError = true
  }

  return (
    <div className="grid gap-1.5">
      <span className="text-xs font-semibold text-muted-foreground">
        {t('teams.agentModel')}
        {required && <span className="text-destructive"> *</span>}
      </span>
      <div className="grid grid-cols-[minmax(0,1fr)_10rem] gap-2">
        <ModelSelectField
          aria-label={t('teams.agentModel')}
          providers={providers}
          models={models}
          value={value.model || (required ? '' : INHERIT)}
          onChange={setModel}
          extraOption={required ? undefined : { value: INHERIT, label: isLeader ? t('teams.modelGlobalDefault') : t('teams.modelInherit') }}
          placeholder={unavailable ? value.model : t('config.llmSelectModel')}
        />
        <Select
          aria-label={`${t('teams.agentModel')}: ${t('config.modelRouteEffort')}`}
          value={efforts.includes(value.effort) ? value.effort : EFFORT_AUTO}
          onChange={(v) => onChange({ ...value, effort: v === EFFORT_AUTO ? '' : v })}
          disabled={efforts.length === 0}
          options={[
            {
              value: EFFORT_AUTO,
              label: !value.model
                ? isLeader
                  ? t('config.modelRouteEffort')
                  : t('teams.effortInherit')
                : efforts.length === 0
                  ? t('config.modelRouteEffortUnsupported')
                  : t('config.modelRouteEffortAuto'),
            },
            ...efforts.map((effort) => ({ value: effort, label: effortLabel(effort) })),
          ]}
        />
      </div>
      <p className={hintIsError ? 'text-[10px] text-destructive leading-relaxed' : 'text-[10px] text-muted-foreground leading-relaxed'}>
        {hint}
      </p>
    </div>
  )
}
