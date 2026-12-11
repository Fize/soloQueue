/**
 * Schedule helpers for the Cron page.
 *
 * The backend has no task "kind": a task is one-time when its expression is a
 * datetime (internal/cron/cron.go IsOneTimeExpression) and recurring
 * otherwise. These helpers mirror that rule, translate between expressions and
 * the recurring-rule builder, and compute next-run previews. The server stays
 * the source of truth — a preview that cannot be computed is simply omitted.
 */

export type TaskKind = 'oneTime' | 'recurring'

export type RecurringFreq = 'hourly' | 'daily' | 'weekly' | 'monthly' | 'custom'

export interface RecurringRule {
  freq: RecurringFreq
  /** 0-59 */
  minute: number
  /** 0-23 (ignored for hourly) */
  hour: number
  /** 0 = Sunday … 6 = Saturday (weekly only) */
  weekdays: number[]
  /** 1-31 (monthly only) */
  monthDay: number
  /** Raw 5-field expression (custom only) */
  cron: string
}

export const DEFAULT_RULE: RecurringRule = {
  freq: 'daily',
  minute: 0,
  hour: 9,
  weekdays: [1],
  monthDay: 1,
  cron: '',
}

const DATETIME_RE = /^(\d{4})-(\d{2})-(\d{2})(?:[ ](\d{2}):(\d{2})(?::(\d{2}))?)?$/

/** Parses the backend's datetime formats in local time; null when not a valid datetime. */
export function parseDateTimeExpression(expr: string): Date | null {
  const m = expr.trim().match(DATETIME_RE)
  if (!m) return null
  const [, y, mo, d, h = '00', mi = '00', s = '00'] = m
  const date = new Date(Number(y), Number(mo) - 1, Number(d), Number(h), Number(mi), Number(s))
  // Reject overflowed dates such as 2026-02-31 (Go's time.Parse does too).
  if (
    date.getFullYear() !== Number(y) ||
    date.getMonth() !== Number(mo) - 1 ||
    date.getDate() !== Number(d) ||
    Number(h) > 23 ||
    Number(mi) > 59 ||
    Number(s) > 59
  ) {
    return null
  }
  return date
}

export function taskKind(expression: string): TaskKind {
  return parseDateTimeExpression(expression) ? 'oneTime' : 'recurring'
}

function pad(n: number) {
  return String(n).padStart(2, '0')
}

