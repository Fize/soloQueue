// Status bar shown at the top of an errand's session: what automatic work is
// doing, plus pause / resume without leaving the conversation.

import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { toast } from 'sonner'
import { Bot, ListTodo } from 'lucide-react'
import type { ErrandStatus } from '@/types'
import { setErrandStatus } from '@/lib/api'
import { ACTION_TARGET, userActions, type ErrandAction } from '@/lib/errands'
import { useTranslation } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { useErrandStore } from '@/stores/errandStore'

const TONE: Partial<Record<ErrandStatus, string>> = {
  doing: 'bg-primary/5 text-primary',
  blocked: 'bg-destructive/5 text-destructive',
  waiting_user: 'bg-amber-500/10 text-amber-700 dark:text-amber-300',
}

/** Raw L2 id of a chat route id such as "l2:<id>". */
function rawSessionId(sessionId?: string): string {
  return sessionId?.startsWith('l2:') ? sessionId.slice(3) : ''
}

export function ErrandStatusBar({ sessionId }: { sessionId?: string }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const raw = rawSessionId(sessionId)
  const loaded = useErrandStore((s) => s.loaded)
  const fetchErrands = useErrandStore((s) => s.fetchErrands)
  const upsert = useErrandStore((s) => s.upsert)
  const errand = useErrandStore((s) => (raw ? (s.errands.find((e) => e.session_id === raw) ?? null) : null))
  const [busy, setBusy] = useState(false)

  // The list loads lazily; an errand session needs it to know its errand.
  useEffect(() => {
    if (raw && !loaded) void fetchErrands()
  }, [raw, loaded, fetchErrands])

  if (!errand) return null

  const actions = userActions(errand).filter((a): a is ErrandAction => a === 'pause' || a === 'resume')
  async function act(a: ErrandAction) {
    if (!errand) return
    setBusy(true)
    try {
      upsert(await setErrandStatus(errand.id, ACTION_TARGET[a]))
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t('errands.actionFailed'))
    } finally {
      setBusy(false)
    }
  }

  const Icon = errand.status === 'doing' ? Bot : ListTodo
  return (
    <div
      role="status"
      className={cn(
        'flex shrink-0 items-center gap-2 border-b border-border/30 px-6 py-1.5 text-xs',
        TONE[errand.status] ?? 'bg-muted/40 text-muted-foreground'
      )}
    >
      <Icon className={cn('h-3.5 w-3.5 shrink-0', errand.status === 'doing' && 'animate-pulse')} />
      <span className="font-medium">{t('errands.bar.label')}</span>
      <span className="truncate">{t(`errands.bar.${errand.status}`)}</span>
      {errand.status === 'doing' && (
        <span className="hidden truncate text-muted-foreground lg:inline">· {t('errands.bar.interjectHint')}</span>
      )}
      <span className="ml-auto flex shrink-0 items-center gap-1">
        {actions.map((a) => (
          <button
            key={a}
            type="button"
            disabled={busy}
            onClick={() => void act(a)}
            className="rounded px-2 py-0.5 font-medium hover:bg-foreground/5 disabled:opacity-50"
          >
            {t(`errands.bar.${a}`)}
          </button>
        ))}
        <button
          type="button"
          onClick={() => navigate(`/errands?id=${encodeURIComponent(errand.id)}`)}
          className="rounded px-2 py-0.5 text-muted-foreground hover:bg-foreground/5"
        >
          {t('errands.bar.details')}
        </button>
      </span>
    </div>
  )
}
