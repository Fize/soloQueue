import { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { Globe, Plus, RefreshCw } from 'lucide-react'
import { registerPreview } from '@/lib/api'
import { usePreviewStore } from '@/stores/previewStore'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { PreviewList } from '@/components/PreviewList'
import { useTranslation } from '@/lib/i18n'

function RegisterForm() {
  const { t } = useTranslation()
  const fetchPreviews = usePreviewStore((s) => s.fetchPreviews)
  const [name, setName] = useState('')
  const [port, setPort] = useState('')
  const [saving, setSaving] = useState(false)

  const portNumber = Number(port)
  const valid = Number.isInteger(portNumber) && portNumber >= 1 && portNumber <= 65535

  const submit = async (e: { preventDefault: () => void }) => {
    e.preventDefault()
    if (!valid) return
    setSaving(true)
    try {
      await registerPreview(name.trim(), portNumber)
      setName('')
      setPort('')
      await fetchPreviews()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      setSaving(false)
    }
  }

  return (
    <form onSubmit={submit} className="flex flex-wrap items-end gap-2" aria-label={t('preview.registerTitle')}>
      <label className="flex min-w-40 flex-1 flex-col gap-1 text-xs text-muted-foreground">
        {t('preview.name')}
        <Input value={name} onChange={(e) => setName(e.target.value)} placeholder={t('preview.namePlaceholder')} />
      </label>
      <label className="flex w-32 flex-col gap-1 text-xs text-muted-foreground">
        {t('preview.port')}
        <Input
          value={port}
          onChange={(e) => setPort(e.target.value.replace(/\D/g, ''))}
          inputMode="numeric"
          placeholder="3000"
        />
      </label>
      <Button type="submit" size="sm" disabled={!valid || saving}>
        <Plus />
        {t('preview.register')}
      </Button>
    </form>
  )
}

export function PreviewsPage() {
  const { t } = useTranslation()
  const { previews, loaded, error, fetchPreviews } = usePreviewStore()

  useEffect(() => {
    void fetchPreviews()
  }, [fetchPreviews])

  return (
    <div className="h-full w-full overflow-y-auto bg-background">
      <div className="mx-auto w-full max-w-4xl space-y-6 p-6 md:p-8">
        <header className="flex items-start justify-between gap-4">
          <div>
            <h1 className="flex items-center gap-2 text-lg font-semibold">
              <Globe className="h-5 w-5" />
              {t('preview.title')}
            </h1>
            <p className="mt-1 text-sm text-muted-foreground">{t('preview.description')}</p>
          </div>
          <Button variant="outline" size="sm" onClick={() => void fetchPreviews()} title={t('preview.refresh')}>
            <RefreshCw />
          </Button>
        </header>

        {error && <p className="text-sm text-destructive">{error}</p>}
        {loaded ? <PreviewList previews={previews} /> : !error && <p className="text-sm text-muted-foreground">…</p>}

        <section className="space-y-2 rounded-lg border border-border p-4">
          <h2 className="text-sm font-medium">{t('preview.registerTitle')}</h2>
          <p className="text-xs text-muted-foreground">{t('preview.registerHint')}</p>
          <RegisterForm />
        </section>
      </div>
    </div>
  )
}
