import { render } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { useAgentStore } from '@/stores/agentStore'
import type { AgentListResponse } from '@/types'
import { AgentEngine } from './AgentEngine'

describe('AgentEngine', () => {
  afterEach(() => useAgentStore.setState({ agents: null }))

  it('names the engine of a live agent and nothing for the others', () => {
    useAgentStore.setState({
      agents: { agents: [{ instance_id: 'a1', engine: 'Codex' }, { instance_id: 'a2' }] } as AgentListResponse,
    })
    expect(render(<AgentEngine instanceId="a1" />).container).toHaveTextContent('Codex')
    expect(render(<AgentEngine instanceId="a2" />).container).toBeEmptyDOMElement()
    expect(render(<AgentEngine instanceId="gone" />).container).toBeEmptyDOMElement()
    expect(render(<AgentEngine />).container).toBeEmptyDOMElement()
  })
})
