import { APIError } from '@/lib/api/core'

type Translate = (key: string, variables?: Record<string, string | number>) => string

/**
 * Explains why a profile, style or soul save was refused, in the user's
 * language. Only content that looks like a secret is refused, and it carries a
 * code; anything else falls back to the server's message.
 */
export function describeProfileError(e: unknown, t: Translate): string {
  if (e instanceof APIError && e.code === 'sensitive') return t('profile.sensitive')
  return e instanceof Error ? e.message : t('common.error')
}
