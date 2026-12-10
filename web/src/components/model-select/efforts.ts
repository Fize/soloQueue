import type { LLMModel } from '@/types'

/** Closed vocabulary, in the order the session picker renders it. */
export const EFFORT_ORDER = ['off', 'low', 'medium', 'high', 'xhigh', 'max']

/** The efforts a model declares, in render order; empty for a model that never thinks. */
export function declaredEfforts(model: LLMModel | undefined): string[] {
  const declared = model?.thinking?.reasoningEfforts ?? []
  return EFFORT_ORDER.filter((effort) => declared.includes(effort))
}

/** An effort is only meaningful for a model that declares it; drop it otherwise. */
export function keepEffort(effort: string | undefined, model: LLMModel | undefined): string {
  return declaredEfforts(model).includes(effort ?? '') ? (effort ?? '') : ''
}
