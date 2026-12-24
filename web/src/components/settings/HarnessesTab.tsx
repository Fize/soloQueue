import { useCallback, useEffect, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { AlertTriangle, Copy, Loader2, RefreshCw } from 'lucide-react'
import { toast } from 'sonner'
import { checkHarness, listHarnesses, updateHarnessPath } from '@/lib/api'
import { useTranslation } from '@/lib/i18n'
import type { HarnessInfo, HarnessStatus } from '@/types'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

const BADGE: Record<HarnessStatus['state'], 'success' | 'warning' | 'destructive' | 'outline'> = {
  ready: 'success',
  not_installed: 'outline',
  not_signed_in: 'warning',
  failed: 'destructive',
}

/** The coding CLIs on this machine that teams can run on. */
export function HarnessesTab() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [harnesses, setHarnesses] = useState<HarnessInfo[] | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    let active = true
    listHarnesses()
      .then((list) => active && setHarnesses(list))
      .catch((err) => active && setError((err as Error).message))
    return () => {
      active = false
    }
  }, [])

  return (
    <div className="space-y-6 pb-10">
      <div className="space-y-3">
        <p className="text-xs leading-relaxed text-muted-foreground">{t('harness.intro')}</p>
        <Button size="sm" variant="outline" onClick={() => navigate('/settings/agents?tab=teams')}>
          {t('harness.openTeams')}
        </Button>
      </div>
      {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
      {!harnesses && !error && <p className="text-xs text-muted-foreground">{t('common.loading')}</p>}
      {harnesses?.map((info) => <HarnessCard key={info.id} info={info} />)}
      <div className="space-y-1 text-[11px] leading-relaxed text-muted-foreground">
        <p>{t('harness.noteAccess')}</p>
        <p>{t('harness.noteCodex')}</p>
        <p>{t('harness.noteAcp')}</p>
      </div>
    </div>
  )
}

function HarnessCard({ info }: { info: HarnessInfo }) {
  const { t } = useTranslation()
  const [status, setStatus] = useState<HarnessStatus | null>(null)
  const [checking, setChecking] = useState(true)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(info.configured_path)
  const [path, setPath] = useState(info.configured_path)
  const [saving, setSaving] = useState(false)
  // Only the latest check may report: a new path makes an older one wrong.
  const latest = useRef(0)

  const check = useCallback(() => {
    const run = ++latest.current
    setChecking(true)
    setError('')
    return checkHarness(info.id, true)
      .then((next) => run === latest.current && setStatus(next))
      .catch((err) => run === latest.current && setError((err as Error).message))
      .finally(() => run === latest.current && setChecking(false))
  }, [info.id])

  useEffect(() => {
    const runs = latest
    // eslint-disable-next-line react-hooks/set-state-in-effect
    void check()
    return () => {
      runs.current++
    }
  }, [check])

  const savePath = async () => {
    const next = path.trim()
    setSaving(true)
    try {
      await updateHarnessPath(info.id, next)
      setSaved(next)
      setPath(next)
      toast.success(t('harness.pathSaved'))
      void check()
    } catch (err) {
      toast.error((err as Error).message)
    } finally {
      setSaving(false)
    }
  }

  const copy = async (text: string) => {
    try {
      await navigator.clipboard.writeText(text)
      toast.success(t('harness.copied'))
    } catch {
      // Without clipboard access the command can still be selected.
    }
  }

  const pathId = `harness-path-${info.id}`
  return (
    <section aria-label={info.name} className="space-y-3 rounded-lg border border-border p-4">
      <div className="flex items-center gap-2">
        <h2 className="text-sm font-bold text-foreground">{info.name}</h2>
        {info.experimental && <Badge variant="outline" className="text-[10px]">{t('harness.experimental')}</Badge>}
        {status && <Badge variant={BADGE[status.state]} className="text-[10px]">{t(`harness.state.${status.state}`)}</Badge>}
        <Button size="sm" variant="ghost" className="ml-auto gap-1.5" disabled={checking} onClick={() => void check()}>
          {checking ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
          {checking ? t('harness.checking') : t('harness.check')}
        </Button>
      </div>

      {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
      {status && status.state !== 'ready' && status.state !== 'not_signed_in' && (
        <p className="whitespace-pre-wrap break-words text-xs leading-relaxed text-muted-foreground">{status.detail}</p>
      )}
      {status?.command && (
        <div className="space-y-1.5 text-xs text-muted-foreground">
          <p>{t('harness.signIn')}</p>
          <div className="flex items-center gap-2 rounded-md bg-muted/40 px-3 py-1.5">
            <code className="min-w-0 flex-1 break-all font-mono text-foreground">{status.command}</code>
            <button
              type="button"
              onClick={() => void copy(status.command!)}
              aria-label={t('harness.copy')}
              title={t('harness.copy')}
              className="shrink-0 rounded p-1 hover:bg-muted hover:text-foreground"
            >
              <Copy className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
          </div>
        </div>
      )}
      {status?.path && (
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1 text-xs">
          <dt className="text-muted-foreground">{t('harness.version')}</dt>
          <dd className="text-foreground">{status.version || '—'}</dd>
          <dt className="text-muted-foreground">{t('harness.program')}</dt>
          <dd className="break-all font-mono text-foreground">{status.path}</dd>
          {status.models.length > 0 && (
            <>
              <dt className="text-muted-foreground">{t('harness.models')}</dt>
              <dd className="line-clamp-3 text-foreground" title={status.models.map((m) => m.id).join('\n')}>
                {status.models.map((m) => m.name || m.id).join(', ')}
              </dd>
            </>
          )}
        </dl>
      )}
      {info.billing_env.length > 0 && (
        <p className="flex items-start gap-1.5 text-xs leading-relaxed text-foreground">
          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--warning)]" aria-hidden="true" />
          {t('harness.billing', { name: info.name, names: info.billing_env.join(', ') })}
        </p>
      )}

      {info.command ? (
        <p className="text-[10px] leading-relaxed text-muted-foreground">
          {t('harness.added')} <code className="break-all font-mono">{info.command.join(' ')}</code>
        </p>
      ) : <form
        className="space-y-1.5"
        onSubmit={(e) => {
          e.preventDefault()
          void savePath()
        }}
      >
        <label htmlFor={pathId} className="block text-xs font-medium text-muted-foreground">{t('harness.path')}</label>
        <div className="flex gap-2">
          <div className="min-w-0 flex-1">
            <Input
              id={pathId}
              value={path}
              onChange={(e) => setPath(e.target.value)}
              placeholder={t('harness.pathPlaceholder')}
              className="font-mono text-xs"
            />
          </div>
          <Button type="submit" size="sm" disabled={saving || path.trim() === saved}>{t('common.save')}</Button>
        </div>
        <p className="text-[10px] leading-relaxed text-muted-foreground">{t('harness.pathHelp')}</p>
      </form>}
    </section>
  )
}
