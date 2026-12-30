import { describe, expect, it, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ModelPicker } from './ModelPicker'
import type { SessionModelState } from '@/types/chat'

const toastError = vi.fn()
vi.mock('sonner', () => ({ toast: { error: (...args: unknown[]) => toastError(...args), success: vi.fn(), info: vi.fn() } }))

vi.mock('@/lib/api', () => ({
  listModels: vi.fn(async () => [
    {
      id: 'flash',
      providerId: 'deepseek',
      name: 'Flash',
      contextWindow: 1048576,
      enabled: true,
      generation: {},
      thinking: { reasoningEfforts: [] },
      vision: false,
    },
    {
      id: 'pro',
      providerId: 'deepseek',
      name: 'Pro',
      contextWindow: 1048576,
      enabled: true,
      generation: {},
      thinking: { reasoningEfforts: ['low', 'medium', 'high', 'xhigh', 'max'] },
      vision: true,
    },
    {
      id: 'solo',
      providerId: 'deepseek',
      name: 'Solo',
      contextWindow: 128000,
      enabled: true,
      generation: {},
      thinking: { reasoningEfforts: ['high'] },
    },
    {
      id: 'off',
      providerId: 'deepseek',
      name: 'Disabled',
      contextWindow: 0,
      enabled: false,
      generation: {},
      thinking: { reasoningEfforts: [] },
    },
    {
      id: 'k2',
      providerId: 'moonshot',
      name: 'Kimi K2',
      contextWindow: 256000,
      enabled: true,
      generation: {},
      thinking: { reasoningEfforts: [] },
    },
  ]),
  getModelRoutes: vi.fn(async () => ({ default: 'deepseek:pro' })),
  listProviders: vi.fn(async () => [
    { id: 'deepseek', name: 'DeepSeek', enabled: true },
    { id: 'moonshot', name: 'Moonshot', enabled: true },
  ]),
}))

const autoState: SessionModelState = {
  selection: null,
  effective: { provider_id: 'deepseek', model_id: 'flash', name: 'Flash' },
  source: 'default',
}

const proState: SessionModelState = {
  selection: {
    provider_id: 'deepseek',
    model_id: 'pro',
    reasoning_effort: 'high',
    reasoning_efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
  },
  effective: {
    provider_id: 'deepseek',
    model_id: 'pro',
    name: 'Pro',
    reasoning_effort: 'high',
    reasoning_efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
  },
  source: 'user',
}

const soloState: SessionModelState = {
  selection: {
    provider_id: 'deepseek',
    model_id: 'solo',
    reasoning_efforts: ['high'],
  },
  effective: {
    provider_id: 'deepseek',
    model_id: 'solo',
    name: 'Solo',
    reasoning_efforts: ['high'],
  },
  source: 'user',
}

const proWithoutEffort: SessionModelState = {
  selection: {
    provider_id: 'deepseek',
    model_id: 'pro',
    reasoning_efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
  },
  effective: {
    provider_id: 'deepseek',
    model_id: 'pro',
    name: 'Pro',
    reasoning_efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
  },
  source: 'user',
}

const offState: SessionModelState = {
  selection: {
    provider_id: 'deepseek',
    model_id: 'pro',
    reasoning_effort: 'off',
    reasoning_efforts: ['off', 'low', 'medium', 'high', 'xhigh', 'max'],
  },
  effective: {
    provider_id: 'deepseek',
    model_id: 'pro',
    name: 'Pro',
    reasoning_effort: 'off',
    reasoning_efforts: ['off', 'low', 'medium', 'high', 'xhigh', 'max'],
  },
  source: 'user',
}

function renderPicker(state: SessionModelState, onSelect = vi.fn(async () => true)) {
  render(<ModelPicker state={state} onSelect={onSelect} />)
  return { onSelect, trigger: screen.getByRole('button', { name: 'Model' }) }
}

