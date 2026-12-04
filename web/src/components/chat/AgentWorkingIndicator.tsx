import { memo } from 'react'
import { Cpu } from 'lucide-react'
import { cn, getModelColorVar, getProviderColorVar } from '@/lib/utils'

export interface AgentWorkingIndicatorProps {
  /** Display name of the active agent (e.g. "Assistant", "Engineering Team"). */
  agentName?: string
  /** Provider ID/name to display, with the same pending semantics as `modelName`. */
  providerName?: string | undefined
  /**
   * Model name to display, when known.
   *
   * Special value `""` (empty string) means "the agent is processing but
   * the router hasn't classified the prompt yet" — paired with the same
   * sentinel on `taskLevel` and `providerName`. In that case a pulsing "…" placeholder is
   * rendered so the chip is always present while working, and the real
   * value transitions in (in lockstep with the level) once the WebSocket
   * `state` push arrives.
   *
   * `undefined` means the agent is NOT processing — the chip is hidden.
   */
  modelName?: string | undefined
  /**
   * Task classification label (`general` | `engineering` | `research`).
   *
   * Special value `""` (empty string) means "the agent is processing but
   * the router hasn't classified the prompt yet, and there's no
   * `last_level` to fall back on." In that case a pulsing "…" placeholder
   * is rendered so the chip is always present while working, and the real
   * value transitions in once the WebSocket `state` push arrives.
   *
   * `undefined` means the agent is NOT processing — the chip is hidden.
   */
  taskLevel?: string | undefined
  /** True while the team is mid-delegation — shows a different label. */
  delegating?: boolean
  /**
   * The composer owns the engine controls (provider + model), so hide those
   * two badges here when this is true. The task type always stays visible in
   * the stream: it describes the work being done, not the engine doing it.
   */
  hideModelInfo?: boolean
  /** Layout density — design mode uses tighter spacing. */
  compact?: boolean
}

/**
 * Bottom-of-stream working indicator.
 *
 * Renders a soft, full-width pill with a "breathing" pulse animation while
 * the agent is processing. Visually distinct from the input box (which is
 * disabled during work) and from the in-stream LoadingIndicator / worked
 * group, so the user always knows *something* is happening at the bottom
 * of the conversation.
 *
 * Visual recipe:
 *  - Avatar matches the assistant message avatar (Sparkles)
 *  - Label: "Working…" or "Delegating…" with three pulsing dots
 *  - Right side: the task type chip, plus provider/model unless the composer
 *    owns them (placeholders appear until the route is known)
 *  - Whole pill is wrapped in a breathing scale/opacity animation
 *    (see `.agent-working-breathing` in index.css) that softly
 *    expands and contracts on a 2.4s cycle.
 *
 * Render this at the bottom of the message stream when
 * `isAgentProcessing || streaming || delegating` is true.
 */
function AgentWorkingIndicatorInner({
  providerName,
  modelName,
  taskLevel,
  compact = false,
  hideModelInfo = false,
}: AgentWorkingIndicatorProps) {
  // Route values are intentionally string-or-undefined:
  //   - undefined  → not processing, no chip
  //   - ""         → processing but router hasn't classified yet
  //   - a known task type / provider / model
  const taskTypeIsPending = taskLevel !== undefined && taskLevel === ''
  const providerNameIsPending = providerName !== undefined && providerName === ''
  const modelNameIsPending = modelName !== undefined && modelName === ''
  const modelColorVar = providerName ? getProviderColorVar(providerName) : getModelColorVar(modelName)
  const showModelInfo = !hideModelInfo
  const showRoute =
    taskLevel !== undefined ||
    (showModelInfo && (providerName !== undefined || modelName !== undefined))

  return (
    <div
      className={cn(
        'agent-working-breathing flex items-center gap-3 select-none',
        compact ? 'py-1.5' : 'py-2',
      )}
    >
      {/* Breathing light */}
      <span className="relative flex h-2.5 w-2.5 mx-1.5 shrink-0 items-center justify-center">
        <span className="animate-led-breathing absolute h-2 w-2 rounded-full bg-signal" />
      </span>

      {showRoute && (
        <div className="flex items-center gap-1.5 shrink-0">
          {taskTypeIsPending ? (
            <div className="h-[22px] w-[72px] bg-foreground/5 border border-border/40 rounded-md animate-pulse shrink-0" />
          ) : taskLevel ? (
            <span className="text-[10px] font-semibold px-1.5 py-0.5 rounded-md font-mono whitespace-nowrap border text-foreground/80 bg-signal/10 border-signal/20">
              {taskLevel}
            </span>
          ) : null}
          {showModelInfo &&
            (providerNameIsPending ? (
              <div className="h-[22px] w-[80px] bg-foreground/5 border border-border/40 rounded-md animate-pulse shrink-0" />
            ) : providerName ? (
              <span
                className="flex items-center gap-1 text-[10px] font-semibold px-1.5 py-0.5 rounded-md font-mono whitespace-nowrap border max-w-[140px] truncate"
                style={{
                  backgroundColor: `color-mix(in srgb, ${modelColorVar} 15%, transparent)`,
                  color: `var(--foreground)`,
                  borderColor: `color-mix(in srgb, ${modelColorVar} 30%, transparent)`,
                }}
                title={providerName}
              >
                <Cpu
                  className="h-2.5 w-2.5 shrink-0"
                  style={{ color: `color-mix(in srgb, ${modelColorVar} 80%, var(--foreground))` }}
                />
                <span className="truncate opacity-90">{providerName}</span>
              </span>
            ) : null)}
          {showModelInfo &&
            (modelNameIsPending ? (
              <div className="h-[22px] w-[80px] bg-foreground/5 border border-border/40 rounded-md animate-pulse shrink-0" />
            ) : modelName ? (
              <span
                className="text-[10px] font-semibold px-1.5 py-0.5 rounded-md font-mono whitespace-nowrap border max-w-[220px] truncate"
                style={{
                  backgroundColor: `color-mix(in srgb, ${modelColorVar} 15%, transparent)`,
                  color: `var(--foreground)`,
                  borderColor: `color-mix(in srgb, ${modelColorVar} 30%, transparent)`,
                }}
                title={modelName}
              >
                {modelName}
              </span>
            ) : null)}
        </div>
      )}
    </div>
  )
}

/**
 * Memoized: the only props that change during a single in-flight task are
 * `providerName` / `modelName` / `taskLevel` (via the request-scoped route state); other props
 * are stable for the lifetime of the working state. Wrapping in memo
 * keeps the bottom-of-stream indicator from re-rendering on every
 * chat_chunk.
 */
export const AgentWorkingIndicator = memo(AgentWorkingIndicatorInner)
