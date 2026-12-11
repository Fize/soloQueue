import { describe, it, expect } from 'vitest'
import {
  expressionToRule,
  formatDateTimeExpression,
  fromPickerValue,
  nextCronRun,
  parseDateTimeExpression,
  ruleToExpression,
  taskKind,
  toPickerValue,
  DEFAULT_RULE,
  type RecurringRule,
} from './cron-schedule'

describe('taskKind', () => {
  it.each([
    ['2026-05-24 15:30:00', 'oneTime'],
    ['2026-05-24 15:30', 'oneTime'],
    ['2026-05-24', 'oneTime'],
    [' 2026-05-24 15:30 ', 'oneTime'],
    ['0 9 * * *', 'recurring'],
    ['daily', 'recurring'],
    ['2026-02-31 10:00', 'recurring'],
  ] as const)('%s → %s', (expr, kind) => {
    expect(taskKind(expr)).toBe(kind)
  })
})

describe('datetime helpers', () => {
  it('round-trips the picker and backend formats in local time', () => {
    const d = fromPickerValue('2026-12-11T15:30')!
    expect(formatDateTimeExpression(d)).toBe('2026-12-11 15:30:00')
    expect(toPickerValue(parseDateTimeExpression('2026-12-11 15:30:45'))).toBe('2026-12-11T15:30')
  })
})

describe('recurring rule ⇄ expression', () => {
  it.each<[RecurringRule, string]>([
    [{ ...DEFAULT_RULE, freq: 'hourly', minute: 15 }, '15 * * * *'],
    [{ ...DEFAULT_RULE, freq: 'daily', minute: 0, hour: 9 }, '0 9 * * *'],
    [{ ...DEFAULT_RULE, freq: 'weekly', minute: 30, hour: 17, weekdays: [5, 1] }, '30 17 * * 1,5'],
    [{ ...DEFAULT_RULE, freq: 'monthly', minute: 0, hour: 8, monthDay: 15 }, '0 8 15 * *'],
  ])('builds and parses back %#', (rule, expr) => {
    expect(ruleToExpression(rule)).toBe(expr)
    const parsed = expressionToRule(expr)
    expect(parsed.freq).toBe(rule.freq)
    expect(ruleToExpression(parsed)).toBe(expr)
  })

  it('maps shorthands onto the builder', () => {
    expect(expressionToRule('daily')).toMatchObject({ freq: 'daily', hour: 0, minute: 0 })
    expect(expressionToRule('@weekly')).toMatchObject({ freq: 'weekly', weekdays: [1] })
  })

  it('keeps expressions the builder cannot represent as custom', () => {
    for (const expr of ['*/5 * * * *', '0 9-17 * * 1-5', '0 9 1 * 1', '0 9 * 6 *']) {
      expect(expressionToRule(expr)).toMatchObject({ freq: 'custom', cron: expr })
    }
  })
})

describe('nextCronRun', () => {
  // Thursday 2026-12-10 10:20 local time
  const from = new Date(2026, 11, 10, 10, 20)

  it.each([
    ['0 9 * * *', new Date(2026, 11, 11, 9, 0)],
    ['30 10 * * *', new Date(2026, 11, 10, 10, 30)],
    ['*/15 * * * *', new Date(2026, 11, 10, 10, 30)],
    ['0 9 * * 1', new Date(2026, 11, 14, 9, 0)],
    ['0 0 1 * *', new Date(2027, 0, 1, 0, 0)],
    ['hourly', new Date(2026, 11, 10, 11, 0)],
    ['0 0 29 2 *', new Date(2028, 1, 29, 0, 0)],
  ])('%s', (expr, expected) => {
    expect(nextCronRun(expr, from)).toEqual(expected)
  })

  it('ORs day-of-month and day-of-week when both are restricted', () => {
    // 15th of the month OR Monday → Monday the 14th comes first.
    expect(nextCronRun('0 9 15 * 1', from)).toEqual(new Date(2026, 11, 14, 9, 0))
  })

  it('returns null for expressions it does not understand', () => {
    expect(nextCronRun('0 9 * * MON', from)).toBeNull()
    expect(nextCronRun('61 * * * *', from)).toBeNull()
    expect(nextCronRun('nonsense', from)).toBeNull()
  })
})