describe('ModelPicker', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('shows the default model and its provider when the session has not chosen one', async () => {
    const { trigger } = renderPicker(autoState)
    expect(trigger).toHaveTextContent('Flash')
    // No effort chosen, so no suffix separator.
    expect(trigger.textContent).not.toContain('·')
    await waitFor(() => expect(trigger).toHaveTextContent('DeepSeek'))
  })

  it('names the configured default for a chat that does not exist yet', async () => {
    const user = userEvent.setup()
    const { trigger } = renderPicker({ selection: null, effective: null, source: 'default' })

    await waitFor(() => expect(trigger).toHaveTextContent('Pro'))
    expect(trigger).toHaveTextContent('DeepSeek')
    await user.click(trigger)
    expect(await screen.findByRole('option', { name: /Pro/ })).toHaveAttribute('aria-selected', 'true')
  })

  it('offers no auto row and checks the running default model', async () => {
    const user = userEvent.setup()
    const { trigger } = renderPicker(autoState)

    await user.click(trigger)
    await screen.findByRole('option', { name: /Flash/ })
    expect(screen.queryByRole('option', { name: /auto/i })).not.toBeInTheDocument()
    expect(screen.getByRole('option', { name: /Flash/ })).toHaveAttribute('aria-selected', 'true')
  })

  it('lists one provider at a time and switches providers with the arrow keys', async () => {
    const user = userEvent.setup()
    const { onSelect, trigger } = renderPicker(autoState)

    await user.click(trigger)
    const tabs = await screen.findAllByRole('tab')
    expect(tabs.map((tab) => tab.textContent)).toEqual(['DeepSeek3', 'Moonshot1'])
    expect(screen.queryByRole('option', { name: /Kimi K2/ })).not.toBeInTheDocument()

    await user.keyboard('{ArrowRight}')
    expect(screen.getByRole('tab', { name: /Moonshot/ })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getAllByRole('option').map((o) => o.textContent)).toEqual([expect.stringContaining('Kimi K2')])

    await user.keyboard('{Enter}')
    expect(onSelect).toHaveBeenCalledWith({ provider_id: 'moonshot', model_id: 'k2', reasoning_effort: '' })
  })

  it('searches every provider and labels each match with its provider', async () => {
    const user = userEvent.setup()
    const { onSelect, trigger } = renderPicker(autoState)

    await user.click(trigger)
    const search = await screen.findByRole('combobox', { name: 'Search models' })
    await waitFor(() => expect(search).toHaveFocus())

    await user.keyboard('moonshot')
    expect(screen.queryByRole('tab')).not.toBeInTheDocument()
    const [match] = screen.getAllByRole('option')
    expect(match).toHaveTextContent('Moonshot')
    expect(match).toHaveTextContent('Kimi K2')

    await user.clear(search)
    await user.keyboard('zzz')
    expect(screen.getByText('No models match "zzz"')).toBeInTheDocument()

    // Escape clears the search first, then closes.
    await user.keyboard('{Escape}')
    expect(search).toHaveValue('')
    expect(onSelect).not.toHaveBeenCalled()
  })

  it('renders the efforts the model declares, in declaration order', async () => {
    const user = userEvent.setup()
    const { trigger } = renderPicker(proState)
    expect(trigger).toHaveTextContent('Pro')
    expect(trigger).toHaveTextContent('High')

    await user.click(trigger)
    const group = await screen.findByRole('radiogroup')
    const labels = within(group)
      .getAllByRole('radio')
      .map((radio) => radio.textContent)
    expect(labels).toEqual(['Low', 'Medium', 'High', 'XHigh', 'Max'])
    // A model that does not declare off always thinks.
    expect(labels).not.toContain('Off')
    expect(within(group).getByRole('radio', { name: 'High' })).toHaveAttribute('aria-checked', 'true')
  })

  it('offers off for a model that declares it and disables thinking', async () => {
    const user = userEvent.setup()
    const { onSelect, trigger } = renderPicker(offState)
    expect(trigger).toHaveTextContent('Off')

    await user.click(trigger)
    const group = await screen.findByRole('radiogroup')
    expect(within(group).getAllByRole('radio').map((radio) => radio.textContent)).toEqual([
      'Off',
      'Low',
      'Medium',
      'High',
      'XHigh',
      'Max',
    ])
    expect(within(group).getByRole('radio', { name: 'Off' })).toHaveAttribute('aria-checked', 'true')

    await user.click(within(group).getByRole('radio', { name: 'High' }))
    await waitFor(() =>
      expect(onSelect).toHaveBeenCalledWith({
        provider_id: 'deepseek',
        model_id: 'pro',
        reasoning_effort: 'high',
      })
    )
  })

  it('renders no effort section until an effort is selected', async () => {
    const user = userEvent.setup()
    const { trigger } = renderPicker(proWithoutEffort)

    await user.click(trigger)
    const group = await screen.findByRole('radiogroup')
    const radios = within(group).getAllByRole('radio')
    expect(radios.map((radio) => radio.textContent)).toEqual(['Low', 'Medium', 'High', 'XHigh', 'Max'])
    expect(radios.every((radio) => radio.getAttribute('aria-checked') === 'false')).toBe(true)
  })

  it('hides the effort section when the session model declares fewer than two efforts', async () => {
    const user = userEvent.setup()
    const { trigger } = renderPicker(soloState)

    await user.click(trigger)
    await screen.findByRole('option', { name: /Solo/ })

    expect(screen.queryByRole('radiogroup')).not.toBeInTheDocument()
    expect(screen.queryByRole('separator')).not.toBeInTheDocument()
  })

  it('hides the effort section for a session model without thinking', async () => {
    const user = userEvent.setup()
    const { trigger } = renderPicker(autoState)

    await user.click(trigger)
    await screen.findByRole('option', { name: /Flash/ })

    expect(screen.queryByRole('radiogroup')).not.toBeInTheDocument()
  })

  it('walks the list with the keyboard and commits the active model', async () => {
    const user = userEvent.setup()
    const { onSelect, trigger } = renderPicker(autoState)

    await user.click(trigger)
    await screen.findByRole('option', { name: /Flash/ })
    const search = screen.getByRole('combobox')
    await waitFor(() => expect(search).toHaveFocus())
    // Starts on the checked model.
    expect(search).toHaveAttribute('aria-activedescendant', 'model-option-0')

    await user.keyboard('{ArrowDown}')
    expect(search).toHaveAttribute('aria-activedescendant', 'model-option-1')

    await user.keyboard('{Enter}')
    expect(onSelect).toHaveBeenCalledWith({
      provider_id: 'deepseek',
      model_id: 'pro',
      reasoning_effort: '',
    })
    // Selecting never closes the panel.
    expect(screen.getByRole('dialog')).toBeInTheDocument()
  })

  it('supports Home/End and narrows the list as you type', async () => {
    const user = userEvent.setup()
    const { onSelect, trigger } = renderPicker(autoState)

    await user.click(trigger)
    await screen.findByRole('option', { name: /Flash/ })
    const search = screen.getByRole('combobox')
    await user.keyboard('{End}')
    expect(search).toHaveAttribute('aria-activedescendant', 'model-option-2')
    await user.keyboard('{Home}')
    expect(search).toHaveAttribute('aria-activedescendant', 'model-option-0')
    await user.keyboard('pr')
    expect(screen.getAllByRole('option').map((o) => o.textContent)).toEqual([expect.stringContaining('Pro')])
    await user.keyboard('{Enter}')
    expect(onSelect).toHaveBeenCalledWith({ provider_id: 'deepseek', model_id: 'pro', reasoning_effort: '' })
  })

  it('commits an effort for the session model without touching the model', async () => {
    const user = userEvent.setup()
    const { onSelect, trigger } = renderPicker(proWithoutEffort)

    await user.click(trigger)
    await user.click(within(await screen.findByRole('radiogroup')).getByRole('radio', { name: 'Max' }))

    await waitFor(() =>
      expect(onSelect).toHaveBeenCalledWith({
        provider_id: 'deepseek',
        model_id: 'pro',
        reasoning_effort: 'max',
      })
    )
  })

  it('keeps the panel open and reports a rejected save', async () => {
    const user = userEvent.setup()
    const onSelect = vi.fn(async () => false)
    const { trigger } = renderPicker(proState, onSelect)

    await user.click(trigger)
    await user.click(within(await screen.findByRole('radiogroup')).getByRole('radio', { name: 'Low' }))

    await waitFor(() => expect(toastError).toHaveBeenCalledWith('Could not change the model'))
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    expect(screen.getByText('Could not change the model')).toBeInTheDocument()
    // The trigger keeps the server value instead of the rejected one.
    expect(trigger).toHaveTextContent('High')
  })

  it('shows an empty state when no model is enabled', async () => {
    const user = userEvent.setup()
    const { listModels } = await import('@/lib/api')
    vi.mocked(listModels).mockResolvedValueOnce([])
    const { trigger } = renderPicker(autoState)

    await user.click(trigger)
    expect(await screen.findByText('No enabled models')).toBeInTheDocument()
  })

  it('applies an effort to the session model, not to the hovered row', async () => {
    const user = userEvent.setup()
    const { onSelect, trigger } = renderPicker(proState)

    await user.click(trigger)
    const solo = await screen.findByRole('option', { name: /Solo/ })
    await user.hover(solo)
    await user.click(within(await screen.findByRole('radiogroup')).getByRole('radio', { name: 'Low' }))

    await waitFor(() =>
      expect(onSelect).toHaveBeenCalledWith({
        provider_id: 'deepseek',
        model_id: 'pro',
        reasoning_effort: 'low',
      })
    )
  })

  it('closes when the pointer goes down outside the panel', async () => {
    const user = userEvent.setup()
    const { trigger } = renderPicker(proState)

    await user.click(trigger)
    await screen.findByRole('dialog')

    await user.click(document.body)

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
  })

  it('opens with ⌘⇧K and closes with Escape', async () => {
    const user = userEvent.setup()
    renderPicker(autoState)

    await user.keyboard('{Meta>}{Shift>}k{/Shift}{/Meta}')
    const search = await screen.findByRole('combobox')
    await waitFor(() => expect(search).toHaveFocus())

    await user.keyboard('{Escape}')
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Model' })).toHaveFocus()
  })

  it("shows a team leader's model and effort as the auto choice", async () => {
    const user = userEvent.setup()
    const { trigger } = renderPicker({
      selection: null,
      effective: {
        provider_id: 'deepseek',
        model_id: 'pro',
        name: 'Pro',
        reasoning_effort: 'xhigh',
        reasoning_efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
      },
      source: 'leader',
    })
    expect(trigger).toHaveTextContent('Pro')
    await waitFor(() => expect(trigger).toHaveTextContent('XHigh'))

    await user.click(trigger)
    expect(await screen.findByText("Auto: the team leader's model")).toBeInTheDocument()
    expect(screen.getByRole('option', { name: /Pro/ })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('radio', { name: 'XHigh' })).toHaveAttribute('aria-checked', 'true')
  })

  it('checks a draft leader against enabled models before showing a default', async () => {
    render(<ModelPicker unstarted onSelect={vi.fn()} state={{
      source: 'leader', selection: null, effective: { provider_id: 'deepseek', model_id: 'missing' },
    }} />)
    expect(await screen.findByText('Leader model unavailable')).toBeInTheDocument()
  })

  it('does not stand in the default model for an unavailable leader model', async () => {
    const user = userEvent.setup()
    const { trigger } = renderPicker({ selection: null, effective: null, source: 'leader_unavailable' })
    await waitFor(() => expect(trigger).toHaveTextContent('Leader model unavailable'))
    expect(trigger).not.toHaveTextContent('Pro')

    await user.click(trigger)
    await screen.findByRole('option', { name: /Flash/ })
    expect(screen.getByText(/The team leader's model is disabled or removed/)).toBeInTheDocument()
    expect(screen.queryByRole('option', { selected: true })).not.toBeInTheDocument()
  })
})
