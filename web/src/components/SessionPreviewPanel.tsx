import { useEffect } from 'react'
import { usePreviewStore } from '@/stores/previewStore'
import { previewBelongsTo } from '@/lib/preview'
import { PreviewList } from '@/components/PreviewList'
import { useTranslation } from '@/lib/i18n'

/** Previews started by one chat session, in the session inspector. */
export function SessionPreviewPanel({ sessionId }: { sessionId: string }) {
  const { t } = useTranslation()
  const { previews, loaded, fetchPreviews } = usePreviewStore()

  useEffect(() => {
    void fetchPreviews()
  }, [fetchPreviews])

  const mine = previews.filter((p) => previewBelongsTo(p.owner_id, sessionId))
  return (
    <div className="h-full overflow-y-auto p-3">
      {loaded ? <PreviewList previews={mine} compact /> : null}
      <p className="mt-3 text-[11px] text-muted-foreground">{t('preview.sessionHint')}</p>
    </div>
  )
}
