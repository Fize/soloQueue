import { useRef } from 'react'
import { useTranslation } from '@/lib/i18n'
import { useAgentStream } from '@/hooks/useAgentStream'
import { useDelegationIdentity } from '@/hooks/useDelegationIdentity'
import { AgentStreamView } from '@/components/AgentStreamView'
import { MarkdownPreview } from '@/components/ui/markdown-preview'
import { DelegationHistory } from '@/components/observability/DelegationHistory'
import { cn } from '@/lib/utils'

/**
 * The live stream of one delegation, or its recorded history once the stream
 * is gone, or its bare result when neither exists. Owns its scroll container.
 */
export function DelegationStreamPane({
  sessionId,
  requestId,
  callId,
  dispatchId,
  agentInstanceId,
  running,
  result,
  error,
  className,
}: {
  sessionId?: string | null
  requestId?: string
  callId: string
  dispatchId?: string
  agentInstanceId?: string
  running: boolean
  result?: string
  error?: string
  className?: string
}) {
  const { t } = useTranslation()
  const scrollRef = useRef<HTMLDivElement>(null)
  const identity = useDelegationIdentity({ sessionId, requestId, callId, dispatchId, agentInstanceId })
  const agentStream = useAgentStream(identity.instanceId, requestId, identity.dispatchId ?? undefined)

  return (
    <div ref={scrollRef} className={cn('min-h-0 min-w-0 overflow-y-auto', className)}>
      {agentStream ? (
        <AgentStreamView
          state={agentStream}
          scrollContainerRef={scrollRef}
          conversationStyle
          identity={`${sessionId}:${identity.dispatchId || callId}`}
        />
      ) : sessionId && (identity.dispatchId || requestId) ? (
        <DelegationHistory
          sessionId={sessionId}
          requestId={requestId}
          dispatchId={identity.dispatchId}
          toolCallId={callId}
          result={result}
          error={error}
          scrollRef={scrollRef}
        />
      ) : (
        <div className="space-y-3 text-xs">
          {result && <MarkdownPreview content={result} />}
          {error && <pre role="alert" className="whitespace-pre-wrap break-words text-destructive">{error}</pre>}
          {!result && !error && (
            <p className="text-muted-foreground">{running ? t('observability.running') : t('observability.unrecorded')}</p>
          )}
        </div>
      )}
    </div>
  )
}
