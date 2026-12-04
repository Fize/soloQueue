import { useCallback, useId, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ChevronDown } from 'lucide-react'
import type { LLMModel, LLMProvider } from '@/types'
import { cn, getProviderColorVar } from '@/lib/utils'
import { ModelSelectPanel, groupEnabledModels, modelRef } from './ModelSelectPanel'
import { useAnchoredPanel } from './useAnchoredPanel'

const PANEL_MIN_WIDTH = 400
const PANEL_MAX_HEIGHT = 380

export interface ModelSelectFieldProps {
  providers: LLMProvider[]
  models: LLMModel[]
  /** `provider:model` of the chosen model, or `extraOption.value`. */
  value: string
  onChange: (value: string) => void
  /** A non-model choice listed first (e.g. "Same as default"). */
  extraOption?: { value: string; label: string }
  placeholder?: string
  disabled?: boolean
  'aria-label': string
}

/** Form-field trigger for the shared model panel, sized like the settings selects. */
export function ModelSelectField({
  providers,
  models,
  value,
  onChange,
  extraOption,
  placeholder,
  disabled = false,
  'aria-label': ariaLabel,
}: ModelSelectFieldProps) {
  const idPrefix = `model-field-${useId().replace(/:/g, '')}`
  const [open, setOpen] = useState(false)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  const groups = useMemo(() => groupEnabledModels(providers, models), [providers, models])
  const chosen = useMemo(() => groups.flatMap((g) => g.models).find((m) => modelRef(m) === value), [groups, value])
  const chosenProvider = chosen ? groups.find((g) => g.providerId === chosen.providerId)?.providerName : undefined
  const isExtra = !!extraOption && value === extraOption.value

  const dismiss = useCallback(() => setOpen(false), [])
  const width = useCallback((rect: DOMRect) => Math.max(rect.width, PANEL_MIN_WIDTH), [])
  const { pos, place } = useAnchoredPanel({
    open,
    triggerRef,
    panelRef,
    width,
    maxHeight: PANEL_MAX_HEIGHT,
    align: 'start',
    onOutside: dismiss,
  })

  const close = useCallback(() => {
    setOpen(false)
    triggerRef.current?.focus()
  }, [])

  function toggle() {
    if (disabled) return
    if (open) {
      close()
      return
    }
    place()
    setOpen(true)
  }

  function choose(next: string) {
    onChange(next)
    close()
  }

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        onClick={toggle}
        disabled={disabled}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label={ariaLabel}
        className={cn(
          'group flex h-8 w-full items-center gap-2 rounded-md border border-border bg-transparent px-3 py-1 text-sm text-foreground transition-colors outline-none',
          'focus-visible:border-primary focus-visible:ring-2 focus-visible:ring-ring',
          'disabled:cursor-not-allowed disabled:opacity-50',
          open && 'border-primary ring-2 ring-ring',
        )}
      >
        {chosen ? (
          <>
            <span
              aria-hidden="true"
              className="h-2 w-2 shrink-0 rounded-full"
              style={{ background: getProviderColorVar(chosen.providerId) }}
            />
            <span className="max-w-[40%] shrink-0 truncate text-xs text-muted-foreground">{chosenProvider}</span>
            <span aria-hidden="true" className="shrink-0 text-xs text-muted-foreground/40">/</span>
            <span className="min-w-0 flex-1 truncate text-left">{chosen.name || chosen.id}</span>
          </>
        ) : (
          <span className={cn('min-w-0 flex-1 truncate text-left', !isExtra && 'text-muted-foreground')}>
            {isExtra ? extraOption?.label : placeholder}
          </span>
        )}
        <ChevronDown aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground" />
      </button>

      {open &&
        pos &&
        createPortal(
          <div
            ref={panelRef}
            role="dialog"
            aria-modal="false"
            aria-label={ariaLabel}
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
              idPrefix={idPrefix}
              providers={providers}
              models={models}
              value={isExtra ? '' : value}
              onSelect={(model) => choose(modelRef(model))}
              extraOption={
                extraOption
                  ? { label: extraOption.label, selected: isExtra, onSelect: () => choose(extraOption.value) }
                  : undefined
              }
              stacked={window.innerWidth < 640}
              onDismiss={close}
            />
          </div>,
          document.body,
        )}
    </>
  )
}
