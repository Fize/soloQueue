import type { HarnessRef } from '@/types'

/** Local coding CLIs a team can run on, in display order. */
export const HARNESSES: readonly { id: string; name: string }[] = [
  { id: 'claude', name: 'Claude Code' },
  { id: 'codex', name: 'Codex' },
  { id: 'pi', name: 'Pi' },
]

export function harnessName(id: string): string {
  return HARNESSES.find((h) => h.id === id)?.name ?? id
}

/** "Claude Code · opus · high", with only the parts that were chosen. */
export function harnessLabel(ref: HarnessRef): string {
  return [harnessName(ref.id), ref.model, ref.effort].filter(Boolean).join(' · ')
}
