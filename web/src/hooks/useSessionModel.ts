import { useCallback, useEffect, useState } from 'react'
import { compactSession, getSessionModel, setSessionModel } from '@/lib/api'
import { APIError } from '@/transport/http-client'
import { isDraftSessionId, useChatStore } from '@/stores/chatStore'
import type {
  AgentResponse,
  CacheAdvice,
  SessionModelSelection,
  SessionModelState,
  SessionModelView,
} from '@/types'

/** A switch the server held back because it would discard a live prefix cache. */
export interface PendingCacheLoss {
  selection: SessionModelSelection
  cache: CacheAdvice
}

/** `select` resolves to this when the user has to confirm before anything changes. */
export const NEEDS_CONFIRMATION = 'needs-confirmation' as const

function cacheLossOf(err: unknown): CacheAdvice | null {
  if (!(err instanceof APIError) || err.status !== 409 || err.code !== 'cache_loss') return null
  const cache = err.details?.cache as CacheAdvice | undefined
  return cache ?? null
}

/** The view a composer reports for a selection the server has not seen yet. */
function unstartedStateFor(selection: SessionModelSelection | null): SessionModelState {
  if (!selection) return { selection: null, effective: null, source: 'default' }
  if (selection.harness) return { selection: null, effective: null, source: 'harness', harness: selection.harness }
  const view: SessionModelView = { ...selection }
  return { selection: view, effective: { ...view }, source: 'user' }
}

function cleared(selection: SessionModelSelection): boolean {
  return !selection.harness && (!selection.provider_id || !selection.model_id)
}

/** Last state the store knows for a session, so a remount never flashes "Auto". */
function knownSessionModel(sessionId?: string): SessionModelState | null {
  if (!sessionId) return null
  return useChatStore.getState().sessionModels[sessionId] ?? null
}

type Leader = Pick<AgentResponse, 'model' | 'reasoning_effort'>

/**
 * Session-scoped model selection. The server owns the state; this hook mirrors
 * it so every entry point (Web, QQ, WeChat, WeCom, Telegram) sees one value.
 *
 * A composer that has no server session yet — the welcome screen or a
 * placeholder new chat — has nothing to write to. Its choice stays in the store
 * (on the placeholder row, or as the pending choice of the welcome screen) and
 * the first message applies it when it creates the real session.
 */
export function useSessionModel(sessionId?: string, leader?: Leader) {
  const draft = isDraftSessionId(sessionId)
  const unstarted = !sessionId || draft
  const draftModel = useChatStore((s) =>
    draft && sessionId ? s.drafts.find((d) => d.id === sessionId)?.model : undefined
  )
  const pendingModel = useChatStore((s) => s.pendingModel)
  const setDraftModel = useChatStore((s) => s.setDraftModel)
  const setPendingModel = useChatStore((s) => s.setPendingModel)
  const setSessionModelState = useChatStore((s) => s.setSessionModelState)
  const [state, setState] = useState<SessionModelState | null>(() =>
    draft ? null : knownSessionModel(sessionId)
  )
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [pendingLoss, setPendingLoss] = useState<PendingCacheLoss | null>(null)

  useEffect(() => {
    // Nothing to ask: there is no session endpoint for an unstarted chat, and a
    // request would 404 so the trigger would fall back to "Auto" as if nothing
    // had been chosen.
    if (unstarted) {
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setState(null)
      return
    }
    let cancelled = false
    // Hold the last known state while the refetch is in flight: a composer that
    // remounts (empty transcript, session switch) must not read as "Auto".
    setState(knownSessionModel(sessionId))
    getSessionModel(sessionId)
      .then((next) => {
        if (cancelled) return
        setState(next)
        if (sessionId) setSessionModelState(sessionId, next)
      })
      .catch(() => {
        // Keep the known state; the server is not authoritative right now.
      })
    return () => {
      cancelled = true
    }
  }, [sessionId, unstarted, setSessionModelState])

  const apply = useCallback(
    async (
      selection: SessionModelSelection,
      confirmCacheLoss: boolean,
    ): Promise<SessionModelState | typeof NEEDS_CONFIRMATION | null> => {
      setSaving(true)
      setError(null)
      try {
        const next = confirmCacheLoss
          ? await setSessionModel(sessionId, selection, { confirmCacheLoss: true })
          : await setSessionModel(sessionId, selection)
        setState(next)
        if (sessionId) setSessionModelState(sessionId, next)
        return next
      } catch (err) {
        const cache = cacheLossOf(err)
        if (cache) {
          // Nothing changed on the server; ask the user before retrying.
          setPendingLoss({ selection, cache })
          return NEEDS_CONFIRMATION
        }
        setError(err instanceof Error ? err.message : String(err))
        // Roll the UI back to what the server actually holds.
        try {
          const actual = await getSessionModel(sessionId)
          setState(actual)
          if (sessionId) setSessionModelState(sessionId, actual)
        } catch {
          // Keep the last known server state when the refetch also fails.
        }
        return null
      } finally {
        setSaving(false)
      }
    },
    [sessionId, setSessionModelState]
  )

  useEffect(() => {
    // A held-back switch belongs to the chat it was made in.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setPendingLoss(null)
  }, [sessionId])

  const select = useCallback(
    async (
      selection: SessionModelSelection,
    ): Promise<SessionModelState | typeof NEEDS_CONFIRMATION | null> => {
      if (unstarted) {
        const next = cleared(selection) ? null : selection
        // The placeholder owns the choice until its session exists; the welcome
        // screen keeps one pending choice for the chat it is about to create.
        if (draft && sessionId) setDraftModel(sessionId, next)
        else setPendingModel(next)
        return unstartedStateFor(next)
      }
      return apply(selection, false)
    },
    [apply, draft, sessionId, setDraftModel, setPendingModel, unstarted]
  )

  /** Applies the held-back switch, optionally compacting first to shrink the re-read. */
  const confirmCacheLoss = useCallback(
    async (options: { compact?: boolean } = {}): Promise<boolean> => {
      const held = pendingLoss
      if (!held || !sessionId) return false
      if (options.compact) {
        setSaving(true)
        try {
          await compactSession(sessionId)
        } catch (err) {
          setError(err instanceof Error ? err.message : String(err))
          setSaving(false)
          return false
        }
        setSaving(false)
      }
      setPendingLoss(null)
      // After a compaction the cache is gone anyway, so the switch is confirmed.
      const next = await apply(held.selection, true)
      return next !== null && next !== NEEDS_CONFIRMATION
    },
    [apply, pendingLoss, sessionId]
  )

  const dismissCacheLoss = useCallback(() => setPendingLoss(null), [])

  const chosen = draft ? draftModel : pendingModel
  let display = state
  if (unstarted) {
    display = chosen ? unstartedStateFor(chosen) : null
    if (!chosen && leader?.model) {
      const separator = leader.model.indexOf(':')
      display = {
        selection: null,
        source: 'leader',
        effective: {
          provider_id: leader.model.slice(0, separator),
          model_id: leader.model.slice(separator + 1),
          reasoning_effort: leader.reasoning_effort,
        },
      }
    }
  }
  return {
    state: display,
    saving: unstarted ? false : saving,
    error,
    select,
    pendingCacheLoss: pendingLoss,
    confirmCacheLoss,
    dismissCacheLoss,
  }
}
