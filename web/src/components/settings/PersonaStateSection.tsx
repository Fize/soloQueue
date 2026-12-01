import { useEffect, useState } from 'react'
import { Loader2, RefreshCw, Sprout } from 'lucide-react'
import { getPersonaState, refreshPersonaState, resetPersonaState } from '@/lib/api'
import { APIError } from '@/lib/api/core'
import { useTranslation } from '@/lib/i18n'
import type { PersonaState } from '@/types'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'

/** Read-only view of state.md, which only the nightly reflection writes. */
export function PersonaStateSection() {
  const { t } = useTranslation()
  const [state, setState] = useState<PersonaState | null>(null)
  const [confirming, setConfirming] = useState(false)
  const [resetting, setResetting] = useState(false)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)

  useEffect(() => {
    let cancelled = false
    getPersonaState()
      .then((data) => {
        if (!cancelled) setState(data)
      })
      .catch((e: unknown) => {
        if (!cancelled) setError(e instanceof Error ? e.message : 'Failed to load')
      })
    return () => {
      cancelled = true
    }
  }, [])

  const describeRefreshError = (e: unknown): string => {
    if (e instanceof APIError) {
      if (e.code === 'no_evidence') return t('profile.personaRefreshNoEvidence')
      if (e.code === 'too_soon') {
        const seconds = Number(e.details?.retry_after_seconds ?? 0)
        return t('profile.personaRefreshTooSoon', { minutes: Math.max(1, Math.ceil(seconds / 60)) })
      }
      if (e.code === 'ai_unavailable') return t('profile.aboutAiUnavailable')
    }
    return t('profile.personaRefreshFailed')
  }

  const handleRefresh = async () => {
    setRefreshing(true)
    setError(null)
    setNotice(null)
    try {
      const result = await refreshPersonaState()
      setState(result)
      if (result.changed === 'no field changes') setNotice(t('profile.personaRefreshedNone'))
      else if (result.changed === 'initialized') setNotice(t('profile.personaRefreshedFirst'))
      else setNotice(`${t('profile.personaRefreshed', { changed: result.changed })} ${t('profile.personaRefreshNote')}`)
    } catch (e) {
      setError(describeRefreshError(e))
    } finally {
      setRefreshing(false)
    }
  }

  const handleReset = async () => {
    setResetting(true)
    setError(null)
    setNotice(null)
    try {
      setState(await resetPersonaState())
      setConfirming(false)
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Reset failed')
    } finally {
      setResetting(false)
    }
  }

  if (!state) {
    return error ? <div className="text-sm text-destructive">{error}</div> : null
  }

  const rows: [string, string | undefined][] = [
    [t('profile.personaFamiliarity'), state.familiarity],
    [t('profile.personaHumor'), state.humor],
    [t('profile.personaPatience'), state.patience],
    [t('profile.personaTone'), state.tone],
  ]

  return (
    <div className="border rounded-lg bg-card p-5 shadow-sm" data-testid="persona-state">
      <div className="mb-2 flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <Sprout className="h-4 w-4 shrink-0 text-foreground" />
          <h3 className="text-sm font-bold text-foreground">{t('profile.personaTitle')}</h3>
        </div>
        <div className="flex items-center gap-1 shrink-0">
          <Button size="sm" className="h-7 gap-1 text-xs" disabled={refreshing || resetting} onClick={handleRefresh}>
            {refreshing ? <Loader2 className="h-3 w-3 animate-spin" /> : <RefreshCw className="h-3 w-3" />}
            {t('profile.personaRefresh')}
          </Button>
          {state.exists && (
            <Button size="sm" variant="outline" className="h-7 text-xs" disabled={resetting || refreshing} onClick={() => setConfirming(true)}>
              {resetting && <Loader2 className="mr-1 h-3 w-3 animate-spin" />}
              {t('profile.personaReset')}
            </Button>
          )}
        </div>
      </div>
      <p className="mb-4 text-xs text-muted-foreground">{t('profile.personaDesc')}</p>

      {state.exists ? (
        <dl className="grid grid-cols-1 gap-x-6 gap-y-2 text-xs sm:grid-cols-2">
          {rows
            .filter(([, value]) => value)
            .map(([label, value]) => (
              <div key={label} className="flex gap-2">
                <dt className="w-20 shrink-0 text-muted-foreground">{label}</dt>
                <dd className="font-medium">{value}</dd>
              </div>
            ))}
          {state.because && (
            <div className="flex gap-2 sm:col-span-2">
              <dt className="w-20 shrink-0 text-muted-foreground">{t('profile.personaEvidence')}</dt>
              <dd>{state.because}</dd>
            </div>
          )}
          {state.set_at && (
            <div className="flex gap-2 sm:col-span-2">
              <dt className="w-20 shrink-0 text-muted-foreground">{t('profile.personaUpdated')}</dt>
              <dd>{state.set_at}</dd>
            </div>
          )}
        </dl>
      ) : (
        <p className="text-sm text-muted-foreground">{t('profile.personaEmpty')}</p>
      )}

      {notice && <p role="status" className="mt-3 text-xs text-muted-foreground">{notice}</p>}
      {error && <p role="alert" className="mt-3 text-xs text-destructive">{error}</p>}

      <ConfirmDialog
        open={confirming}
        onOpenChange={(open) => {
          if (!open && !resetting) setConfirming(false)
        }}
        title={t('profile.personaReset')}
        message={t('profile.personaResetConfirm')}
        confirmLabel={t('profile.personaReset')}
        loading={resetting}
        onConfirm={handleReset}
      />
    </div>
  )
}
