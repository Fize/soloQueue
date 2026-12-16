import { useState, useEffect } from 'react'
import { Plus, Settings, Pencil, Trash2, ChevronDown, Loader2 } from 'lucide-react'
import { useTranslation } from '@/lib/i18n'
import { getChatGPTStatus, listChatGPTModels, listProviderRemoteModels, logoutChatGPT, startChatGPTLogin } from '@/lib/api/config-api'

function parseHeadersJson(json: string): Record<string, string> {
  try {
    const parsed = JSON.parse(json)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      throw new Error('Headers must be a JSON object')
    }
    return parsed as Record<string, string>
  } catch (e) {
    if (e instanceof Error && e.message === 'Headers must be a JSON object') throw e
    // eslint-disable-next-line preserve-caught-error
    throw new Error('Headers must be valid JSON object: ' + (e as Error).message)
  }
}

export function validateProviderForm(
  form: Partial<LLMProvider>,
  headersJson: string,
  useChatGPTSubscription = false,
): { fieldErrors: Record<string, string>; formError?: string } {
  const fieldErrors: Record<string, string> = {}
  if (!String(form.id || '').trim()) fieldErrors.id = 'Provider ID is required.'
  if (form.id === 'chatgpt' && !useChatGPTSubscription) fieldErrors.id = 'The "chatgpt" ID is reserved for subscription sign-in.'
  if (!String(form.name || '').trim()) fieldErrors.name = 'Display name is required.'
  if (!useChatGPTSubscription && !String(form.baseUrl || '').trim()) fieldErrors.baseUrl = 'API base URL is required.'
  try {
    parseHeadersJson(headersJson)
  } catch (error) {
    fieldErrors.headers = (error as Error).message
  }
  return { fieldErrors }
}

export function normalizeProviderTimeoutMs(value: number | undefined): number {
  return Number(value ?? 0)
}
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Select } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { Switch } from '@/components/ui/switch'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import type { LLMProvider, LLMModel, ClassifierConfig, ModelRoutesConfig } from '@/types'
import { ClassifierEngineControl } from './ClassifierEngineControl'
import { ModelRoutesEditor } from './ModelRoutesEditor'

/** Closed vocabulary, in the order the session picker renders it. */
const REASONING_EFFORTS = ['off', 'low', 'medium', 'high', 'xhigh', 'max'] as const

/** Literal so Tailwind's scanner sees it; shared by the header and every row. */
const MODEL_GRID = 'md:grid-cols-[minmax(12rem,1.5fr)_minmax(10rem,1.2fr)_5rem_8rem_7.5rem]'

function formatTokens(n?: number): string {
  if (!n) return '—'
  if (n >= 1_000_000) return `${+(n / 1_000_000).toFixed(1)}M`
  if (n >= 1_000) return `${Math.round(n / 1_000)}K`
  return String(n)
}

function orderEfforts(values: string[]): string[] {
  return REASONING_EFFORTS.filter((value) => values.includes(value))
}

interface LLMSectionProps {
  view?: 'conversation' | 'routes'

  providers: LLMProvider[]
  models: LLMModel[]
	defaultModels: ModelRoutesConfig
  classifier: ClassifierConfig
  onClassifierChange: (config: ClassifierConfig) => void
  providerFilter: string
  onProviderFilterChange: (value: string) => void
  onSaveDefaults: () => void
	onDefaultModelsChange: (config: ModelRoutesConfig) => void
  onCreateProvider: (provider: LLMProvider) => Promise<void>
  onUpdateProvider: (id: string, provider: LLMProvider) => Promise<void>
  onDeleteProvider: (id: string) => void
  onToggleProviderStatus: (provider: LLMProvider) => Promise<void>
  onSetProviderAsDefault: (provider: LLMProvider) => Promise<void>
  onCreateModel: (model: LLMModel) => Promise<void>
  onUpdateModel: (id: string, model: LLMModel) => Promise<void>
  onDeleteModel: (providerId: string, id: string) => void
  onToggleModelStatus: (model: LLMModel) => Promise<void>
}

