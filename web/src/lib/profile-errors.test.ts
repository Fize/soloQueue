import { describe, expect, it } from 'vitest'
import { APIError } from '@/lib/api/core'
import { describeProfileError } from './profile-errors'

const t = (key: string, vars?: Record<string, string | number>) => (vars ? `${key}:${JSON.stringify(vars)}` : key)

describe('describeProfileError', () => {
  it('explains a rejected secret without echoing the server text', () => {
    expect(describeProfileError(new APIError('content looks like a secret or credential', 422, 'sensitive'), t)).toBe('profile.sensitive')
  })

  it('falls back to the server message, then to a generic one', () => {
    expect(describeProfileError(new APIError('conflict', 409), t)).toBe('conflict')
    expect(describeProfileError('weird', t)).toBe('common.error')
  })
})
