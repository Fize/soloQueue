import { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { CircleStop, ExternalLink, ScrollText } from 'lucide-react'
import { getPreviewLogs, stopPreview, type Preview } from '@/lib/api'
import { previewHostLabel, previewURL } from '@/lib/preview'
import { useConnectionStore } from '@/stores/connectionStore'
import { usePreviewStore } from '@/stores/previewStore'
import { Button, buttonVariants } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { useTranslation } from '@/lib/i18n'
import { cn } from '@/lib/utils'

const STATUS_TONE: Record<Preview['status'], string> = {
  running: 'bg-[var(--success)]/15 text-[var(--success)]',
  starting: 'bg-amber-500/15 text-amber-700 dark:text-amber-300',
  exited: 'bg-destructive/10 text-destructive',
}

/** The origin the console's API is reached at; previews live beside it. */
export function useConsoleOrigin(): string {
  const base = useConnectionStore((s) => s.getEffectiveBaseUrl())
  return base || window.location.origin
}

function PreviewLogs({ id }: { id: string }) {
  const { t } = useTranslation()
  const [logs, setLogs] = useState<string | null>(null)
  useEffect(() => {
    let cancelled = false
    getPreviewLogs(id)
      .then((l) => !cancelled && setLogs(l))
      .catch((err) => !cancelled && setLogs(String(err instanceof Error ? err.message : err)))
    return () => {
      cancelled = true
    }
  }, [id])
  return (
    <pre className="max-h-64 overflow-auto rounded-md bg-muted/60 p-2 font-mono text-[11px] leading-relaxed whitespace-pre-wrap break-all">
      {logs === null ? t('preview.loadingLogs') : logs || t('preview.noLogs')}
    </pre>
  )
}

export function PreviewList({ previews, compact = false }: { previews: Preview[]; compact?: boolean }) {
  const { t } = useTranslation()
  const origin = useConsoleOrigin()
  const fetchPreviews = usePreviewStore((s) => s.fetchPreviews)
  const [openLogs, setOpenLogs] = useState<string | null>(null)
  const [confirmStop, setConfirmStop] = useState<Preview | null>(null)
  const [stopping, setStopping] = useState(false)

  const doStop = async () => {
    if (!confirmStop) return
    setStopping(true)
    try {
      await stopPreview(confirmStop.id)
      await fetchPreviews()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      setStopping(false)
      setConfirmStop(null)
    }
  }

  if (previews.length === 0) {
    return <p className="px-1 py-6 text-center text-xs text-muted-foreground">{t('preview.empty')}</p>
  }

  return (
    <>
      <ul className="space-y-2">
        {previews.map((p) => {
          const url = previewURL(p.id, origin)
          return (
            <li key={p.id} className="rounded-lg border border-border bg-card p-3">
              <div className={cn('flex gap-2', compact ? 'flex-col' : 'items-start justify-between')}>
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="truncate text-sm font-medium">{p.name}</span>
                    <span className={cn('shrink-0 rounded px-1.5 py-0.5 text-[10px] font-medium', STATUS_TONE[p.status])}>
                      {t(`preview.status.${p.status}`)}
                    </span>
                  </div>
                  <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground">
                    {previewHostLabel(p.id)} → :{p.port}
                    {!compact && (p.source === 'manual' ? ` · ${t('preview.sourceManual')}` : p.work_dir ? ` · ${p.work_dir}` : '')}
                  </div>
                  {!compact && p.command && (
                    <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground" title={p.command}>
                      $ {p.command}
                    </div>
                  )}
                </div>
                <div className={cn('flex shrink-0 items-center gap-1', compact && '-ml-1')}>
                  {url && p.status !== 'exited' && (
                    <a
                      href={url}
                      target="_blank"
                      rel="noreferrer"
                      title={url}
                      className={buttonVariants({ variant: 'outline', size: 'xs' })}
                    >
                      <ExternalLink />
                      {t('preview.open')}
                    </a>
                  )}
                  {p.source === 'session' && (
                    <Button
                      variant="ghost"
                      size="icon-xs"
                      title={t('preview.logs')}
                      aria-pressed={openLogs === p.id}
                      onClick={() => setOpenLogs(openLogs === p.id ? null : p.id)}
                    >
                      <ScrollText />
                    </Button>
                  )}
                  <Button
                    variant="ghost"
                    size="icon-xs"
                    title={t('preview.stop')}
                    className="hover:text-destructive"
                    onClick={() => setConfirmStop(p)}
                  >
                    <CircleStop />
                  </Button>
                </div>
              </div>
              {openLogs === p.id && (
                <div className="mt-2">
                  <PreviewLogs id={p.id} />
                </div>
              )}
            </li>
          )
        })}
      </ul>
      <ConfirmDialog
        open={confirmStop !== null}
        onOpenChange={(open) => !open && setConfirmStop(null)}
        title={t('preview.stopTitle')}
        message={
          confirmStop?.source === 'manual'
            ? t('preview.stopManualMessage', { name: confirmStop?.name ?? '' })
            : t('preview.stopMessage', { name: confirmStop?.name ?? '' })
        }
        destructive
        confirmLabel={t('preview.stop')}
        loading={stopping}
        onConfirm={doStop}
      />
    </>
  )
}