export function LLMSection({
  view,
  providers,
  models,
  defaultModels,
  classifier,
  onClassifierChange,
  providerFilter,
  onProviderFilterChange,
  onSaveDefaults,
  onDefaultModelsChange,
  onCreateProvider,
  onUpdateProvider,
  onDeleteProvider,
  onToggleProviderStatus,
  onSetProviderAsDefault,
  onCreateModel,
  onUpdateModel,
  onDeleteModel,
  onToggleModelStatus,
}: LLMSectionProps) {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const activeProvider = providers.find(p => p.id === providerFilter) || providers[0]
  const activeProviderId = activeProvider?.id || ''
  const visibleModels = models.filter(m => m.providerId === activeProviderId && `${m.name} ${m.id} ${m.apiModel || ''}`.toLowerCase().includes(search.toLowerCase()))
  // Provider form state
  const [isAddingProvider, setIsAddingProvider] = useState(false)
  const [editingProvider, setEditingProvider] = useState<LLMProvider | null>(null)
  const [providerForm, setProviderForm] = useState<Partial<LLMProvider>>({})
  const [providerHeadersJson, setProviderHeadersJson] = useState('{}')
  const [providerFieldErrors, setProviderFieldErrors] = useState<Record<string, string>>({})
  const [providerError, setProviderError] = useState<string | null>(null)
  const [isSavingProvider, setIsSavingProvider] = useState(false)
  const [useChatGPTSubscription, setUseChatGPTSubscription] = useState(false)
  const [standardProviderDraft, setStandardProviderDraft] = useState<Partial<LLMProvider> | null>(null)
  const [standardHeadersDraft, setStandardHeadersDraft] = useState<string | null>(null)
  const [chatGPTConnected, setChatGPTConnected] = useState(false)
  const [chatGPTEmail, setChatGPTEmail] = useState('')
  const [chatGPTError, setChatGPTError] = useState<string | null>(null)
  const [chatGPTBusy, setChatGPTBusy] = useState(false)
  const hasChatGPTProvider = providers.some((provider) => provider.id === 'chatgpt')
  const isChatGPTSubscription = useChatGPTSubscription || editingProvider?.id === 'chatgpt'

  // Model form state
  const [isAddingModel, setIsAddingModel] = useState(false)
  const [editingModel, setEditingModel] = useState<LLMModel | null>(null)
  const [isSavingModel, setIsSavingModel] = useState(false)
  const [modelError, setModelError] = useState<string | null>(null)
  const [modelForm, setModelForm] = useState<Partial<LLMModel>>({
    generation: { temperature: 0.7, maxTokens: 4096 },
    thinking: { reasoningEfforts: [] },
  })
  const [remoteModels, setRemoteModels] = useState<string[]>([])
  const [remoteModelNames, setRemoteModelNames] = useState<Record<string, string>>({})
  const [isLoadingRemoteModels, setIsLoadingRemoteModels] = useState(false)
  const [remoteModelsError, setRemoteModelsError] = useState<string | null>(null)
  const [isComboboxOpen, setIsComboboxOpen] = useState(false)

  useEffect(() => {
    if (!hasChatGPTProvider) return
    let active = true
    let inFlight = false
    const refresh = async () => {
      if (!active || inFlight) return
      inFlight = true
      try {
        const status = await getChatGPTStatus()
        if (!active) return
        setChatGPTConnected(status.connected)
        setChatGPTEmail(status.connected ? status.email || '' : '')
      } catch {
        if (!active) return
        setChatGPTConnected(false)
        setChatGPTEmail('')
      } finally {
        inFlight = false
      }
    }
    void refresh()
    const timer = window.setInterval(() => { void refresh() }, 2500)
    return () => { active = false; window.clearInterval(timer) }
  }, [hasChatGPTProvider])

  const connectChatGPT = async () => {
    const authWindow = window.open('about:blank', '_blank')
    setChatGPTBusy(true)
    setChatGPTError(null)
    try {
      if (authWindow) authWindow.opener = null
      const { authorizationUrl } = await startChatGPTLogin()
      if (authWindow) authWindow.location.href = authorizationUrl
      else window.location.assign(authorizationUrl)
    } catch (error) {
      authWindow?.close()
      setChatGPTError((error as Error).message || 'Could not start ChatGPT sign-in')
    } finally {
      setChatGPTBusy(false)
    }
  }

  const disconnectChatGPT = async () => {
    setChatGPTBusy(true)
    setChatGPTError(null)
    try {
      const result = await logoutChatGPT()
      setChatGPTConnected(false)
      setChatGPTEmail('')
      if (!result.remoteRevocationConfirmed) setChatGPTError(result.error || 'Local sign-out succeeded, but remote revocation was not confirmed.')
    } catch (error) {
      setChatGPTError((error as Error).message || 'Could not sign out of ChatGPT')
    } finally {
      setChatGPTBusy(false)
    }
  }

  useEffect(() => {
    let active = true
    const providerId = modelForm.providerId
    if (!providerId) {
      // Clearing stale remote models follows the provider selection event.
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setRemoteModels([])
      setRemoteModelsError(null)
      return
    }

    const fetchModels = async () => {
      setIsLoadingRemoteModels(true)
      setRemoteModelsError(null)
      try {
        if (providerId === 'chatgpt') {
          const data = await listChatGPTModels()
          if (active) {
            setRemoteModels(data.map((model) => model.id))
            setRemoteModelNames(Object.fromEntries(data.map((model) => [model.id, model.name])))
          }
        } else {
          const data = await listProviderRemoteModels(providerId)
          if (active) {
            setRemoteModels(data || [])
            setRemoteModelNames({})
          }
        }
      } catch (err) {
        if (active) setRemoteModelsError((err as Error).message)
      } finally {
        if (active) setIsLoadingRemoteModels(false)
      }
    }

    fetchModels()
    return () => { active = false }
  }, [modelForm.providerId])

  const startAddProvider = () => {
    setProviderFieldErrors({})
    setProviderError(null)
    setIsAddingProvider(true)
    setEditingProvider(null)
    setUseChatGPTSubscription(false)
    setStandardProviderDraft(null)
    setStandardHeadersDraft(null)
    setProviderForm({
      id: '',
      name: '',
      baseUrl: '',
      apiKey: '',
      apiKeyEnv: '',
      enabled: true,
      isDefault: false,
      timeoutMs: 0,
      headers: {},
    })
    setProviderHeadersJson('{}')
  }

  const startEditProvider = (p: LLMProvider) => {
    setProviderFieldErrors({})
    setProviderError(null)
    setEditingProvider(p)
    setIsAddingProvider(false)
    setUseChatGPTSubscription(p.id === 'chatgpt')
    setProviderForm({ ...p })
    setProviderHeadersJson(JSON.stringify(p.headers || {}, null, 2))
  }

  const cancelProviderForm = () => {
    setIsAddingProvider(false)
    setEditingProvider(null)
    setProviderFieldErrors({})
    setProviderError(null)
    setUseChatGPTSubscription(false)
    setStandardProviderDraft(null)
    setStandardHeadersDraft(null)
  }

  const saveProviderForm = async () => {
    const validation = validateProviderForm(providerForm, providerHeadersJson, isChatGPTSubscription)
    setProviderFieldErrors(validation.fieldErrors)
    setProviderError(null)
    if (Object.keys(validation.fieldErrors).length > 0) return

    let headers: Record<string, string>
    try {
      headers = parseHeadersJson(providerHeadersJson)
    } catch (error) {
      setProviderError((error as Error).message)
      return
    }

    const isChatGPT = isChatGPTSubscription
    const payload: LLMProvider = {
      id: providerForm.id || '',
      name: providerForm.name || '',
      baseUrl: isChatGPT ? 'https://api.openai.com/v1' : providerForm.baseUrl || '',
      apiKey: isChatGPT ? '' : providerForm.apiKey || '',
      apiKeyEnv: isChatGPT ? '' : providerForm.apiKeyEnv || '',
      enabled: providerForm.enabled ?? true,
      isDefault: providerForm.isDefault ?? false,
      timeoutMs: normalizeProviderTimeoutMs(providerForm.timeoutMs),
      retry: providerForm.retry ?? { maxRetries: 3, initialDelayMs: 1000, maxDelayMs: 30000, backoffMultiplier: 2.0 },
      headers: isChatGPT ? {} : headers,
    }

    setIsSavingProvider(true)
    try {
      if (isAddingProvider) {
        await onCreateProvider(payload)
        setIsAddingProvider(false)
      } else if (editingProvider) {
        // Keep the edit form open; later saves target the saved id.
        await onUpdateProvider(editingProvider.id, payload)
        setEditingProvider(payload)
      }
    } catch (error) {
      setProviderError((error as Error).message || t('config.llmProviderSaveFailed'))
    } finally {
      setIsSavingProvider(false)
    }
  }

  const toggleChatGPTSubscription = (enabled: boolean) => {
    setUseChatGPTSubscription(enabled)
    if (enabled) {
      setStandardProviderDraft(providerForm)
      setStandardHeadersDraft(providerHeadersJson)
      setProviderForm((current) => ({ ...current, id: 'chatgpt', name: 'ChatGPT', baseUrl: 'https://api.openai.com/v1', apiKey: '', apiKeyEnv: '', headers: {} }))
      setProviderHeadersJson('{}')
    } else {
      setProviderForm(standardProviderDraft || { id: '', name: '', baseUrl: '', apiKey: '', apiKeyEnv: '', enabled: true, isDefault: false, timeoutMs: 0, headers: {} })
      setProviderHeadersJson(standardHeadersDraft || '{}')
      setStandardProviderDraft(null)
      setStandardHeadersDraft(null)
    }
  }

  const startAddModel = () => {
    setIsAddingModel(true)
    setEditingModel(null)
    setModelError(null)
    setModelForm({
      id: '',
      providerId: activeProviderId,
      name: '',
      apiModel: '',
      contextWindow: 128000,
      enabled: true,
      generation: { temperature: 0.7, maxTokens: 4096 },
      thinking: { reasoningEfforts: [] },
      vision: false,
    })
  }

  const startEditModel = (m: LLMModel) => {
    setEditingModel(m)
    setIsAddingModel(false)
    setModelError(null)
    setModelForm({ ...m })
  }

  const cancelModelForm = () => {
    setIsAddingModel(false)
    setEditingModel(null)
    setModelError(null)
  }

  const saveModelForm = async () => {
    if (isSavingModel) return
    setIsSavingModel(true)
    const payload: LLMModel = {
      id: modelForm.id || '',
      providerId: modelForm.providerId || '',
      name: modelForm.name || '',
      apiModel: modelForm.apiModel || '',
      contextWindow: Number(modelForm.contextWindow || 128000),
      enabled: modelForm.enabled ?? true,
      generation: {
        temperature: Number(modelForm.generation?.temperature ?? 0.7),
        maxTokens: Number(modelForm.generation?.maxTokens ?? 4096),
      },
      thinking: {
        reasoningEfforts: orderEfforts(modelForm.thinking?.reasoningEfforts ?? []),
        thinkingType: modelForm.thinking?.thinkingType || '',
      },
      vision: !!modelForm.vision,
    }

    setModelError(null)
    try {
      if (isAddingModel) {
        await onCreateModel(payload)
        setIsAddingModel(false)
      } else if (editingModel) {
        // Keep the edit form open; later saves target the saved id.
        await onUpdateModel(editingModel.id, payload)
        setEditingModel(payload)
      }
    } catch (err) {
      setModelError((err as Error).message)
    } finally {
      setIsSavingModel(false)
    }
  }

  return (
    <div className="space-y-8">
      {/* Model routing */}
      {view !== 'conversation' && <div className="rounded-xl border bg-card p-5 shadow-sm space-y-4">
        <div className="flex flex-col border-b pb-3">
          <div className="flex items-center gap-2">
            <Settings className="h-4 w-4 text-primary" />
            <h3 className="font-semibold text-foreground">{t('config.modelRoutesTitle')}</h3>
          </div>
          <p className="text-xs text-muted-foreground mt-1 leading-relaxed">
            {t('config.modelRoutesDesc')}
          </p>
        </div>
        <ModelRoutesEditor
          providers={providers}
          models={models}
          value={defaultModels}
          onChange={onDefaultModelsChange}
        />
        <div className="border-t pt-4 grid gap-3">
          <h4 className="text-sm font-medium text-foreground">{t('config.modelRouteSupportTitle')}</h4>
          <div className="grid gap-2 rounded-lg bg-muted/30 p-3">
            <label
              htmlFor={classifier.engine === 'laya' ? undefined : 'role-select-classifier'}
              className="text-sm font-semibold text-foreground"
            >
              {t('config.modelRouteClassifier')}
            </label>
            <div className="min-w-0">
              <p className="text-xs text-muted-foreground leading-relaxed">{t('config.modelRouteClassifierDesc')}</p>
            </div>
            <div className="min-w-0">
              <ClassifierEngineControl config={classifier} onChange={onClassifierChange} />
            </div>
          </div>
        </div>
        <div className="flex justify-end pt-2">
          <Button size="sm" onClick={onSaveDefaults}>
            {t('config.llmUpdateDefaults')}
          </Button>
        </div>
      </div>}

      {/* ─── LLM Providers ─── */}
      {view !== 'routes' && <div className="space-y-5">
      <div className="space-y-3 min-w-0">
        <div className="flex flex-wrap items-end justify-between gap-2">
          <div className="flex flex-col gap-1">
            <h3 className="text-sm font-semibold text-foreground">{t('config.llmProviders')}</h3>
            <p className="text-xs text-muted-foreground leading-relaxed">
              {t('config.llmProvidersDesc')}
            </p>
          </div>
          <Button size="sm" variant="outline" className="gap-1" onClick={startAddProvider}>
            <Plus className="h-3.5 w-3.5" />
            {t('config.llmAddProvider')}
          </Button>
        </div>

        <nav className="flex flex-wrap gap-2" aria-label={t('config.llmProviders')}>
          {providers.map(p => {
            const active = p.id === activeProviderId
            const count = models.filter(m => m.providerId === p.id).length
            return (
              <button
                key={p.id}
                type="button"
                aria-pressed={active}
                onClick={() => onProviderFilterChange(p.id)}
                className={`flex items-center gap-2 rounded-md border px-3 py-1.5 text-left transition-colors ${active ? 'border-primary/60 bg-primary/10 text-foreground' : 'bg-card text-muted-foreground hover:bg-muted hover:text-foreground'}`}
              >
                <span
                  aria-hidden
                  className={`h-1.5 w-1.5 shrink-0 rounded-full ${p.enabled ? 'bg-[var(--success)]' : 'bg-muted-foreground/40'}`}
                />
                <span className={`text-sm whitespace-nowrap ${active ? 'font-semibold' : 'font-medium'}`}>{p.name}</span>
                <span className="text-[11px] text-muted-foreground whitespace-nowrap">
                  {p.enabled ? '' : `${t('common.disabled')} · `}{t('config.llmModelCount', { count })}
                </span>
                {p.isDefault && (
                  <span className="rounded px-1.5 py-0.5 text-[10px] font-medium text-primary bg-primary/10">
                    {t('config.llmDefault')}
                  </span>
                )}
              </button>
            )
          })}
        </nav>
        {/* Provider Form (modal dialog) */}
        <Dialog
          open={isAddingProvider || !!editingProvider}
          onOpenChange={(open) => {
            if (!open) cancelProviderForm()
          }}
        >
          <DialogContent size="lg" className="max-h-[90vh] overflow-y-auto">
            <DialogHeader>
              <DialogTitle>
                {isAddingProvider ? t('config.llmAddProviderTitle') : t('config.llmEditProviderTitle', { name: editingProvider?.name || '' })}
              </DialogTitle>
              <DialogDescription>
                {isAddingProvider
                  ? useChatGPTSubscription ? t('config.llmChatGPTSubscriptionDesc') : t('config.llmAddProviderDesc')
                  : t('config.llmEditProviderDesc')}
              </DialogDescription>
              {providerError && (
                <div role="alert" className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
                  {providerError}
                </div>
              )}
            </DialogHeader>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              {isAddingProvider && !hasChatGPTProvider && (
                <label className="sm:col-span-2 flex items-start gap-3 rounded-md border border-border p-3 cursor-pointer">
                  <input type="checkbox" checked={useChatGPTSubscription} onChange={(e) => toggleChatGPTSubscription(e.target.checked)} className="mt-1 accent-primary" />
                  <span className="text-xs font-semibold text-foreground">{t('config.llmUseChatGPTSubscription')}</span>
                </label>
              )}
              <div className="flex flex-col gap-1">
                <label className="text-xs font-semibold text-muted-foreground">
                  {t('config.llmProviderId')}
                </label>
                <Input
                  value={providerForm.id || ''}
                  disabled={!!editingProvider || isChatGPTSubscription}
                  error={providerFieldErrors.id}
                  placeholder={t('config.llmProviderIdPlaceholder')}
                  onChange={(e) => setProviderForm((current) => ({ ...current, id: e.target.value }))}
                />
              </div>
              <div className="flex flex-col gap-1">
                <label className="text-xs font-semibold text-muted-foreground">{t('config.llmDisplayName')}</label>
                <Input
                  value={providerForm.name || ''}
                  error={providerFieldErrors.name}
                  placeholder={t('config.llmDisplayNamePlaceholder')}
                  onChange={(e) => setProviderForm({ ...providerForm, name: e.target.value })}
                />
              </div>
              {!isChatGPTSubscription && <div className="flex flex-col gap-1 sm:col-span-2">
                <label className="text-xs font-semibold text-muted-foreground">{t('config.llmApiBaseUrl')}</label>
                <Input
                  value={providerForm.baseUrl || ''}
                  error={providerFieldErrors.baseUrl}
                  placeholder={t('config.llmApiBaseUrlPlaceholder')}
                  onChange={(e) => setProviderForm({ ...providerForm, baseUrl: e.target.value })}
                />
              </div>}
              {!isChatGPTSubscription && <div className="flex flex-col gap-1">
                <label className="text-xs font-semibold text-muted-foreground">
                  {t('config.llmApiKeyDirect')}
                </label>
                <Input
                  type="password"
                  value={providerForm.apiKey || ''}
                  placeholder={t('config.llmApiKeyDirectPlaceholder')}
                  onChange={(e) => setProviderForm({ ...providerForm, apiKey: e.target.value })}
                />
              </div>}
              {!isChatGPTSubscription && <div className="flex flex-col gap-1">
                <label className="text-xs font-semibold text-muted-foreground">
                  {t('config.llmApiKeyEnv')}
                </label>
                <Input
                  value={providerForm.apiKeyEnv || ''}
                  placeholder={t('config.llmApiKeyEnvPlaceholder')}
                  onChange={(e) => setProviderForm({ ...providerForm, apiKeyEnv: e.target.value })}
                />
              </div>}
              <div className="flex flex-col gap-1">
                <label className="text-xs font-semibold text-muted-foreground">{t('config.llmTimeoutMs')}</label>
                <Input
                  type="number"
                  value={providerForm.timeoutMs ?? 0}
                  onChange={(e) =>
                    setProviderForm({ ...providerForm, timeoutMs: Number(e.target.value) })
                  }
                />
              </div>
              <div className="flex items-center gap-4 pt-4">
                <div className="flex items-center gap-2">
                  <Switch
                    checked={providerForm.isDefault || false}
                    onCheckedChange={(val) => setProviderForm({ ...providerForm, isDefault: val })}
                  />
                  <span className="text-xs font-semibold text-foreground">
                    {t('config.llmSetAsDefaultProvider')}
                  </span>
                </div>
                <div className="flex items-center gap-2">
                  <Switch
                    checked={providerForm.enabled ?? true}
                    onCheckedChange={(val) => setProviderForm({ ...providerForm, enabled: val })}
                  />
                  <span className="text-xs font-semibold text-foreground">{t('common.enabled')}</span>
                </div>
              </div>

              {/* Headers JSON */}
              {!isChatGPTSubscription && <div className="sm:col-span-2 border-t pt-3 mt-1">
                <h5 className="text-xs font-semibold text-foreground mb-2">{t('config.llmCustomHeaders')}</h5>
                <Textarea
                  value={providerHeadersJson}
                  error={providerFieldErrors.headers}
                  onChange={(e) => setProviderHeadersJson(e.target.value)}
                  placeholder={t('config.llmCustomHeadersPlaceholder')}
                  className="font-mono text-xs min-h-[80px]"
                  spellCheck={false}
                />
              </div>}
            </div>

            <DialogFooter>
              <Button size="sm" onClick={saveProviderForm} disabled={isSavingProvider}>
                {isSavingProvider
                  ? t('config.llmSavingProvider')
                  : isAddingProvider ? t('config.llmCreateProvider') : t('config.llmUpdateProvider')}
              </Button>
              <Button variant="outline" size="sm" onClick={cancelProviderForm}>
                {t('common.cancel')}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>

        {providers.length === 0 && !isAddingProvider && (
          <div className="text-center p-6 border border-dashed rounded-lg text-xs text-muted-foreground">
            {t('config.llmNoProviders')}
          </div>
        )}
      </div>

      {/* ─── Selected provider + its models ─── */}
      <div className="space-y-5 min-w-0">
        {activeProvider && (() => {
          const p = activeProvider
          return (
            <header className="flex flex-col gap-3 rounded-lg border bg-card p-4 sm:flex-row sm:items-start sm:justify-between">
              <div className="min-w-0 space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <h3 className="truncate text-base font-semibold text-foreground">{p.name}</h3>
                  <span className="font-mono text-xs text-muted-foreground">{p.id}</span>
                  {p.isDefault && (
                    <span className="rounded px-1.5 py-0.5 text-[10px] font-medium text-primary bg-primary/10">
                      {t('config.llmDefault')}
                    </span>
                  )}
                </div>
                {p.id === 'chatgpt' ? (
                  <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground break-all">
                    <span>{chatGPTConnected ? `Connected${chatGPTEmail ? ` · ${chatGPTEmail}` : ''}` : 'Not connected'}</span>
                    <Button size="xs" variant="outline" onClick={() => void connectChatGPT()} disabled={chatGPTBusy}>
                      {chatGPTConnected ? 'Reconnect' : 'Sign in with ChatGPT'}
                    </Button>
                    {chatGPTConnected && <Button size="xs" variant="ghost" onClick={() => void disconnectChatGPT()} disabled={chatGPTBusy}>Sign out</Button>}
                  </div>
                ) : (
                  <p className="truncate font-mono text-xs text-muted-foreground" title={p.baseUrl}>{p.baseUrl}</p>
                )}
                {chatGPTError && <p role="alert" className="text-xs text-destructive">{chatGPTError}</p>}
              </div>
              <div className="flex shrink-0 items-center gap-2">
                <label className="flex items-center gap-2 pr-1 text-xs text-muted-foreground">
                  <Switch checked={p.enabled} onCheckedChange={() => onToggleProviderStatus(p)} />
                  {t('common.enabled')}
                </label>
                {!p.isDefault && (
                  <Button size="xs" variant="ghost" onClick={() => onSetProviderAsDefault(p)}>
                    {t('config.llmSetAsDefault')}
                  </Button>
                )}
                <Button size="xs" variant="outline" onClick={() => startEditProvider(p)}>
                  {t('common.edit')}
                </Button>
                <Button
                  size="icon-xs"
                  variant="ghost"
                  className="text-muted-foreground hover:text-destructive"
                  aria-label={`${t('common.delete')} ${p.name}`}
                  title={t('common.delete')}
                  onClick={() => onDeleteProvider(p.id)}
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </Button>
              </div>
            </header>
          )
        })()}

        <div className="flex flex-wrap items-center justify-between gap-2">
          <h4 className="text-sm font-semibold text-foreground">
            {t('config.llmModels')}
            <span className="ml-1.5 font-normal text-muted-foreground">{visibleModels.length}</span>
          </h4>
          <div className="flex items-center gap-2">
            <Input className="w-56" aria-label={t('common.search')} placeholder={t('common.search')} value={search} onChange={e => setSearch(e.target.value)} />
            <Button size="sm" className="gap-1" onClick={startAddModel} disabled={!activeProvider}>
              <Plus className="h-3.5 w-3.5" />
              {t('config.llmAddModel')}
            </Button>
          </div>
        </div>
        {/* Model Form (modal dialog) */}
        <Dialog
          open={isAddingModel || !!editingModel}
          onOpenChange={(open) => {
            if (!open && !isSavingModel) cancelModelForm()
          }}
        >
          <DialogContent size="lg" className="max-h-[90vh] overflow-y-auto">
            <DialogHeader>
              <DialogTitle>
                {isAddingModel ? t('config.llmAddModelTitle') : t('config.llmEditModelTitle', { name: editingModel?.name || '' })}
              </DialogTitle>
              <DialogDescription>
                {isAddingModel
                  ? t('config.llmAddModelDesc')
                  : t('config.llmEditModelDesc')}
              </DialogDescription>
            </DialogHeader>
            {modelError && (
              <div className="rounded-md bg-destructive/10 border border-destructive/20 p-3 text-sm text-destructive">
                {modelError}
              </div>
            )}
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div className="flex flex-col gap-1">
                <label className="text-xs font-semibold text-muted-foreground">{t('config.llmModelId')}</label>
                <Input
                  value={modelForm.id || ''}
                  placeholder={t('config.llmModelIdPlaceholder')}
                  // The id is what agents, routes and sessions refer to; the
                  // server keeps it fixed, so only a new model can set it.
                  disabled={!!editingModel}
                  onChange={(e) => setModelForm({ ...modelForm, id: e.target.value })}
                />
              </div>
              <div className="flex flex-col gap-1">
                <label className="text-xs font-semibold text-muted-foreground">{t('config.llmDisplayName')}</label>
                <Input
                  value={modelForm.name || ''}
                  placeholder={t('config.llmDisplayNamePlaceholder')}
                  onChange={(e) => setModelForm({ ...modelForm, name: e.target.value })}
                />
              </div>
              <div className="flex flex-col gap-1">
                <Select
                  label={t('config.llmProviderLabel')}
                  value={modelForm.providerId || ''}
                  onChange={(v) => setModelForm({ ...modelForm, providerId: v })}
                  placeholder={t('config.llmSelectProvider')}
                  options={[
                    { value: '', label: t('config.llmSelectProvider') },
                    ...providers.map((p) => ({ value: p.id, label: p.name })),
                  ]}
                />
              </div>
              <div className="flex flex-col gap-1 relative">
                <label className="text-xs font-semibold text-muted-foreground">
                  {t('config.llmApiModelName')}
                </label>
                <div className="relative">
                  <Input
                    value={modelForm.apiModel || ''}
                    placeholder={t('config.llmSelectRemoteModel')}
                    onChange={(e) => setModelForm({ ...modelForm, apiModel: e.target.value })}
                    onFocus={() => setIsComboboxOpen(true)}
                    onBlur={() => {
                      // Delay closing to let onMouseDown trigger first
                      setTimeout(() => setIsComboboxOpen(false), 200)
                    }}
                    className="pr-8"
                  />
                  <button
                    type="button"
                    onClick={() => setIsComboboxOpen((prev) => !prev)}
                    className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground focus:outline-none"
                  >
                    {isLoadingRemoteModels ? (
                      <Loader2 className="h-4 w-4 animate-spin text-muted-foreground/60" />
                    ) : (
                      <ChevronDown className="h-4 w-4" />
                    )}
                  </button>
                </div>

                {isComboboxOpen && (
                  <div className="absolute z-50 left-0 right-0 top-full mt-1 max-h-60 overflow-y-auto rounded-md border border-border bg-popover p-1 shadow-lg">
                    {isLoadingRemoteModels && (
                      <div className="flex items-center gap-2 px-2 py-1.5 text-xs text-muted-foreground">
                        <Loader2 className="h-3 w-3 animate-spin" />
                        {t('config.llmLoadingRemoteModels')}
                      </div>
                    )}
                    {remoteModelsError && (
                      <div className="px-2 py-1.5 text-xs text-destructive">
                        {t('config.llmFailedToLoadRemoteModels')}: {remoteModelsError}
                      </div>
                    )}
                    {!isLoadingRemoteModels && !remoteModelsError && (
                      <>
                        {(() => {
                          const query = (modelForm.apiModel || '').toLowerCase()
                          const filtered = remoteModels.filter((model) =>
                            model.toLowerCase().includes(query)
                          )

                          if (filtered.length === 0) {
                            return (
                              <div className="px-2 py-1.5 text-xs text-muted-foreground">
                                {query ? t('common.none') : t('config.llmSelectRemoteModel')}
                              </div>
                            )
                          }

                          return filtered.map((model) => (
                            <button
                              key={model}
                              type="button"
                              onMouseDown={() => {
                                setModelForm({ ...modelForm, apiModel: model })
                                setIsComboboxOpen(false)
                              }}
                              className="w-full text-left flex cursor-default select-none items-center rounded-sm px-2 py-1.5 text-xs outline-none hover:bg-muted focus:bg-muted text-foreground transition-colors"
                            >
                              {remoteModelNames[model] ? `${remoteModelNames[model]} (${model})` : model}
                            </button>
                          ))
                        })()}
                      </>
                    )}
                  </div>
                )}
              </div>
              <div className="flex flex-col gap-1">
                <label className="text-xs font-semibold text-muted-foreground">
                  {t('config.llmContextWindow')}
                </label>
                <Input
                  type="number"
                  value={modelForm.contextWindow || 128000}
                  onChange={(e) =>
                    setModelForm({ ...modelForm, contextWindow: Number(e.target.value) })
                  }
                />
              </div>
              <div className="flex items-center gap-4 pt-4">
                <div className="flex items-center gap-2">
                  <Switch
                    checked={modelForm.enabled ?? true}
                    onCheckedChange={(val) => setModelForm({ ...modelForm, enabled: val })}
                  />
                  <span className="text-xs font-semibold text-foreground">{t('common.enabled')}</span>
                </div>
              </div>
              <details className="sm:col-span-2 border-t pt-3"><summary className="cursor-pointer text-sm font-medium">{t('config.modelAdvanced')}</summary><div className="grid gap-4 sm:grid-cols-2 pt-4">
              <div className="flex flex-col gap-1">
                <label className="text-xs font-semibold text-muted-foreground">
                  {t('config.llmTemperature', { val: modelForm.generation?.temperature ?? 0.7 })}
                </label>
                <input
                  type="range"
                  min={0}
                  max={2}
                  step={0.05}
                  value={modelForm.generation?.temperature ?? 0.7}
                  onChange={(e) =>
                    setModelForm({
                      ...modelForm,
                      generation: {
                        ...(modelForm.generation || { maxTokens: 4096 }),
                        temperature: Number(e.target.value),
                      },
                    })
                  }
                  className="w-full h-1.5 bg-muted rounded-lg appearance-none cursor-pointer accent-primary"
                />
              </div>
              <div className="flex flex-col gap-1">
                <label className="text-xs font-semibold text-muted-foreground">{t('config.llmMaxTokens')}</label>
                <Input
                  type="number"
                  value={modelForm.generation?.maxTokens ?? 4096}
                  onChange={(e) =>
                    setModelForm({
                      ...modelForm,
                      generation: {
                        ...(modelForm.generation || { temperature: 0.7 }),
                        maxTokens: Number(e.target.value),
                      },
                    })
                  }
                />
              </div>

              {/* Thinking config */}
              <div className="sm:col-span-2 border-t pt-3 mt-1">
                <h5 className="text-xs font-semibold text-foreground mb-2">{t('config.llmThinkingReasoning')}</h5>
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                  <div className="flex flex-col gap-1">
                    <span className="text-[10px] font-semibold text-muted-foreground">
                      {t('config.llmReasoningEfforts')}
                    </span>
                    <div role="group" aria-label={t('config.llmReasoningEfforts')} className="flex flex-wrap gap-1">
                      {REASONING_EFFORTS.map((value) => {
                        const selected = (modelForm.thinking?.reasoningEfforts ?? []).includes(value)
                        return (
                          <button
                            key={value}
                            type="button"
                            aria-pressed={selected}
                            onClick={() => {
                              const current = modelForm.thinking?.reasoningEfforts ?? []
                              const next = selected
                                ? current.filter((item) => item !== value)
                                : [...current, value]
                              setModelForm({
                                ...modelForm,
                                thinking: {
                                  ...(modelForm.thinking || {}),
                                  reasoningEfforts: orderEfforts(next),
                                },
                              })
                            }}
                            className={`rounded-md px-2 py-1 text-[11px] font-semibold transition-colors cursor-pointer hover:text-foreground ${
                              selected ? 'bg-primary text-primary-foreground' : 'bg-muted text-muted-foreground'
                            }`}
                          >
                            {value}
                          </button>
                        )
                      })}
                    </div>
                    <p className="text-[10px] text-muted-foreground leading-relaxed">
                      {t('config.llmReasoningEffortHint')}
                    </p>
                  </div>
                  <div className="flex flex-col gap-1">
                    <label className="text-[10px] font-semibold text-muted-foreground">
                      {t('config.llmThinkingType')}
                    </label>
                    <Input
                      value={modelForm.thinking?.thinkingType || ''}
                      onChange={(e) =>
                        setModelForm({
                          ...modelForm,
                          thinking: {
                            ...(modelForm.thinking || {}),
                            thinkingType: e.target.value,
                          },
                        })
                      }
                      placeholder={t('config.llmThinkingTypePlaceholder')}
                    />
                  </div>
                </div>
              </div>

              </div></details>
              {/* Vision config */}
              <div className="sm:col-span-2 border-t pt-3 mt-1">
                <h5 className="text-xs font-semibold text-foreground mb-2">{t('config.llmVisionMultimodal')}</h5>
                <div className="flex items-center gap-2">
                  <Switch
                    checked={modelForm.vision || false}
                    onCheckedChange={(val) =>
                      setModelForm({
                        ...modelForm,
                        vision: val,
                      })
                    }
                  />
                  <span className="text-xs font-semibold text-foreground">{t('config.llmEnableVision')}</span>
                </div>
                <p className="text-[10px] text-muted-foreground mt-1">
                  {t('config.llmVisionDesc')}
                </p>
              </div>
            </div>
            <DialogFooter>
              <Button size="sm" disabled={isSavingModel} onClick={saveModelForm}>
                {isAddingModel ? t('config.llmCreateModel') : t('config.llmUpdateModel')}
              </Button>
              <Button variant="outline" size="sm" disabled={isSavingModel} onClick={cancelModelForm}>
                {t('common.cancel')}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>

        {/* Model List */}
        <div className="rounded-lg border overflow-hidden">
          <div className={`hidden md:grid ${MODEL_GRID} gap-4 border-b bg-muted/30 px-4 py-2 text-[11px] font-medium text-muted-foreground`}>
            <span>{t('common.name')}</span>
            <span>{t('config.llmApiModelName')}</span>
            <span className="text-right">{t('config.llmContextWindow')}</span>
            <span>{t('config.llmCapabilities')}</span>
            <span className="sr-only">{t('common.actions')}</span>
          </div>
          {visibleModels.map(m => {
            const thinks = m.thinking?.reasoningEfforts?.some((effort) => effort !== 'off')
            return (
              <div
                key={`${m.providerId}:${m.id}`}
                className={`grid grid-cols-1 ${MODEL_GRID} gap-2 md:gap-4 items-center border-b last:border-0 px-4 py-3 text-xs transition-colors hover:bg-muted/30`}
              >
                <div className={`min-w-0 ${m.enabled ? '' : 'opacity-50'}`}>
                  <p className="truncate text-sm font-medium text-foreground" title={m.name}>{m.name}</p>
                  {m.id !== m.name && <p className="truncate font-mono text-[11px] text-muted-foreground" title={m.id}>{m.id}</p>}
                </div>
                <span className={`truncate font-mono text-muted-foreground ${m.enabled ? '' : 'opacity-50'}`} title={m.apiModel || m.id}>{m.apiModel || m.id}</span>
                <span className={`tabular-nums md:text-right text-foreground ${m.enabled ? '' : 'opacity-50'}`} title={m.contextWindow?.toLocaleString()}>{formatTokens(m.contextWindow)}</span>
                <div className={`flex flex-wrap gap-1 ${m.enabled ? '' : 'opacity-50'}`}>
                  {thinks && <span className="rounded px-1.5 py-0.5 text-[10px] font-medium bg-primary/10 text-primary">{t('config.llmThinkingBadge')}</span>}
                  {m.vision && <span className="rounded px-1.5 py-0.5 text-[10px] font-medium bg-muted text-foreground">{t('config.llmVisionBadge')}</span>}
                  {!thinks && !m.vision && <span className="text-muted-foreground">—</span>}
                </div>
                <div className="flex items-center gap-1 md:justify-end">
                  <label className="mr-1 flex">
                    <span className="sr-only">{`${t('common.enabled')} ${m.name}`}</span>
                    <Switch checked={m.enabled} onCheckedChange={() => onToggleModelStatus(m)} />
                  </label>
                  <Button size="icon-xs" variant="ghost" className="text-muted-foreground hover:text-foreground" aria-label={`${t('common.edit')} ${m.name}`} title={t('common.edit')} onClick={() => startEditModel(m)}>
                    <Pencil className="h-3.5 w-3.5" />
                  </Button>
                  <Button size="icon-xs" variant="ghost" className="text-muted-foreground hover:text-destructive" aria-label={`${t('common.delete')} ${m.name}`} title={t('common.delete')} onClick={() => onDeleteModel(m.providerId, m.id)}>
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                </div>
              </div>
            )
          })}
          {visibleModels.length === 0 && <p className="p-8 text-center text-sm text-muted-foreground">{t('config.llmNoModels')}</p>}
        </div>
      </div>
      </div>}
    </div>
  )
}