/** Formats a Date as the backend's "YYYY-MM-DD HH:mm:ss". */
export function formatDateTimeExpression(d: Date): string {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

/** datetime-local value ("YYYY-MM-DDTHH:mm") ↔ Date */
export function toPickerValue(d: Date | null): string {
  if (!d) return ''
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}

export function fromPickerValue(value: string): Date | null {
  if (!value) return null
  return parseDateTimeExpression(value.replace('T', ' '))
}

// ─── Recurring rule ⇄ expression ────────────────────────────────────────────

const SHORTHANDS: Record<string, string> = {
  hourly: '0 * * * *',
  '@hourly': '0 * * * *',
  daily: '0 0 * * *',
  '@daily': '0 0 * * *',
  weekly: '0 0 * * 1',
  '@weekly': '0 0 * * 1',
  monthly: '0 0 1 * *',
  '@monthly': '0 0 1 * *',
}

function normalizeCron(expr: string): string {
  const trimmed = expr.trim().replace(/\s+/g, ' ')
  return SHORTHANDS[trimmed.toLowerCase()] ?? trimmed
}

export function ruleToExpression(rule: RecurringRule): string {
  const { minute, hour } = rule
  switch (rule.freq) {
    case 'hourly':
      return `${minute} * * * *`
    case 'daily':
      return `${minute} ${hour} * * *`
    case 'weekly':
      return `${minute} ${hour} * * ${[...rule.weekdays].sort((a, b) => a - b).join(',')}`
    case 'monthly':
      return `${minute} ${hour} ${rule.monthDay} * *`
    case 'custom':
      return rule.cron.trim()
  }
}

const INT_RE = /^\d{1,2}$/

function intIn(value: string, min: number, max: number): number | null {
  if (!INT_RE.test(value)) return null
  const n = Number(value)
  return n >= min && n <= max ? n : null
}

/** Maps an expression onto the builder; anything it cannot represent becomes "custom". */
export function expressionToRule(expr: string): RecurringRule {
  const custom: RecurringRule = { ...DEFAULT_RULE, freq: 'custom', cron: expr.trim() }
  const parts = normalizeCron(expr).split(' ')
  if (parts.length !== 5) return custom
  const [mi, h, dom, mon, dow] = parts
  const minute = intIn(mi, 0, 59)
  if (minute === null || mon !== '*') return custom

  if (h === '*' && dom === '*' && dow === '*') {
    return { ...DEFAULT_RULE, freq: 'hourly', minute }
  }
  const hour = intIn(h, 0, 23)
  if (hour === null) return custom

  if (dom === '*' && dow === '*') return { ...DEFAULT_RULE, freq: 'daily', minute, hour }

  if (dom === '*') {
    const days = dow.split(',').map((d) => intIn(d, 0, 6))
    if (days.some((d) => d === null)) return custom
    const weekdays = [...new Set(days as number[])].sort((a, b) => a - b)
    return { ...DEFAULT_RULE, freq: 'weekly', minute, hour, weekdays }
  }

  if (dow === '*') {
    const monthDay = intIn(dom, 1, 31)
    if (monthDay === null) return custom
    return { ...DEFAULT_RULE, freq: 'monthly', minute, hour, monthDay }
  }
  return custom
}

// ─── Minimal 5-field cron evaluator (for previews only) ─────────────────────

interface CronField {
  values: Set<number>
  star: boolean
}

function parseField(field: string, min: number, max: number): CronField | null {
  const values = new Set<number>()
  let star = false
  for (const part of field.split(',')) {
    const [range, stepStr] = part.split('/')
    if (stepStr !== undefined && !/^\d+$/.test(stepStr)) return null
    const step = stepStr === undefined ? 1 : Number(stepStr)
    if (step < 1) return null
    let lo: number
    let hi: number
    if (range === '*' || range === '?') {
      lo = min
      hi = max
      if (stepStr === undefined) star = true
    } else if (/^\d+-\d+$/.test(range)) {
      ;[lo, hi] = range.split('-').map(Number)
    } else if (/^\d+$/.test(range)) {
      lo = Number(range)
      hi = stepStr === undefined ? lo : max
    } else {
      return null
    }
    if (lo < min || hi > max || lo > hi) return null
    for (let v = lo; v <= hi; v += step) values.add(v)
  }
  return { values, star }
}

interface ParsedCron {
  minute: CronField
  hour: CronField
  dom: CronField
  month: CronField
  dow: CronField
}

function parseCron(expr: string): ParsedCron | null {
  const parts = normalizeCron(expr).split(' ')
  if (parts.length !== 5) return null
  const minute = parseField(parts[0], 0, 59)
  const hour = parseField(parts[1], 0, 23)
  const dom = parseField(parts[2], 1, 31)
  const month = parseField(parts[3], 1, 12)
  const dow = parseField(parts[4], 0, 6)
  if (!minute || !hour || !dom || !month || !dow) return null
  return { minute, hour, dom, month, dow }
}

/** Day matching follows robfig/cron: AND when either field is "*", otherwise OR. */
function dayMatches(c: ParsedCron, d: Date): boolean {
  const domOk = c.dom.values.has(d.getDate())
  const dowOk = c.dow.values.has(d.getDay())
  return c.dom.star || c.dow.star ? domOk && dowOk : domOk || dowOk
}

/** Next run strictly after `from`, or null when the expression is not understood. */
export function nextCronRun(expr: string, from: Date = new Date()): Date | null {
  const c = parseCron(expr)
  if (!c) return null
  const start = new Date(from)
  start.setSeconds(0, 0)
  start.setMinutes(start.getMinutes() + 1)

  // Five years covers every satisfiable expression (e.g. Feb 29).
  for (let day = 0; day < 366 * 5; day++) {
    const d = new Date(start.getFullYear(), start.getMonth(), start.getDate() + day)
    if (!c.month.values.has(d.getMonth() + 1) || !dayMatches(c, d)) continue
    for (const h of [...c.hour.values].sort((a, b) => a - b)) {
      for (const m of [...c.minute.values].sort((a, b) => a - b)) {
        const candidate = new Date(d.getFullYear(), d.getMonth(), d.getDate(), h, m)
        if (candidate >= start) return candidate
      }
    }
  }
  return null
}

export function isValidCron(expr: string): boolean {
  return parseCron(expr) !== null
}
