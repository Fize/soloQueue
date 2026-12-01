import { describe, expect, it } from 'vitest'
import { summarizeSpeeds } from './TokenSpeed'

describe('summarizeSpeeds', () => {
  it('aggregates finished iterations over generation time', () => {
    const s = summarizeSpeeds(
      [
        { id: 'a', ttftMs: 800, genMs: 1000, completionTokens: 40 },
        { id: 'b', ttftMs: 300, genMs: 3000, completionTokens: 120 },
      ],
      0,
    )
    expect(s).toMatchObject({ ttftMs: 800, tokens: 160, live: false })
    expect(s?.tps).toBeCloseTo(40)
  })

  it('estimates a running iteration from its start time', () => {
    const start = '2026-01-01T00:00:00.000Z'
    const s = summarizeSpeeds([{ id: 'a', startedAt: start, estimatedTokens: 100 }], Date.parse(start) + 2000)
    expect(s?.live).toBe(true)
    expect(s?.tps).toBeCloseTo(50)
  })

  it('returns nothing without data', () => {
    expect(summarizeSpeeds([], 0)).toBeUndefined()
  })
})
