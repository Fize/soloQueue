import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { Check, Eye, Search } from 'lucide-react'
import type { LLMModel, LLMProvider } from '@/types'
import { cn, getProviderColorVar } from '@/lib/utils'
import { useTranslation } from '@/lib/i18n'

/** The `provider:model` reference the backend stores for a model choice. */
export function modelRef(model: Pick<LLMModel, 'providerId' | 'id'>): string {
  return `${model.providerId}:${model.id}`
}

export interface ModelGroup {
  providerId: string
  providerName: string
  models: LLMModel[]
}

/** Enabled models of enabled providers, grouped in provider order. */
export function groupEnabledModels(providers: LLMProvider[], models: LLMModel[]): ModelGroup[] {
  const groups: ModelGroup[] = []
  for (const provider of providers) {
    if (!provider.enabled) continue
    const list = models.filter((m) => m.enabled && m.providerId === provider.id)
    if (list.length) groups.push({ providerId: provider.id, providerName: provider.name || provider.id, models: list })
  }
  return groups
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
  const usable = groupEnabledModels(providers, models).flatMap((g) => g.models)
  const exact = usable.find((m) => `${m.providerId}:${m.id}` === ref)
  if (exact) return exact
  for (const provider of providers) {
    if (!provider.enabled) continue
    const first = usable.find((m) => m.providerId === provider.id)
    if (first) return first
  }
  return undefined
}

export function formatContextWindow(tokens: number): string {
  if (tokens >= 1_000_000) return `${Number((tokens / 1_000_000).toFixed(1))}M`
  return `${Math.round(tokens / 1000)}K`
}

const ROW_HEIGHT = 32
const MAX_BODY_ROWS = 9

export interface ModelSelectExtraOption {
  label: string
  selected: boolean
  onSelect: () => void
}

export interface ModelSelectPanelProps {
  providers: LLMProvider[]
  models: LLMModel[]
  loading?: boolean
  /** `provider:model` of the checked model; '' when none is checked. */
  value: string
  onSelect: (model: LLMModel) => void
  /** A non-model choice (e.g. "Same as default"), listed above the models. */
  extraOption?: ModelSelectExtraOption
  /** Narrow viewports: providers become a chip row above the list. */
  stacked?: boolean
  /** Escape with an empty search. */
  onDismiss?: () => void
  /** Prefix for element ids, unique per mounted panel. */
  idPrefix: string
  autoFocus?: boolean
}

type Item = { kind: 'extra' } | { kind: 'model'; model: LLMModel }

/**
 * Searchable model list shared by the composer picker and the settings routes.
 * Providers sit in a rail beside the list so a long catalog never scrolls past
 * other vendors; typing searches every provider at once. Focus stays in the
 * search box (combobox pattern): ↑↓ walk models, ←→ switch provider, Enter picks.
 */
