import { SessionFilePanel } from '@/components/SessionFilePanel'
import { SessionPlanPanel } from '@/components/SessionPlanPanel'
import { SessionChangesPanel } from '@/components/SessionChangesPanel'
import { SessionPreviewPanel } from '@/components/SessionPreviewPanel'
import type { InspectorTab } from '@/stores/inspectorStateStore'
import { useTranslation } from '@/lib/i18n'
import { useState, type ReactNode } from 'react'
import { cn } from '@/lib/utils'

export function SessionInspectorPanel({
  activeSession,
  inspectorTab,
  panelWidth,
  projectPathFallback,
  selectedPlan,
  onSelectedPlanChange,
  agentsPanel,
}: {
  activeSession: any
  inspectorTab: InspectorTab
  panelWidth: number
  projectPathFallback?: string
  selectedPlan?: string
  onSelectedPlanChange?: (path: string) => void
  /** Content of the Agents tab, owned by the chat page. */
  agentsPanel?: ReactNode
}) {
  const { t } = useTranslation()
  // Sessions whose file panel shows the project checkout instead of the
  // errand worktree. Kept per session so switching chats keeps each choice.
  const [checkoutSessions, setCheckoutSessions] = useState<Record<string, boolean>>({})

  if (!activeSession) return null

  const defaultRoot: string = activeSession.project_path || projectPathFallback || ''
  const checkoutPath: string = activeSession.checkout_path || ''
  const canSwitch = Boolean(defaultRoot && checkoutPath && checkoutPath !== defaultRoot)
  const showCheckout = canSwitch && Boolean(checkoutSessions[activeSession.id])
  const filesRoot = showCheckout ? checkoutPath : defaultRoot
  const roots = [
    { key: 'worktree', label: t('chat.filesRootWorktree'), path: defaultRoot, active: !showCheckout },
    { key: 'checkout', label: t('chat.filesRootCheckout'), path: checkoutPath, active: showCheckout },
  ]

  return (
    <div className="h-full flex flex-col">
      {/* Panel Body */}
      <div className="flex-1 min-h-0 overflow-hidden">
        {inspectorTab === 'files' ? (
          filesRoot ? (
            <div className="flex h-full flex-col">
              {canSwitch && (
                <div
                  className="flex shrink-0 gap-1 border-b border-border px-3 py-1.5"
                  role="group"
                  aria-label={t('chat.filesRootLabel')}
                >
                  {roots.map((root) => (
                    <button
                      key={root.key}
                      type="button"
                      aria-pressed={root.active}
                      title={root.path}
                      onClick={() =>
                        setCheckoutSessions((prev) => ({
                          ...prev,
                          [activeSession.id]: root.key === 'checkout',
                        }))
                      }
                      className={cn(
                        'h-6 rounded-md border px-2 text-xs transition-colors',
                        root.active
                          ? 'border-primary bg-primary/10 text-primary'
                          : 'border-border text-muted-foreground hover:text-foreground'
                      )}
                    >
                      {root.label}
                    </button>
                  ))}
                </div>
              )}
              <div className="min-h-0 flex-1">
                <SessionFilePanel
                  key={`${activeSession.id}:${filesRoot}`}
                  sessionId={activeSession.id}
                  projectPath={filesRoot}
                  panelWidth={panelWidth}
                />
              </div>
            </div>
          ) : (
            <div className="flex h-full items-center justify-center text-xs text-muted-foreground">
              {t('chat.noProject')}
            </div>
          )
        ) : inspectorTab === 'plan' ? (
          <SessionPlanPanel
            key={activeSession.id}
            plans={activeSession.plans || []}
            selectedPlan={selectedPlan}
            onSelectedPlanChange={onSelectedPlanChange}
          />
        ) : inspectorTab === 'agents' ? (
          agentsPanel ?? null
        ) : inspectorTab === 'previews' ? (
          <SessionPreviewPanel key={activeSession.id} sessionId={activeSession.id} />
        ) : (
          <SessionChangesPanel sessionId={activeSession.id} />
        )}
      </div>
    </div>
  )
}
