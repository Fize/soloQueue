import { describe, expect, it } from 'vitest'
import { roundStats, summarizeSpeeds } from './TokenSpeed'

describe('roundStats', () => {
  it('summarizes rates as count, median and range', () => {
    expect(roundStats([200, 150, 590, 180])).toEqual({ count: 4, min: 150, median: 190, max: 590 })
    expect(roundStats([3, 1, 2])).toMatchObject({ median: 2 })
  })

  it('returns nothing for no rounds', () => {
    expect(roundStats([])).toBeUndefined()
  })
})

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
