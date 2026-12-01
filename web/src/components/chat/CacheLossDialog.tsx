import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { useTranslation } from '@/lib/i18n'
import type { CacheAdvice } from '@/types'

export interface CacheLossDialogProps {
  /** The advice the server attached to the held-back switch; null closes the dialog. */
  cache: CacheAdvice | null
  busy?: boolean
  onSwitch: () => void
  onCompactAndSwitch: () => void
  onCancel: () => void
}

/**
 * Asks before a model switch throws away the provider's prefix cache. Compacting
 * first is offered because the re-read after a switch is then small.
 */
export function CacheLossDialog({ cache, busy = false, onSwitch, onCompactAndSwitch, onCancel }: CacheLossDialogProps) {
  const { t } = useTranslation()
  const partial = cache?.state === 'partial'
  return (
    <Dialog open={cache !== null} onOpenChange={(open) => { if (!open && !busy) onCancel() }}>
      <DialogContent className="max-w-md">
        <DialogHeader>
          <DialogTitle>{t('chat.cacheLossTitle')}</DialogTitle>
          <DialogDescription>
            {cache
              ? t(partial ? 'chat.cacheLossBodyPartial' : 'chat.cacheLossBody', {
                  model: cache.model || t('chat.cacheLossThisModel'),
                })
              : ''}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button size="sm" onClick={onSwitch} disabled={busy}>
            {t('chat.cacheLossSwitch')}
          </Button>
          <Button variant="outline" size="sm" onClick={onCompactAndSwitch} disabled={busy}>
            {t('chat.cacheLossCompact')}
          </Button>
          <Button variant="outline" size="sm" onClick={onCancel} disabled={busy}>
            {t('common.cancel')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
