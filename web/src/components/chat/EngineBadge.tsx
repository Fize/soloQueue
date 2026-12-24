import { SquareTerminal } from 'lucide-react'
import { useTranslation } from '@/lib/i18n'
import { harnessName } from '@/lib/harness'
import type { HarnessRef } from '@/types'
import type { ComposerTier } from './ModelPicker'

/**
 * Takes the place of the model picker in a chat that runs on a local coding
 * CLI. It only reports: the choice is made in the team and fixed per chat.
 */
export function EngineBadge({ harness, tier = 'A' }: { harness: HarnessRef; tier?: ComposerTier }) {
  const { t } = useTranslation()
  const name = harnessName(harness.id)
  const details = [harness.model || t('chat.engineDefaultModel'), harness.effort].filter(Boolean).join(' · ')
  return (
    <span
      data-testid="engine-badge"
      title={`${name} · ${details}\n${t('chat.engineTitle', { name })}`}
      className="flex h-5 min-w-0 shrink-0 cursor-default items-center gap-1 px-1 text-[12px] font-medium leading-none text-foreground/80"
    >
      <SquareTerminal aria-hidden="true" className="h-3 w-3 shrink-0 text-muted-foreground" />
      <span className="shrink-0">{name}</span>
      {tier === 'A' && (
        <span className="max-w-40 truncate text-[11px] font-normal text-muted-foreground">{details}</span>
      )}
    </span>
  )
}
