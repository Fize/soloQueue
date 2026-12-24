import { useEffect, useMemo, useState } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import { AlertTriangle, X } from 'lucide-react'
import { getModelRoutes, listAgents, listModels, listProviders } from '@/lib/api'
import { resolveRouteModel } from '@/components/model-select/ModelSelectPanel'
import { useConnectionStore } from '@/stores/connectionStore'
import { useTranslation } from '@/lib/i18n'
import { Button } from '@/components/ui/button'

const DISMISS_KEY = 'soloqueue.leader-model-banner.dismissed'

function readDismissed(): string | null {
  try {
    return sessionStorage.getItem(DISMISS_KEY)
  } catch {
    return null
  }
}

/**
 * Asks the user to configure a model for every team leader that has none.
 * Such a leader keeps working on the default model, so this is a reminder,
 * not an error. Closing it lasts for this browser session; a team that newly
 * lacks a model brings it back.
 */
export function LeaderModelBanner() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const { pathname } = useLocation()
  const backendReady = useConnectionStore((s) => s.backendReady)
  const onSettings = pathname.startsWith('/settings')
  const [teams, setTeams] = useState<string[]>([])
  const [defaultModelName, setDefaultModelName] = useState('')
  const [dismissed, setDismissed] = useState<string | null>(readDismissed)

  // Re-check whenever the user returns from settings, where models are configured.
  useEffect(() => {
    if (!backendReady || onSettings) return
    let cancelled = false
    listAgents()
      .then((agents) => {
        if (cancelled) return
        const missing = agents.filter((a) => a.is_leader && !a.model && !a.harness).map((a) => a.team_name || a.name)
        setTeams(Array.from(new Set(missing)).sort())
      })
      .catch(() => {})
    Promise.all([getModelRoutes(), listModels(), listProviders()])
      .then(([routes, models, providers]) => {
        if (cancelled) return
        const model = resolveRouteModel(providers, models, routes.default ?? '')
        setDefaultModelName(model ? model.name || model.id : '')
      })
      .catch(() => {})
    return () => {
      cancelled = true
    }
  }, [backendReady, onSettings])

  const signature = useMemo(() => teams.join('\n'), [teams])
  if (onSettings || teams.length === 0 || dismissed === signature) return null

  const dismiss = () => {
    try {
      sessionStorage.setItem(DISMISS_KEY, signature)
    } catch {
      // Without storage the banner simply stays closed until the next reload.
    }
    setDismissed(signature)
  }

  return (
    <div
      role="status"
      className="flex shrink-0 items-center gap-2 border-b border-border bg-[var(--warning)]/10 px-4 py-2 text-xs text-foreground"
    >
      <AlertTriangle aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[var(--warning)]" />
      <span className="min-w-0 flex-1">
        {defaultModelName
          ? t('teams.leaderModelBanner', { count: teams.length, teams: teams.join(', '), model: defaultModelName })
          : t('teams.leaderModelBannerNoDefault', { count: teams.length, teams: teams.join(', ') })}
      </span>
      <Button size="xs" variant="outline" className="shrink-0" onClick={() => navigate('/settings/agents?tab=teams')}>
        {t('teams.leaderModelBannerAction')}
      </Button>
      <button
        type="button"
        onClick={dismiss}
        aria-label={t('common.close')}
        className="shrink-0 rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
      >
        <X aria-hidden="true" className="h-3.5 w-3.5" />
      </button>
    </div>
  )
}
