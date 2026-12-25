import { useEffect, useRef, useCallback, lazy, Suspense, Component, type ErrorInfo, type ReactNode } from 'react'
import { HashRouter, Routes, Route, Navigate, useLocation, useNavigate } from 'react-router-dom'
import { fetchNewChatContext } from '@/lib/projectTeams'
import { cn } from '@/lib/utils'
import { PanelRightOpen, Loader2 } from 'lucide-react'
import { Sidebar } from '@/components/Sidebar'
import { LeaderModelBanner } from '@/components/LeaderModelBanner'
import { useUIStore } from '@/stores/uiStore'
import { TooltipProvider } from '@/components/ui/tooltip'
import { Toaster } from 'sonner'
import { wsManager } from '@/lib/websocket'
import { notificationManager } from '@/lib/notification'
import { useConnectionStore } from '@/stores/connectionStore'
import { useRuntimeStore } from '@/stores/runtimeStore'
import { useChatStore } from '@/stores/chatStore'
import { useTranscriptStore } from '@/stores/transcriptStore'
import { useAgentStore } from '@/stores/agentStore'
import { translate, useTranslation } from '@/lib/i18n'
import { useWorkspaceCapabilities } from '@/hooks/useWorkspaceCapabilities'

// Lazy-loaded route components — split into separate chunks for faster initial load
const ChatPage = lazy(() => import('@/components/ChatPage').then((m) => ({ default: m.ChatPage })))
const AssistantPage = lazy(() =>
  import('@/components/AssistantPage').then((m) => ({ default: m.AssistantPage }))
)
const AgentDetailPage = lazy(() =>
  import('@/components/AgentDetailPage').then((m) => ({ default: m.AgentDetailPage }))
)
const CronPage = lazy(() => import('@/components/CronPage').then((m) => ({ default: m.CronPage })))
const ErrandsPage = lazy(() => import('@/components/ErrandsPage').then((m) => ({ default: m.ErrandsPage })))
const PreviewsPage = lazy(() => import('@/components/PreviewsPage').then((m) => ({ default: m.PreviewsPage })))
const SettingsLayout = lazy(() =>
  import('@/components/SettingsLayout').then((m) => ({ default: m.SettingsLayout }))
)
const ModelsTab = lazy(() =>
  import('@/components/settings/ModelsTab').then((m) => ({ default: m.ModelsTab }))
)
const MemoryTab = lazy(() =>
  import('@/components/settings/MemoryTab').then((m) => ({ default: m.MemoryTab }))
)
const SafetyTab = lazy(() =>
  import('@/components/settings/SafetyTab').then((m) => ({ default: m.SafetyTab }))
)
const AgentsTab = lazy(() =>
  import('@/components/settings/AgentsTab').then((m) => ({ default: m.AgentsTab }))
)
const CapabilitiesTab = lazy(() =>
  import('@/components/settings/CapabilitiesTab').then((m) => ({ default: m.CapabilitiesTab }))
)
const ChannelsTab = lazy(() =>
  import('@/components/settings/ChannelsTab').then((m) => ({ default: m.ChannelsTab }))
)
const ConnectionTab = lazy(() =>
  import('@/components/settings/ConnectionTab').then((m) => ({ default: m.ConnectionTab }))
)
const StatsTab = lazy(() =>
  import('@/components/settings/StatsTab').then((m) => ({ default: m.StatsTab }))
)
const HarnessesTab = lazy(() => import('@/components/settings/HarnessesTab').then((m) => ({ default: m.HarnessesTab })))
const StorageTab = lazy(() => import('@/components/settings/StorageTab').then((m) => ({ default: m.StorageTab })))
const GeneralTab = lazy(() =>
  import('@/components/settings/GeneralTab').then((m) => ({ default: m.GeneralTab }))
)
function RouteFallback() {
  return (
    <div
      className="flex h-full items-center justify-center bg-background gap-2"
      role="status"
      aria-live="polite"
    >
      <Loader2 className="h-4 w-4 animate-spin text-signal" aria-hidden="true" />
      <span className="text-sm text-muted-foreground font-mono">Loading…</span>
    </div>
  )
}

