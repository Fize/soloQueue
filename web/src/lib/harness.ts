import type { HarnessInfo, HarnessRef } from '@/types'

export type HarnessOption = Pick<HarnessInfo, 'id' | 'name' | 'experimental'>

/** Built-in local coding CLIs a team can run on, in display order. */
export const HARNESSES: readonly HarnessOption[] = [
  { id: 'claude', name: 'Claude Code' },
  { id: 'codex', name: 'Codex' },
  { id: 'pi', name: 'Pi' },
  { id: 'opencode', name: 'OpenCode', experimental: true },
  { id: 'agy', name: 'Antigravity CLI', experimental: true },
  { id: 'codebuddy', name: 'CodeBuddy Code', experimental: true },
]

export function harnessName(id: string): string {
  return HARNESSES.find((h) => h.id === id)?.name ?? id
}

/** "Claude Code · opus · high", with only the parts that were chosen. */
export function harnessLabel(ref: HarnessRef): string {
  return [harnessName(ref.id), ref.model, ref.effort].filter(Boolean).join(' · ')
}
