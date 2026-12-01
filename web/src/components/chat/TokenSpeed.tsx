import { useEffect, useState } from 'react'
import type { IterationSpeed } from '@/types'
import { useTranslation } from '@/lib/i18n'

export interface SpeedSummary {
  /** Time to first token of the first iteration, ms. */
  ttftMs?: number
  /** tokens / second over generation time; undefined until measurable. */
  tps?: number
  tokens: number
  live: boolean
}

function rate(tokens: number, ms: number): number | undefined {
  return ms > 0 && tokens > 0 ? (tokens * 1000) / ms : undefined
}

/** Pure so it can be tested: `now` is injected for the live estimate. */
export function summarizeSpeeds(speeds: IterationSpeed[], now: number): SpeedSummary | undefined {
  if (speeds.length === 0) return undefined
  let tokens = 0
  let genMs = 0
  let live = false
  for (const s of speeds) {
    if (s.completionTokens != null) {
      tokens += s.completionTokens
      genMs += s.genMs ?? 0
    } else if (s.startedAt && s.estimatedTokens) {
      const started = Date.parse(s.startedAt)
      if (Number.isFinite(started)) {
        tokens += s.estimatedTokens
        genMs += Math.max(500, now - started)
        live = true
      }
    }
  }
  return { ttftMs: speeds.find((s) => s.ttftMs)?.ttftMs, tps: rate(tokens, genMs), tokens, live }
}

export function iterationRate(s: IterationSpeed): number | undefined {
  return s.completionTokens != null ? rate(s.completionTokens, s.genMs ?? 0) : undefined
}

function fmtTokens(n: number) {
  return n >= 1000 ? `${(n / 1000).toFixed(1)}k` : String(n)
}

function fmtMs(ms: number) {
  return ms >= 1000 ? `${(ms / 1000).toFixed(1)}s` : `${Math.round(ms)}ms`
}

export function TokenSpeed({ speeds }: { speeds: IterationSpeed[] }) {
  const { t } = useTranslation()
  const needsTick = speeds.some((s) => s.completionTokens == null && s.startedAt)
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!needsTick) return
    const id = setInterval(() => setNow(Date.now()), 500)
    return () => clearInterval(id)
  }, [needsTick])

  const summary = summarizeSpeeds(speeds, now)
  if (!summary || (summary.tps == null && summary.ttftMs == null)) return null

  const finished = speeds.filter((s) => iterationRate(s) != null)
  const parts: string[] = []
  if (summary.ttftMs != null) parts.push(`${t('chat.speed.ttft')} ${fmtMs(summary.ttftMs)}`)
  if (summary.tps != null) {
    parts.push(`${summary.live ? '~' : ''}${summary.tps.toFixed(1)} tok/s`)
    parts.push(`${summary.live ? '~' : ''}${fmtTokens(summary.tokens)} tokens`)
  }
  const perIteration =
    finished.length > 1
      ? finished.map((s, i) => `#${i + 1} ${iterationRate(s)!.toFixed(1)}`).join(' · ')
      : ''

  return (
    <div
      className="mt-1 flex flex-wrap items-center gap-x-2 text-[10px] text-muted-foreground/50 tabular-nums select-none"
      data-testid="token-speed"
    >
      <span>{parts.join(' · ')}</span>
      {perIteration && <span title={t('chat.speed.perIteration')}>({perIteration})</span>}
    </div>
  )
}
