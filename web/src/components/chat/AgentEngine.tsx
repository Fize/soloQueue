import { useAgentStore } from '@/stores/agentStore'

/**
 * Names the local engine a delegated agent runs on. Known while the agent is
 * alive; the record of a finished one has no engine.
 */
export function AgentEngine({ instanceId }: { instanceId?: string }) {
  const engine = useAgentStore((state) =>
    instanceId ? state.agents?.agents.find((agent) => agent.instance_id === instanceId)?.engine : undefined)
  return engine ? <span className="ml-1.5 text-[10px] font-normal text-muted-foreground">{engine}</span> : null
}
