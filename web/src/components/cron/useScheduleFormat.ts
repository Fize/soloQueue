import { useCallback, useMemo } from 'react'
import { useTranslation } from '@/lib/i18n'
import { expressionToRule, type RecurringRule } from '@/lib/cron-schedule'

const WORKDAYS = '1,2,3,4,5'

function pad(n: number) {
  return String(n).padStart(2, '0')
}

/** Locale-aware formatting for schedules, absolute times and countdowns. */
export function useScheduleFormat() {
  const { t, language } = useTranslation()
  const locale = language === 'zh' ? 'zh-CN' : 'en-US'

  const absoluteFmt = useMemo(
    () =>
      new Intl.DateTimeFormat(locale, {
        month: 'short',
        day: 'numeric',
        weekday: 'short',
        hour: '2-digit',
        minute: '2-digit',
        hour12: false,
      }),
    [locale]
  )
  const relativeFmt = useMemo(() => new Intl.RelativeTimeFormat(locale, { numeric: 'auto' }), [locale])

  const weekdayName = useCallback((d: number) => t(`cron.weekday${d}`), [t])

  /** "Every Mon, Wed at 09:00" — null for expressions the builder cannot describe. */
  const describeRule = useCallback(
    (rule: RecurringRule): string | null => {
      const time = `${pad(rule.hour)}:${pad(rule.minute)}`
      switch (rule.freq) {
        case 'hourly':
          return t('cron.descHourly', { minute: pad(rule.minute) })
        case 'daily':
          return t('cron.descDaily', { time })
        case 'weekly': {
          if (rule.weekdays.length === 7) return t('cron.descDaily', { time })
          if (rule.weekdays.join(',') === WORKDAYS) return t('cron.descWorkdays', { time })
          // Monday-first reading order.
          const days = [...rule.weekdays]
            .sort((a, b) => ((a + 6) % 7) - ((b + 6) % 7))
            .map(weekdayName)
            .join(t('cron.listSep'))
          return t('cron.descWeekly', { days, time })
        }
        case 'monthly':
          return t('cron.descMonthly', { day: rule.monthDay, time })
        case 'custom':
          return null
      }
    },
    [t, weekdayName]
  )

  const describeExpression = useCallback(
    (expr: string) => describeRule(expressionToRule(expr)),
    [describeRule]
  )

  const formatAbsolute = useCallback(
    (value?: string | Date | null): string => {
      if (!value) return '—'
      const d = value instanceof Date ? value : new Date(value)
      return isNaN(d.getTime()) ? String(value) : absoluteFmt.format(d)
    },
    [absoluteFmt]
  )

  /** "in 25 minutes" / "3 days ago"; "due now" within a minute. */
  const formatRelative = useCallback(
    (value?: string | Date | null, now: Date = new Date()): string => {
      if (!value) return ''
      const d = value instanceof Date ? value : new Date(value)
      if (isNaN(d.getTime())) return ''
      const diffSec = (d.getTime() - now.getTime()) / 1000
      const abs = Math.abs(diffSec)
      if (abs < 60) return t('cron.relativeNow')
      if (abs < 3600) return relativeFmt.format(Math.round(diffSec / 60), 'minute')
      if (abs < 86400) return relativeFmt.format(Math.round(diffSec / 3600), 'hour')
      return relativeFmt.format(Math.round(diffSec / 86400), 'day')
    },
    [relativeFmt, t]
  )

  return { describeRule, describeExpression, formatAbsolute, formatRelative, weekdayName }
}