class RouteErrorBoundary extends Component<{ children: ReactNode }, { hasError: boolean }> {
  state = { hasError: false }

  static getDerivedStateFromError() {
    return { hasError: true }
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error('Failed to load application route:', error, info)
  }

  render() {
    if (this.state.hasError) {
      return (
        <div className="flex h-full flex-col items-center justify-center gap-3 bg-background px-6 text-center" role="alert">
          <p className="text-sm text-foreground">This page could not be loaded.</p>
          <p className="text-xs text-muted-foreground">The latest app files may not be available yet.</p>
          <button
            type="button"
            className="rounded-md border border-border px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted cursor-pointer"
            onClick={() => window.location.reload()}
          >
            Reload
          </button>
        </div>
      )
    }
    return this.props.children
  }
}

const LAST_ROUTE_KEY = 'soloqueue_last_route'

function getLastRoute() {
  try {
    const route = localStorage.getItem(LAST_ROUTE_KEY)
    const knownPrefixes = [
      '/chat',
      '/assistant',
      '/agents/',
      '/cron',
      '/stats',
      '/settings',
    ]
    if (route && knownPrefixes.some((p) => route.startsWith(p))) return route
  } catch {
    // localStorage may be unavailable (private mode, disabled storage).
    // Intentional silent fallback to '/chat'.
  }
  return '/chat'
}

// The browser only reports backend connectivity; lifecycle belongs to the
// `serve`/`start` commands.
function ConnectionStatusBar() {
  const status = useRuntimeStore((s) => s.connectionStatus)
  if (status === 'connected') return null
  return <div className="h-[4px] w-full shrink-0 bg-warning" aria-label="Backend disconnected" />
}

// ─── App ──────────────────────────────────────────────────────────────────────

