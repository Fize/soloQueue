import { useState, useEffect } from 'react'
import {
  listProviders,
  createProvider,
  updateProvider,
  deleteProvider,
  listModels,
  createModel,
  updateModel,
  deleteModel,
	getModelRoutes,
	updateModelRoutes,
	getClassifierConfig,
} from '@/lib/api'
import type { LLMProvider, LLMModel, ModelRoutesConfig, ClassifierConfig } from '@/types'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { toast } from 'sonner'
import { useTranslation } from '@/lib/i18n'
import { ImageModelsSection } from './ConfigTab/ImageModelsSection'
import { LLMSection } from './ConfigTab/LLMSection'

export function ModelsTab() {
  const { t } = useTranslation()
  const [tab, setTab] = useState<'conversation' | 'images' | 'routes'>('conversation')
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState('')
  const [providers, setProviders] = useState<LLMProvider[]>([])
  const [models, setModels] = useState<LLMModel[]>([])
  const [deleteProviderTarget, setDeleteProviderTarget] = useState<LLMProvider | null>(null)
  const [deleteModelTarget, setDeleteModelTarget] = useState<LLMModel | null>(null)
	const [modelRoutes, setModelRoutes] = useState<ModelRoutesConfig>({
		default: '',
		defaultEffort: '',
		background: '',
		backgroundEffort: '',
	})
	const [providerFilter, setProviderFilter] = useState('all')
	const [classifier, setClassifier] = useState<ClassifierConfig>({ engine: 'llm' })

	// Refreshes after a save keep the page mounted; only the first load and a
	// retry after a failed load show the loading state.
	const loadData = async (showLoading = false) => {
		if (showLoading) setLoading(true)
    setLoadError('')
		try {
			const [dbProviders, dbModels, dbDefaults, dbClassifier] = await Promise.all([
				listProviders(),
				listModels(),
				getModelRoutes(),
				getClassifierConfig(),
			])
			if (dbClassifier) setClassifier(dbClassifier)
			setProviders(dbProviders || [])
			setModels(dbModels || [])
			setModelRoutes({ defaultEffort: '', background: '', backgroundEffort: '', ...dbDefaults, default: dbDefaults?.default ?? '' })
		} catch (err) {
      toast.error((err as Error).message)
      setLoadError((err as Error).message)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    // Initial model load synchronizes local state from the API.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    loadData()
  }, [])

  const handleSaveDefaults = async () => {
    try {
		await updateModelRoutes(modelRoutes)
      toast.success(t('config.toastDefaultsUpdated'))
      loadData()
    } catch (err) {
      toast.error((err as Error).message)
    }
  }

  const handleCreateProvider = async (payload: LLMProvider) => {
    await createProvider(payload)
    toast.success(t('config.toastProviderCreated', { name: payload.name }))
    loadData()
  }

  const handleUpdateProviderAction = async (id: string, payload: LLMProvider) => {
    await updateProvider(id, payload)
    toast.success(t('config.toastProviderUpdated', { name: payload.name }))
    loadData()
  }

  const handleDeleteProviderAction = (id: string) => {
    const p = providers.find((p) => p.id === id)
    if (p) setDeleteProviderTarget(p)
  }

  const confirmDeleteProvider = async () => {
    if (!deleteProviderTarget) return
    try {
      const result = await deleteProvider(deleteProviderTarget.id)
      setDeleteProviderTarget(null)
      loadData()
      toast.success(t('config.toastProviderDeleted', { count: result.deletedModelCount }))
    } catch (err) {
      toast.error((err as Error).message)
      setDeleteProviderTarget(null)
    }
  }

  const handleToggleProviderStatus = async (p: LLMProvider) => {
    try {
      await updateProvider(p.id, { ...p, enabled: !p.enabled })
      loadData()
    } catch (err) {
      toast.error((err as Error).message)
    }
  }

  const handleSetProviderAsDefault = async (p: LLMProvider) => {
    try {
      await updateProvider(p.id, { ...p, isDefault: true })
      loadData()
    } catch (err) {
      toast.error((err as Error).message)
    }
  }

  const handleCreateModel = async (payload: LLMModel) => {
    await createModel(payload)
    toast.success(t('config.toastModelCreated', { name: payload.name }))
    loadData()
  }

  const handleUpdateModelAction = async (id: string, payload: LLMModel) => {
    await updateModel(payload.providerId, id, payload)
    toast.success(t('config.toastModelUpdated', { name: payload.name }))
    loadData()
  }

  const handleDeleteModelAction = (providerId: string, id: string) => {
    const m = models.find((m) => m.providerId === providerId && m.id === id)
    if (m) setDeleteModelTarget(m)
  }

  const confirmDeleteModel = async () => {
    if (!deleteModelTarget) return
    try {
      await deleteModel(deleteModelTarget.providerId, deleteModelTarget.id)
      setDeleteModelTarget(null)
      loadData()
      toast.success(t('config.toastModelDeleted'))
    } catch (err) {
      toast.error((err as Error).message)
      setDeleteModelTarget(null)
    }
  }

  const handleToggleModelStatus = async (m: LLMModel) => {
    try {
      await updateModel(m.providerId, m.id, { ...m, enabled: !m.enabled })
      loadData()
    } catch (err) {
      toast.error((err as Error).message)
    }
  }

  if (loading) {
    return (
      <div className="text-sm font-mono text-muted-foreground p-6">
        {t('common.loading')}
      </div>
    )
  }

  if (loadError) return <div className="space-y-3"><p role="alert" className="text-destructive">{loadError}</p><button className="rounded-md border px-3 py-2" onClick={() => void loadData(true)}>{t('config.retryLoad')}</button></div>

  return (
    <div className="space-y-6 pb-10">
      <div role="tablist" className="flex flex-wrap gap-2 rounded-lg bg-muted p-1 w-fit">
        {(['conversation', 'images', 'routes'] as const).map(key => <button key={key} role="tab" aria-selected={tab === key} onClick={() => setTab(key)} className={`rounded-md px-3 py-2 text-sm ${tab === key ? 'bg-background shadow-sm' : 'text-muted-foreground'}`}>{t(`config.modelsTab_${key}`)}</button>)}
      </div>
      {tab === 'images' ? <ImageModelsSection /> : <LLMSection
        view={tab}
        providers={providers}
        models={models}
		defaultModels={modelRoutes}
        classifier={classifier}
        onClassifierChange={setClassifier}
        providerFilter={providerFilter}
        onProviderFilterChange={setProviderFilter}
        onSaveDefaults={handleSaveDefaults}
		onDefaultModelsChange={setModelRoutes}
        onCreateProvider={handleCreateProvider}
        onUpdateProvider={handleUpdateProviderAction}
        onDeleteProvider={handleDeleteProviderAction}
        onToggleProviderStatus={handleToggleProviderStatus}
        onSetProviderAsDefault={handleSetProviderAsDefault}
        onCreateModel={handleCreateModel}
        onUpdateModel={handleUpdateModelAction}
        onDeleteModel={handleDeleteModelAction}
        onToggleModelStatus={handleToggleModelStatus}
      />}

      <ConfirmDialog
        open={!!deleteProviderTarget}
        onOpenChange={(open) => {
          if (!open) setDeleteProviderTarget(null)
        }}
        title={t('config.deleteProviderTitle')}
        message={
          deleteProviderTarget &&
          models.some((m) => m.providerId === deleteProviderTarget.id)
            ? t('config.deleteProviderMsg', {
                id: deleteProviderTarget.id,
                count: models.filter((m) => m.providerId === deleteProviderTarget.id).length,
              })
            : t('config.deleteProviderEmptyMsg', { id: deleteProviderTarget?.id || '' })
        }
        destructive
        onConfirm={confirmDeleteProvider}
        confirmLabel={t('config.deleteProviderTitle')}
      />
      <ConfirmDialog
        open={!!deleteModelTarget}
        onOpenChange={(open) => {
          if (!open) setDeleteModelTarget(null)
        }}
        title={t('config.deleteModelTitle')}
        message={t('config.deleteModelMsg', { id: deleteModelTarget?.id || '' })}
        destructive
        onConfirm={confirmDeleteModel}
        confirmLabel={t('config.deleteModelTitle')}
      />
    </div>
  )
}

export default ModelsTab
