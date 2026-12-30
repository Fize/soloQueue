import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ChevronDown } from 'lucide-react'
import { toast } from 'sonner'
import { getModelRoutes, listModels, listProviders } from '@/lib/api'
import type { LLMModel, LLMProvider } from '@/types'
import type { SessionModelSelection, SessionModelState, SessionModelView } from '@/types/chat'
import { cn, getProviderColorVar } from '@/lib/utils'
import { useTranslation } from '@/lib/i18n'
import { ModelSelectPanel, groupEnabledModels, modelRef, resolveRouteModel } from '@/components/model-select/ModelSelectPanel'
import { useAnchoredPanel } from '@/components/model-select/useAnchoredPanel'

const PANEL_WIDTH = 440
const PANEL_MAX_HEIGHT = 420
/** Below this viewport width the provider rail becomes a chip row. */
const STACK_BELOW = 640

// Effort values are API parameters; render the vocabulary verbatim so the UI
// and the configured capability list always use the same names.
const EFFORT_DISPLAY: Record<string, string> = {
  off: 'Off',
  low: 'Low',
  medium: 'Medium',
  high: 'High',
  xhigh: 'XHigh',
  max: 'Max',
}

export type ComposerTier = 'A' | 'B' | 'C'

const NAME_WIDTH: Record<ComposerTier, number> = { A: 128, B: 96, C: 64 }

export interface ModelPickerProps {
  /** Server-reported state for the active session; null while loading. */
  state: SessionModelState | null
  /** True while a PUT is in flight. */
  saving?: boolean
  unstarted?: boolean
  /** The composer cannot change the model (no session, offline). */
  disabled?: boolean
  /** Composer width tier; narrows the trigger and hides the provider and effort text. */
  tier?: ComposerTier
  /** Resolves false when the server rejected the change; undefined while it waits on the user. */
  onSelect: (selection: SessionModelSelection) => Promise<boolean | void> | boolean | void
}

function effortLabel(value: string): string {
  return EFFORT_DISPLAY[value] ?? value
}

function refOf(view: { provider_id: string; model_id: string } | null | undefined): string {
  return view && view.provider_id && view.model_id ? `${view.provider_id}:${view.model_id}` : ''
}

/**
 * Model + thinking effort for the composer meta row. Every session runs on a
 * concrete model: one the user chose, or else the configured default, which is
 * shown checked. The panel keeps the model search list and the effort radios as
 * siblings: a listbox may not own a second composite widget.
 */