export function ModelSelectPanel({
  providers,
  models,
  loading = false,
  value,
  onSelect,
  extraOption,
  stacked = false,
  onDismiss,
  idPrefix,
  autoFocus = true,
}: ModelSelectPanelProps) {
  const { t } = useTranslation()
  const inputRef = useRef<HTMLInputElement>(null)
  const [query, setQuery] = useState('')
  const [pickedProvider, setProviderId] = useState('')
  // The active row belongs to one list (a provider or a query); a different
  // list starts on its checked row instead of inheriting a stale index.
  const [active, setActive] = useState<{ list: string; index: number } | null>(null)

  const groups = useMemo(() => groupEnabledModels(providers, models), [providers, models])
  const allModels = useMemo(() => groups.flatMap((g) => g.models), [groups])
  const checkedModel = useMemo(() => allModels.find((m) => modelRef(m) === value), [allModels, value])
  const providerNames = useMemo(() => new Map(groups.map((g) => [g.providerId, g.providerName])), [groups])

  // Open on the checked model's provider; fall back when the catalog changes.
  const providerId = groups.some((g) => g.providerId === pickedProvider)
    ? pickedProvider
    : (checkedModel?.providerId ?? groups[0]?.providerId ?? '')

  const searching = query.trim() !== ''
  const showRail = !searching && groups.length > 1

  const visibleModels = useMemo(() => {
    if (searching) {
      const terms = query.toLowerCase().split(/\s+/).filter(Boolean)
      return allModels.filter((m) => {
        const haystack = [m.name, m.id, m.apiModel, m.providerId, providerNames.get(m.providerId)]
          .filter(Boolean)
          .join(' ')
          .toLowerCase()
        return terms.every((term) => haystack.includes(term))
      })
    }
    if (!showRail) return allModels
    return groups.find((g) => g.providerId === providerId)?.models ?? []
  }, [searching, query, allModels, providerNames, showRail, groups, providerId])

  const items = useMemo<Item[]>(() => {
    const list: Item[] = visibleModels.map((model) => ({ kind: 'model', model }))
    if (extraOption && !searching) list.unshift({ kind: 'extra' })
    return list
  }, [visibleModels, extraOption, searching])

  const listKey = searching ? `q:${query}` : `p:${providerId}:${items.length}`
  let activeIndex: number
  if (active && active.list === listKey) {
    activeIndex = Math.min(active.index, Math.max(0, items.length - 1))
  } else {
    const checked = items.findIndex((item) =>
      item.kind === 'extra' ? !!extraOption?.selected : modelRef(item.model) === value,
    )
    activeIndex = !searching && checked >= 0 ? checked : 0
  }
  const setActiveIndex = (next: number | ((prev: number) => number)) =>
    setActive({ list: listKey, index: typeof next === 'function' ? next(activeIndex) : next })

  useEffect(() => {
    if (autoFocus) inputRef.current?.focus()
  }, [autoFocus])

  const optionId = (index: number) => `${idPrefix}-option-${index}`

  useEffect(() => {
    const el = document.getElementById(optionId(activeIndex))
    if (typeof el?.scrollIntoView === 'function') el.scrollIntoView({ block: 'nearest' })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeIndex, items])

  function activate(index: number) {
    const item = items[index]
    if (!item) return
    if (item.kind === 'extra') extraOption?.onSelect()
    else onSelect(item.model)
  }

  function switchProvider(step: number) {
    const index = groups.findIndex((g) => g.providerId === providerId)
    const next = groups[(index + step + groups.length) % groups.length]
    if (next) setProviderId(next.providerId)
  }

  function chooseProvider(id: string) {
    setProviderId(id)
    inputRef.current?.focus()
  }

  function move(delta: number) {
    setActiveIndex((prev) => Math.min(items.length - 1, Math.max(0, prev + delta)))
  }

  function onKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    switch (e.key) {
      case 'ArrowDown':
        e.preventDefault()
        move(1)
        return
      case 'ArrowUp':
        e.preventDefault()
        move(-1)
        return
      case 'PageDown':
        e.preventDefault()
        move(5)
        return
      case 'PageUp':
        e.preventDefault()
        move(-5)
        return
      case 'ArrowLeft':
      case 'ArrowRight':
        if (!showRail) return
        e.preventDefault()
        switchProvider(e.key === 'ArrowRight' ? 1 : -1)
        return
      case 'Home':
      case 'End':
        if (searching) return
        e.preventDefault()
        setActiveIndex(e.key === 'Home' ? 0 : Math.max(0, items.length - 1))
        return
      case 'Enter':
        e.preventDefault()
        activate(activeIndex)
        return
      case 'Escape':
        e.preventDefault()
        e.stopPropagation()
        if (query) setQuery('')
        else onDismiss?.()
        return
    }
  }

  // A steady height: switching providers or typing never makes the panel jump.
  const largestGroup = Math.max(0, ...groups.map((g) => g.models.length))
  const bodyRows = Math.min(MAX_BODY_ROWS, Math.max(3, groups.length, largestGroup + (extraOption ? 1 : 0)))
  const listId = `${idPrefix}-listbox`

  const rail = showRail && (
    <div
      role="tablist"
      aria-label={t('chat.modelSelectorProviders')}
      aria-orientation={stacked ? 'horizontal' : 'vertical'}
      className={cn(
        'hig-menu-scroll shrink-0',
        stacked
          ? 'flex gap-1 overflow-x-auto px-1 pb-1'
          : 'flex w-[136px] flex-col gap-px overflow-y-auto border-r border-border/60 pr-1',
      )}
    >
      {groups.map((group) => {
        const selected = group.providerId === providerId
        return (
          <button
            key={group.providerId}
            type="button"
            role="tab"
            tabIndex={-1}
            aria-selected={selected}
            onClick={() => chooseProvider(group.providerId)}
            className={cn(
              'flex shrink-0 items-center gap-2 rounded-lg px-2 text-left text-[12px] leading-4 transition-colors',
              stacked ? 'h-7' : 'h-8',
              selected
                ? 'bg-menu-hover font-semibold text-foreground'
                : 'text-muted-foreground hover:bg-menu-hover hover:text-foreground',
            )}
          >
            <span
              aria-hidden="true"
              className="h-2 w-2 shrink-0 rounded-full"
              style={{ background: getProviderColorVar(group.providerId) }}
            />
            <span className={cn('truncate', !stacked && 'min-w-0 flex-1')}>{group.providerName}</span>
            <span className="shrink-0 text-[10px] tabular-nums text-muted-foreground">{group.models.length}</span>
          </button>
        )
      })}
    </div>
  )

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-2 rounded-lg border border-border bg-transparent px-2 focus-within:border-ring">
        <Search aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
        <input
          ref={inputRef}
          type="text"
          role="combobox"
          aria-expanded="true"
          aria-controls={listId}
          aria-autocomplete="list"
          aria-activedescendant={items.length ? optionId(activeIndex) : undefined}
          aria-label={t('chat.modelSelectorSearch')}
          placeholder={t('chat.modelSelectorSearch')}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={onKeyDown}
          autoComplete="off"
          spellCheck={false}
          className="min-w-0 flex-1 bg-transparent text-[12px] text-foreground outline-none placeholder:text-muted-foreground/70"
        />
      </div>

      <div
        className={cn('mt-1 flex min-h-0 shrink', stacked ? 'flex-col' : 'flex-row gap-1')}
        style={{ height: `${bodyRows * ROW_HEIGHT + 8}px` }}
      >
        {rail}
        <div
          id={listId}
          role="listbox"
          aria-label={t('chat.modelSelectorTitle')}
          className="hig-menu-scroll min-h-0 min-w-0 flex-1 overflow-y-auto"
        >
          {loading && <p className="px-2 py-2 text-[11px] text-muted-foreground">{t('chat.modelSelectorLoading')}</p>}
          {!loading && groups.length === 0 && (
            <p className="px-2 py-2 text-[11px] text-muted-foreground">{t('chat.modelSelectorEmpty')}</p>
          )}
          {!loading && groups.length > 0 && searching && visibleModels.length === 0 && (
            <p className="px-2 py-2 text-[11px] text-muted-foreground">
              {t('chat.modelSelectorNoMatch', { query: query.trim() })}
            </p>
          )}
          {!loading &&
            items.map((item, index) => {
              const active = index === activeIndex
              if (item.kind === 'extra') {
                return (
                  <div
                    key="__extra__"
                    id={optionId(index)}
                    role="option"
                    aria-selected={!!extraOption?.selected}
                    onClick={() => {
                      setActiveIndex(index)
                      activate(index)
                    }}
                    onMouseEnter={() => setActiveIndex(index)}
                    className={cn(
                      'flex h-8 cursor-pointer items-center justify-between gap-2 rounded-lg px-2 text-[12px] font-medium leading-4 text-foreground transition-colors max-sm:h-[38px]',
                      active && 'bg-menu-hover',
                    )}
                  >
                    <span className="truncate">{extraOption?.label}</span>
                    {extraOption?.selected && <Check className="h-3 w-3 shrink-0 text-primary" aria-hidden="true" />}
                  </div>
                )
              }
              const { model } = item
              const ref = modelRef(model)
              const checked = ref === value
              return (
                <div
                  key={ref}
                  id={optionId(index)}
                  role="option"
                  aria-selected={checked}
                  title={`${providerNames.get(model.providerId) ?? model.providerId} / ${model.name || model.id}`}
                  onClick={() => {
                    setActiveIndex(index)
                    activate(index)
                  }}
                  onMouseEnter={() => setActiveIndex(index)}
                  className={cn(
                    'flex h-8 cursor-pointer items-center gap-2 rounded-lg px-2 text-[12px] leading-4 text-foreground transition-colors max-sm:h-[38px]',
                    active && 'bg-menu-hover',
                  )}
                >
                  {searching && groups.length > 1 && (
                    <span className="flex max-w-[40%] shrink-0 items-center gap-1.5 text-[11px] text-muted-foreground">
                      <span
                        aria-hidden="true"
                        className="h-2 w-2 shrink-0 rounded-full"
                        style={{ background: getProviderColorVar(model.providerId) }}
                      />
                      <span className="truncate">{providerNames.get(model.providerId)}</span>
                    </span>
                  )}
                  <span className={cn('min-w-0 flex-1 truncate', checked && 'font-semibold')}>{model.name || model.id}</span>
                  <span className="flex shrink-0 items-center gap-1.5 text-[10px] tabular-nums text-muted-foreground">
                    {model.vision && <Eye className="h-3 w-3" aria-hidden="true" />}
                    {model.contextWindow ? <span>{formatContextWindow(model.contextWindow)}</span> : null}
                    <Check className={cn('h-3 w-3 text-primary', !checked && 'invisible')} aria-hidden="true" />
                  </span>
                </div>
              )
            })}
        </div>
      </div>
    </div>
  )
}
