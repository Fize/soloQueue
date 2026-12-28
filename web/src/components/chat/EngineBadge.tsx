import { Popover } from '@base-ui/react/popover'
import { HarnessChoices } from '@/components/model-select/HarnessField'
import { SquareTerminal } from 'lucide-react'
import { useTranslation } from '@/lib/i18n'
import { harnessName } from '@/lib/harness'
import type { HarnessRef } from '@/types'
import type { ComposerTier } from './ModelPicker'

export function EngineBadge({
  harness,
  tier = 'A',
  session,
  disabled,
  error,
  onChange,
}: {
  harness: HarnessRef
  tier?: ComposerTier
  session?: string
  disabled: boolean
  error: string | null
  onChange: (next: HarnessRef) => void
}) {
  const { t } = useTranslation()
  const name = harnessName(harness.id)
  const details = [harness.model || t('chat.engineDefaultModel'), harness.effort]
    .filter(Boolean)
    .join(' · ')
  return (
    <Popover.Root>
      <Popover.Trigger
        disabled={disabled}
        type="button"
        data-testid="engine-badge"
        title={`${name} · ${details}\n${t('chat.engineTitle', { name })}`}
        className="flex h-5 min-w-0 shrink-0 cursor-pointer hover:bg-muted rounded items-center gap-1 px-1 text-[12px] font-medium leading-none text-foreground/80"
      >
        <SquareTerminal aria-hidden="true" className="h-3 w-3 shrink-0 text-muted-foreground" />
        <span className="shrink-0">{name}</span>
        {tier === 'A' && (
          <span className="max-w-40 truncate text-[11px] font-normal text-muted-foreground">
            {details}
          </span>
        )}
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Positioner side="top" align="start" sideOffset={8} className="z-50">
          <Popover.Popup className="grid w-[min(26rem,90vw)] gap-3 rounded-xl border bg-popover p-3 text-popover-foreground shadow-lg">
            <Popover.Title className="text-xs font-medium">{name}</Popover.Title>
            <fieldset disabled={disabled} className="grid min-w-0 gap-2">
              <HarnessChoices value={harness} session={session} onChange={onChange} />
            </fieldset>
            {error && (
              <p role="alert" className="text-xs text-destructive">
                {error}
              </p>
            )}
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  )
}
