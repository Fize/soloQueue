import { describe, expect, it, vi } from 'vitest'
import { useState } from 'react'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { LLMModel, LLMProvider } from '@/types'
import { AgentModelField, type AgentModelValue } from './AgentModelField'

const providers = [{ id: 'deepseek', name: 'DeepSeek', enabled: true }] as LLMProvider[]
const models = [
  { id: 'flash', providerId: 'deepseek', name: 'Flash', enabled: true, thinking: { reasoningEfforts: [] } },
  { id: 'pro', providerId: 'deepseek', name: 'Pro', enabled: true, thinking: { reasoningEfforts: ['off', 'low', 'high'] } },
] as unknown as LLMModel[]

function Harness({ isLeader, initial, showRequired, onChange }: {
  isLeader: boolean
  initial: AgentModelValue
  showRequired?: boolean
  onChange?: (value: AgentModelValue) => void
}) {
  const [value, setValue] = useState(initial)
  return (
    <AgentModelField
      providers={providers}
      models={models}
      isLeader={isLeader}
      value={value}
      showRequired={showRequired}
      onChange={(next) => {
        setValue(next)
        onChange?.(next)
      }}
    />
  )
}

describe('AgentModelField', () => {
  it('lets a member inherit its leader, with no effort of its own', () => {
    render(<Harness isLeader={false} initial={{ model: '', effort: '' }} />)
    expect(screen.getByRole('button', { name: 'Model' })).toHaveTextContent("Inherit the leader's model")
    const effort = screen.getByRole('combobox', { name: /Thinking effort/ })
    expect(effort).toHaveTextContent("Leader's effort")
    expect(effort).toBeDisabled()
  })

  it('flags a leader without a model once saving was attempted', () => {
    render(<Harness isLeader initial={{ model: '', effort: '' }} showRequired />)
    expect(screen.getByText('A team leader must have a model.')).toBeInTheDocument()
    expect(screen.queryByText("Inherit the leader's model")).not.toBeInTheDocument()
  })

  it('keeps an effort the new model declares and drops one it does not', async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    render(<Harness isLeader initial={{ model: 'deepseek:pro', effort: 'high' }} onChange={onChange} />)
    expect(screen.getByRole('combobox', { name: /Thinking effort/ })).toHaveTextContent('high')

    await user.click(screen.getByRole('button', { name: 'Model' }))
    await user.click(await screen.findByRole('option', { name: /Flash/ }))
    expect(onChange).toHaveBeenLastCalledWith({ model: 'deepseek:flash', effort: '' })

    await user.click(screen.getByRole('button', { name: 'Model' }))
    await user.click(await screen.findByRole('option', { name: /Pro/ }))
    expect(onChange).toHaveBeenLastCalledWith({ model: 'deepseek:pro', effort: '' })
  })

  it('switching a member back to inherit clears its effort', async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    render(<Harness isLeader={false} initial={{ model: 'deepseek:pro', effort: 'low' }} onChange={onChange} />)
    await user.click(screen.getByRole('button', { name: 'Model' }))
    await user.click(await screen.findByRole('option', { name: "Inherit the leader's model" }))
    expect(onChange).toHaveBeenLastCalledWith({ model: '', effort: '' })
  })

  it('reports a configured model that is no longer enabled', () => {
    render(<Harness isLeader initial={{ model: 'deepseek:gone', effort: '' }} />)
    expect(screen.getByText('deepseek:gone is disabled or removed; pick another model.')).toBeInTheDocument()
  })
})
