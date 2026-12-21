import { useEffect, useMemo, useState } from 'react'
import { useRuntimeStore } from '@/stores/runtimeStore'
import { collectDelegations, findDelegationStream, type DelegationEntry } from '@/lib/delegations'
import type { ChatMessage } from '@/types'

export interface LiveDelegation extends DelegationEntry {
  /** Epoch ms the agent started, from its live stream; absent until the stream appears. */
  startedAt?: number
}

/** Every delegation in the loaded transcript, with start times of the running ones. */
export function useSessionDelegations(messages: ChatMessage[]): LiveDelegation[] {
  const entries = useMemo(() => collectDelegations(messages), [messages])
  const streams = useRuntimeStore((state) => state.status?.agent_streams)
  return useMemo(
    () =>
      entries.map((entry) => {
        if (entry.status !== 'running') return entry
        const startedAt = Date.parse(findDelegationStream(entry, streams)?.started_at ?? '')
        return Number.isFinite(startedAt) ? { ...entry, startedAt } : entry
      }),
    [entries, streams],
  )
}

/** Current time, refreshed every second while `active`. */
export function useNow(active: boolean): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!active) return
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setNow(Date.now())
    const timer = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [active])
  return now
}