function App() {
  const location = useLocation()
  const theme = useUIStore((s) => s.theme)
  const sidebarCollapsed = useRuntimeStore((s) => s.sidebarCollapsed)
  const setSidebarCollapsed = useRuntimeStore((s) => s.setSidebarCollapsed)
  const { t } = useTranslation()
  const { workspace } = useWorkspaceCapabilities()
  const mobileSettings = workspace === 'phone'

  useEffect(() => {
    // Phone content needs the full viewport; navigation remains available as a drawer.
    if (mobileSettings) setSidebarCollapsed(true)
  }, [mobileSettings, location.pathname, setSidebarCollapsed])

  const toggleCollapse = useCallback(() => {
    setSidebarCollapsed(!sidebarCollapsed)
  }, [sidebarCollapsed, setSidebarCollapsed])

  // New chat in the project in view (or the last used one) with that project's
  // default team — no selection step. ⌘/Ctrl+N belongs to the browser and
  // cannot be intercepted, so this uses ⌘/Ctrl+Shift+O.
  const navigate = useNavigate()
  const startNewChat = useCallback(async () => {
    const { sessions, drafts, activeSessionId, beginDraft } = useChatStore.getState()
    const active = location.pathname.startsWith('/chat/')
      ? drafts.find((s) => s.id === activeSessionId) ?? sessions.find((s) => s.id === activeSessionId)
      : undefined
    const inView = active?.type === 'l2' ? active.project_path || null : ''
    try {
      const ctx = await fetchNewChatContext(inView, sessions)
      if (!ctx) {
        navigate('/chat')
        return
      }
      navigate(`/chat/${beginDraft(ctx.group, ctx.projectPath, ctx.projectId)}`)
    } catch {
      navigate('/chat')
    }
  }, [navigate, location.pathname])

  useEffect(() => {
    const onShortcut = (event: KeyboardEvent) => {
      const target = event.target as HTMLElement | null
      const typing = target?.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(target?.tagName || '')
      const mod = event.metaKey || event.ctrlKey
      if (!typing && mod && event.key.toLowerCase() === 'b') {
        event.preventDefault()
        toggleCollapse()
      }
      // Works while typing too: it is a chord, not a character.
      if (mod && event.shiftKey && !event.altKey && event.key.toLowerCase() === 'o') {
        event.preventDefault()
        void startNewChat()
      }
    }
    window.addEventListener('keydown', onShortcut)
    return () => window.removeEventListener('keydown', onShortcut)
  }, [toggleCollapse, startNewChat])

  useEffect(() => {
    // Transient redirect routes (launch root, /new-chat) must never clobber
    // the stored route before the restore navigation lands.
    if (location.pathname === '/' || location.pathname === '/new-chat') return
    try {
      localStorage.setItem(LAST_ROUTE_KEY, `${location.pathname}${location.search}${location.hash}`)
    } catch {
      // localStorage may be unavailable; persistence is best-effort.
    }
  }, [location.pathname, location.search, location.hash])

  useEffect(() => {
    wsManager.connect()

    // Subscribe to notifications from the backend.
    const unsubNotify = wsManager.subscribe('notification', (payload) => {
      const keys: Record<string, string> = {
        cron_delivery_failed: 'notification.cronDeliveryFailed',
        cron_wechat_session_expired: 'notification.cronWechatExpired',
        errand_needs_user: 'notification.errandNeedsUser',
      }
      const key = payload.code ? keys[payload.code] : undefined
      notificationManager.show(
        key
          ? {
              ...payload,
              body: translate(useUIStore.getState().language, key, { detail: payload.detail ?? '' }),
            }
          : payload
      )
    })

    // Poll the backend health endpoint so the renderer-side readiness signal
    // stays accurate for the browser backend.
    const stopHealthPolling = useConnectionStore.getState().startBackendHealthPolling()

    return () => {
      unsubNotify()
      stopHealthPolling()
      wsManager.disconnect()
    }
  }, [])

  useEffect(() => {
    let lastRefresh = 0
    const handleFocusOrVisible = () => {
      const now = Date.now()
      if (now - lastRefresh < 2000) return
      lastRefresh = now

      wsManager.connect()
      useChatStore.getState().loadSessions()
      useAgentStore.getState().fetchLiveAgents()

      // An open transcript resumes over the WebSocket; only a session whose
      // snapshot failed to load needs another attempt.
      const activeSessionId = useChatStore.getState().activeSessionId
      if (activeSessionId) {
        void useTranscriptStore.getState().open(activeSessionId)
      }
    }

    const onVisible = () => {
      if (document.visibilityState === 'visible') {
        handleFocusOrVisible()
      }
    }

    window.addEventListener('focus', handleFocusOrVisible)
    document.addEventListener('visibilitychange', onVisible)

    return () => {
      window.removeEventListener('focus', handleFocusOrVisible)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [])

  // Auto-retry data loads when the backend transitions to running. We track
  // the previous value with a ref so we only fire on the false→true edge —
  // the initial mount (handled by SessionTree / ChatPage effects, which are
  // also dedup'd inside the stores) does not need a second trigger.
  const backendRunning = useConnectionStore((s) => s.backendStatus.running)
  const prevBackendRunningRef = useRef(false)
  useEffect(() => {
    const wasRunning = prevBackendRunningRef.current
    prevBackendRunningRef.current = backendRunning
    if (!backendRunning || wasRunning) return
    useChatStore.getState().loadSessions()
    useAgentStore.getState().fetchLiveAgents()
    useAgentStore.getState().fetchTeams()
  }, [backendRunning])

  // Reconnect the WebSocket when the health probe confirms the backend is
  // ready (false→true edge). connect() is idempotent — it returns early when
  // a socket is already OPEN or CONNECTING — so calling it repeatedly is safe.
  const backendReady = useConnectionStore((s) => s.backendReady)
  const prevBackendReadyRef = useRef(false)
  useEffect(() => {
    const wasReady = prevBackendReadyRef.current
    prevBackendReadyRef.current = backendReady
    if (!backendReady || wasReady) return
    wsManager.connect()
  }, [backendReady])

  return (
    <TooltipProvider>
      <Toaster
        theme={theme}
        position="top-center"
        toastOptions={{
          className:
            'text-sm font-medium bg-card border border-border text-foreground rounded-lg shadow-lg',
        }}
      />
      <div className="flex h-full w-full bg-background overflow-hidden relative">
        {sidebarCollapsed && (
          <button
            type="button"
            onClick={toggleCollapse}
            className="absolute left-3 top-3 z-[100] flex h-9 w-9 items-center justify-center rounded-xl border border-border/60 bg-card/85 text-muted-foreground shadow-lg backdrop-blur-md transition-all duration-150 hover:border-primary/40 hover:bg-card hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            title={t('sidebar.expand')}
            aria-label={t('sidebar.expand')}
          >
            <PanelRightOpen className="h-4 w-4" aria-hidden="true" />
          </button>
        )}

        {mobileSettings && !sidebarCollapsed && (
          <button type="button" className="absolute inset-0 z-[105] bg-black/30"
            aria-label={t('sidebar.collapse')} onClick={() => setSidebarCollapsed(true)} />
        )}

        {/* Main layout: Sidebar (translucent, height 100vh) + Content Pane */}
        <div className="flex flex-1 min-h-0 overflow-hidden">
          {/* Sidebar shell; collapsed state is restored by explicit click. */}
          <div
            className={cn(
              'shrink-0 h-full border-r transition-all duration-300 ease-out relative',
              mobileSettings && !sidebarCollapsed && 'absolute inset-y-0 left-0 z-[110] shadow-xl',
              sidebarCollapsed
                ? 'w-0 border-transparent bg-transparent'
                : 'w-[220px] border-border/40 bg-sidebar backdrop-blur-md overflow-hidden'
            )}
          >
            <Sidebar
              narrow={sidebarCollapsed}
              onToggleCollapse={toggleCollapse}
            />
          </div>

          {/* Main content pane */}
          <main className="flex flex-1 flex-col min-h-0 min-w-0 overflow-hidden h-full bg-background relative">
            {/* Connection status bar — 4pt HIG progress indicator */}
            <ConnectionStatusBar />
            {/* Team leaders without a configured model run on the default */}
            <LeaderModelBanner />

            {/* Routes */}
            <div className="flex-1 min-h-0 overflow-hidden">
              <RouteErrorBoundary>
                <Suspense fallback={<RouteFallback />}>
                  <Routes>
                  <Route path="/" element={<Navigate to={getLastRoute()} replace />} />
                  <Route path="/new-chat" element={<Navigate to="/chat" replace />} />
                  <Route path="/assistant" element={<AssistantPage />} />
                  <Route path="/chat/:sessionId?" element={<ChatPage />} />
                  <Route path="/agents/:id" element={<AgentDetailPage />} />
                  <Route path="/cron" element={<CronPage />} />
                  <Route path="/errands" element={<ErrandsPage />} />
                  <Route path="/previews" element={<PreviewsPage />} />
                  <Route
                    path="/stats"
                    element={
                      <div className="h-full w-full overflow-y-auto bg-background">
                        <div className="flex justify-center p-6 md:p-8">
                          <div className="w-full max-w-5xl space-y-6">
                            <StatsTab />
                          </div>
                        </div>
                      </div>
                    }
                  />
                  <Route path="/settings" element={<SettingsLayout />}>
                    <Route index element={<Navigate to="general" replace />} />
                    <Route path="storage" element={<StorageTab />} />
                    <Route path="general" element={<GeneralTab />} />
                    <Route path="connection" element={<ConnectionTab />} />
                    {/* Projects are managed in the sidebar, where they are used. */}
                    <Route path="projects" element={<Navigate to="/chat" replace />} />
                    <Route path="models" element={<ModelsTab />} />
                    <Route path="memory" element={<MemoryTab />} />
                    <Route path="safety" element={<SafetyTab />} />
                    <Route path="harnesses" element={<HarnessesTab />} />
                    <Route path="agents" element={<AgentsTab />} />
                    <Route path="capabilities" element={<CapabilitiesTab />} />
                    <Route path="channels" element={<ChannelsTab />} />
                    <Route path="qqbot" element={<Navigate to="../channels" replace />} />
                    <Route path="stats" element={<StatsTab />} />
                  </Route>
                  <Route path="*" element={<Navigate to="/" replace />} />
                  </Routes>
                </Suspense>
              </RouteErrorBoundary>
            </div>
          </main>
        </div>
      </div>
    </TooltipProvider>
  )
}

export default function AppWithRouter() {
  return (
    <HashRouter>
      <App />
    </HashRouter>
  )
}
