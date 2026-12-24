import { Outlet, useLocation } from 'react-router-dom'
import { Settings } from 'lucide-react'
import { cn } from '@/lib/utils'
import { useRuntimeStore } from '@/stores/runtimeStore'
import { useTranslation } from '@/lib/i18n'

export function SettingsLayout() {
  const location = useLocation()
  const { t } = useTranslation()
  
  const tabLabels: Record<string, string> = {
    '/settings/general': t('sidebar.general'),
    '/settings/storage': t('storage.title'),
    '/settings/connection': t('connection.title'),
    '/settings/models': t('sidebar.models'),
    '/settings/memory': t('sidebar.memory'),
    '/settings/safety': t('sidebar.safety'),
    '/settings/harnesses': t('sidebar.harnesses'),
    '/settings/agents': t('sidebar.agents'),
    '/settings/capabilities': t('sidebar.capabilities'),
    '/settings/channels': t('sidebar.channels'),
  }

  const activeLabel = tabLabels[location.pathname] || t('sidebar.settings')
  const sidebarCollapsed = useRuntimeStore((s) => s.sidebarCollapsed)

  return (
    <div className="h-full w-full overflow-hidden flex flex-col bg-background">
      {/* macOS Style Preferences Header Bar */}
      <header className={cn(
        "flex h-12 items-center justify-between border-b border-border/30 px-4 sm:px-6 bg-card/20 shrink-0 select-none",
        sidebarCollapsed && "pl-16 sm:pl-[115px]"
      )}>
        <div className="flex items-center gap-2.5">
          <Settings className="h-4 w-4 text-muted-foreground" />
          <h1 className="text-xs font-bold text-foreground font-mono">{activeLabel}</h1>
        </div>
      </header>

      {/* Preferences Content Canvas */}
      <div className="flex-1 overflow-y-auto bg-background">
        <div className="flex justify-center p-3 sm:p-6 md:p-8">
          <div className="w-full max-w-4xl bg-card rounded-lg border border-border/40 p-4 sm:p-6 md:p-8 shadow-sm">
            <Outlet />
          </div>
        </div>
      </div>
    </div>
  )
}
export default SettingsLayout