export function ModelPicker({
  state,
  unstarted,
  saving = false,
  disabled = false,
  tier = 'A',
  onSelect,
}: ModelPickerProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [models, setModels] = useState<LLMModel[]>([])
  const [providers, setProviders] = useState<LLMProvider[]>([])
  const [defaultRoute, setDefaultRoute] = useState('')
  const [loading, setLoading] = useState(false)
  const [loaded, setLoaded] = useState(false)
  const [stacked, setStacked] = useState(false)
  const [receipt, setReceipt] = useState('')
  const [live, setLive] = useState('')
  const triggerRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  const loadingRef = useRef(false)

  const loadModels = useCallback(() => {
    if (loadingRef.current) return
    loadingRef.current = true
    setLoading(true)
    // The default route only names the model a new chat will run; losing it
    // must not cost the catalog.
    const routes = Promise.resolve()
      .then(() => getModelRoutes())
      .catch(() => null)
    Promise.resolve()
      .then(() => Promise.all([listModels(), listProviders(), routes]))
      .then(([nextModels, nextProviders, nextRoutes]) => {
        setLoaded(true)
        setModels(nextModels || [])
        setProviders(nextProviders || [])
        setDefaultRoute(nextRoutes?.default ?? '')
      })
      .catch(() => {})
      .finally(() => {
        loadingRef.current = false
        setLoading(false)
      })
  }, [])

  // The trigger names the provider, so the catalog is needed before any click.
  useEffect(() => {
    loadModels()
  }, [loadModels])

  const options = useMemo(() => groupEnabledModels(providers, models).flatMap((g) => g.models), [models, providers])

  const missingLeader = unstarted && loaded && state?.source === 'leader' &&
    !options.some((model) => modelRef(model) === refOf(state.effective))
  const effective = missingLeader ? null : state?.effective
  const selection = state?.selection
  const selectedRef = refOf(selection)
  // Auto mode of a team session runs on the leader's configured model; when
  // that model is unavailable nothing runs, so no default stands in for it.
  const autoSource = selection ? undefined : missingLeader ? 'leader_unavailable' : state?.source
  const leaderUnavailable = autoSource === 'leader_unavailable'
  // A chat that does not exist yet has no server view; it will run the
  // configured default, resolved the way the backend resolves it.
  const defaultModel = useMemo(
    () => (effective || leaderUnavailable ? undefined : resolveRouteModel(providers, models, defaultRoute)),
    [effective, leaderUnavailable, providers, models, defaultRoute],
  )
  const runningRef = refOf(effective) || (defaultModel ? modelRef(defaultModel) : '')
  // No session choice means the default model is running; that is the checked row.
  const checkedRef = selectedRef || runningRef
  // Without a session choice the effort is the one auto mode runs with (a team
  // leader's configured effort); none means the provider decides.
  const effort = selection ? (selection.reasoning_effort ?? '') : (effective?.reasoning_effort ?? '')
  const runningModel = options.find((m) => modelRef(m) === runningRef)
  // A placeholder new chat reports the chosen ids only: the server names the
  // model once the session exists, so the catalog fills the gap in the meantime.
  const triggerLabel = effective
    ? effective.name || runningModel?.name || effective.model_id
    : leaderUnavailable
      ? t('chat.modelSelectorLeaderUnavailable')
      : runningModel?.name || runningModel?.id || t('chat.modelSelectorTitle')
  const providerId = effective?.provider_id || runningModel?.providerId || ''
  const providerName = providers.find((p) => p.id === providerId)?.name || providerId

  const viewFor = useCallback(
    (model: LLMModel): SessionModelView | null => {
      const ref = modelRef(model)
      if (selection && refOf(selection) === ref) return selection
      if (effective && refOf(effective) === ref) return effective
      return null
    },
    [selection, effective],
  )

  // A model declares its capabilities; an empty set means it never thinks and
  // `off` means it accepts being silenced.
  const effortsFor = useCallback((model: LLMModel | undefined): string[] => {
    if (!model) return []
    const view = viewFor(model)
    if (view?.reasoning_efforts?.length) return view.reasoning_efforts
    return model.thinking.reasoningEfforts ?? []
  }, [viewFor])

  // The effort belongs to the session's model, never to the row the pointer is
  // hovering: model and effort are two independent choices.
  const currentModel = useMemo(
    () => (checkedRef ? options.find((model) => modelRef(model) === checkedRef) : undefined),
    [checkedRef, options],
  )
  const currentEfforts = effortsFor(currentModel)
  const showEfforts = currentEfforts.length >= 2
  const activeEffort = currentEfforts.includes(effort) ? effort : ''

  const dismiss = useCallback(() => {
    setOpen(false)
    setReceipt('')
  }, [])

  const { pos, place } = useAnchoredPanel({
    open,
    triggerRef,
    panelRef,
    width: PANEL_WIDTH,
    maxHeight: PANEL_MAX_HEIGHT,
    align: 'end',
    onOutside: dismiss,
  })

  const close = useCallback(() => {
    dismiss()
    triggerRef.current?.focus()
  }, [dismiss])

  const toggle = useCallback(() => {
    if (disabled) return
    if (open) {
      close()
      return
    }
    place()
    setStacked(window.innerWidth < STACK_BELOW)
    if (!loaded) loadModels()
    setReceipt('')
    setOpen(true)
  }, [disabled, open, close, place, loaded, loadModels])

  // ⌘⇧K opens the picker from anywhere in the composer; pressing it again closes.
  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      if (!(e.metaKey || e.ctrlKey) || !e.shiftKey || e.key.toLowerCase() !== 'k') return
      e.preventDefault()
      toggle()
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [toggle])

  async function commit(next: SessionModelSelection) {
    const accepted = await onSelect(next)
    if (accepted === false) {
      // The server rejected the change; the state prop still holds its value.
      setLive(t('chat.modelSelectorSaveFailed'))
      toast.error(t('chat.modelSelectorSaveFailed'))
      return
    }
    setLive('')
  }

  function selectModel(model: LLMModel) {
    const supported = effortsFor(model)
    const keep = effort && supported.includes(effort) ? effort : ''
    setReceipt(effort && !keep ? t('chat.modelSelectorEffortCleared', { effort: effortLabel(effort) }) : '')
    void commit({ provider_id: model.providerId, model_id: model.id, reasoning_effort: keep })
  }

  function selectEffort(next: string) {
    const providerId = currentModel?.providerId ?? (selection?.provider_id || effective?.provider_id || '')
    const modelId = currentModel?.id ?? (selection?.model_id || effective?.model_id || '')
    setReceipt('')
    void commit({ provider_id: providerId, model_id: modelId, reasoning_effort: next })
  }

  function onRadioKeyDown(e: React.KeyboardEvent<HTMLDivElement>) {
    if (e.key === 'Escape') {
      e.preventDefault()
      e.stopPropagation()
      close()
      return
    }
    if (e.key === 'Tab') return
    const step = e.key === 'ArrowRight' || e.key === 'ArrowDown' ? 1 : e.key === 'ArrowLeft' || e.key === 'ArrowUp' ? -1 : 0
    const values = currentEfforts
    const current = values.indexOf(activeEffort)
    let next = -1
    if (step !== 0) next = (current + step + values.length) % values.length
    else if (e.key === 'Home') next = 0
    else if (e.key === 'End') next = values.length - 1
    if (next < 0) return
    e.preventDefault()
    selectEffort(values[next])
  }

  const nameWidth = NAME_WIDTH[tier]
  const showDot = tier !== 'C'
  const showProviderText = tier === 'A' && !!providerName
  const showEffortText = tier === 'A' && !!effort
  const fullLabel = [providerName, triggerLabel].filter(Boolean).join(' / ')

  return (
    <div className="relative shrink-0">
      <button
        ref={triggerRef}
        type="button"
        onClick={toggle}
        disabled={disabled}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls="model-panel"
        aria-label={t('chat.modelSelectorTitle')}
        title={fullLabel ? `${t('chat.modelSelectorTitle')}: ${fullLabel}` : t('chat.modelSelectorTitle')}
        className={cn(
          'group/model relative flex h-5 items-center gap-1 rounded-[4px] px-1 text-[12px] font-medium leading-none text-foreground/80 transition-colors',
          `after:absolute after:inset-x-[-2px] after:top-0 after:bottom-[-4px] after:content-['']`,
          disabled
            ? 'cursor-default opacity-50'
            : 'cursor-pointer hover:bg-secondary hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring',
          saving && 'opacity-60',
        )}
      >
        {showDot && (
          <span
            aria-hidden="true"
            className="h-1.5 w-1.5 shrink-0 rounded-full"
            style={{ background: getProviderColorVar(providerId) }}
          />
        )}
        {showProviderText && (
          <>
            <span className="max-w-[72px] shrink-0 truncate text-[11px] font-normal text-muted-foreground">{providerName}</span>
            <span aria-hidden="true" className="shrink-0 text-[11px] leading-none text-muted-foreground/40">
              /
            </span>
          </>
        )}
        <span className="truncate" style={{ maxWidth: `${nameWidth}px` }}>
          {triggerLabel}
        </span>
        {showEffortText && (
          <>
            <span aria-hidden="true" className="shrink-0 text-[11px] leading-none text-muted-foreground/40">
              ·
            </span>
            <span className="max-w-12 shrink-0 truncate text-[11px] leading-none text-muted-foreground">
              {effortLabel(effort)}
            </span>
          </>
        )}
        <ChevronDown
          aria-hidden="true"
          className="h-2.5 w-2.5 shrink-0 opacity-0 transition-opacity group-hover/model:opacity-60 group-focus-visible/model:opacity-60"
        />
      </button>

      {open &&
        pos &&
        createPortal(
          <div
            id="model-panel"
            ref={panelRef}
            role="dialog"
            aria-modal="false"
            aria-label={t('chat.modelSelectorTitle')}
            data-model-picker
            className="fixed z-50 flex flex-col rounded-xl border border-border bg-popover p-1.5 shadow-lg"
            style={{
              width: `${pos.width}px`,
              left: `${pos.left}px`,
              top: pos.top !== undefined ? `${pos.top}px` : undefined,
              bottom: pos.bottom !== undefined ? `${pos.bottom}px` : undefined,
              maxHeight: `${pos.maxHeight}px`,
            }}
          >
            <ModelSelectPanel
              idPrefix="model"
              providers={providers}
              models={models}
              loading={loading && !loaded}
              value={checkedRef}
              onSelect={selectModel}
              stacked={stacked}
              onDismiss={close}
            />

            {showEfforts && (
              <>
                <div role="separator" className="my-1 h-px shrink-0 bg-border/60" />
                <div
                  id="model-panel-efforts-title"
                  className="flex h-6 shrink-0 items-center px-2 text-[10px] font-semibold uppercase leading-6 tracking-[0.04em] text-muted-foreground"
                >
                  {t('chat.modelSelectorEffortsTitle')}
                </div>
                <div
                  role="radiogroup"
                  aria-labelledby="model-panel-efforts-title"
                  onKeyDown={onRadioKeyDown}
                  className="flex shrink-0 flex-wrap gap-1 px-1 pb-1"
                >
                  {currentEfforts.map((value) => {
                    const checked = activeEffort === value
                    return (
                      <button
                        key={value}
                        type="button"
                        role="radio"
                        aria-checked={checked}
                        tabIndex={checked ? 0 : -1}
                        onClick={() => selectEffort(value)}
                        className={cn(
                          'h-7 shrink-0 whitespace-nowrap rounded-md px-2 text-[12px] font-medium leading-4 transition-colors',
                          checked
                            ? 'bg-primary text-primary-foreground'
                            : 'text-muted-foreground hover:bg-menu-hover hover:text-foreground',
                        )}
                      >
                        {effortLabel(value)}
                      </button>
                    )
                  })}
                </div>
              </>
            )}

            {!receipt && autoSource === 'leader' && (
              <p className="flex h-5 shrink-0 items-center px-2 text-[10px] leading-[14px] text-muted-foreground">
                {t('chat.modelSelectorLeaderDefault')}
              </p>
            )}
            {!receipt && leaderUnavailable && (
              <p className="flex shrink-0 items-center px-2 py-0.5 text-[10px] leading-[14px] text-destructive">
                {t('chat.modelSelectorLeaderUnavailableHint')}
              </p>
            )}
            <p className="flex h-5 shrink-0 items-center px-2 text-[10px] leading-[14px] text-muted-foreground">
              {receipt || t('chat.modelSelectorNextTurn')}
            </p>
            <p aria-live="polite" className="sr-only">
              {live}
            </p>
          </div>,
          document.body,
        )}
    </div>
  )
}
