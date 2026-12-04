import { useState } from 'react'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import type { LLMModel, LLMProvider, ModelRoutesConfig } from '@/types'
import { declaredEfforts, ModelRoutesEditor, resolveRouteModel } from './ModelRoutesEditor'

vi.mock('@/lib/i18n', () => ({ useTranslation: () => ({ t: (key: string) => key }) }))

const providers: LLMProvider[] = [
  { id: 'p', name: 'P', enabled: true },
  { id: 'q', name: 'Q', enabled: true },
  { id: 'dead', name: 'Dead', enabled: false },
] as LLMProvider[]

function model(id: string, providerId: string, efforts: string[], enabled = true): LLMModel {
  return { id, providerId, name: id.toUpperCase(), enabled, thinking: { reasoningEfforts: efforts } } as LLMModel
}

const models: LLMModel[] = [
  model('dead-model', 'dead', ['low']),
  model('big', 'p', ['high', 'off', 'low']), // declared out of order on purpose
  model('small', 'p', []),
  model('other', 'q', ['medium', 'high']),
  model('disabled', 'p', ['low'], false),
]

describe('declaredEfforts', () => {
  it('lists the declared efforts in render order and nothing for a model that never thinks', () => {
    expect(declaredEfforts(models[1])).toEqual(['off', 'low', 'high'])
    expect(declaredEfforts(models[2])).toEqual([])
    expect(declaredEfforts(undefined)).toEqual([])
  })
})

describe('resolveRouteModel', () => {
  it('mirrors the backend: the chosen model, else the first enabled model of the first enabled provider', () => {
    expect(resolveRouteModel(providers, models, 'q:other')?.id).toBe('other')
    expect(resolveRouteModel(providers, models, '')?.id).toBe('big')
    expect(resolveRouteModel(providers, models, 'p:disabled')?.id).toBe('big')
    expect(resolveRouteModel(providers, models, 'dead:dead-model')?.id).toBe('big')
    expect(resolveRouteModel(providers, models, 'nonsense')?.id).toBe('big')
    expect(resolveRouteModel([], [], '')).toBeUndefined()
  })
})

function Harness({ initial, onChange }: { initial: ModelRoutesConfig; onChange?: (v: ModelRoutesConfig) => void }) {
  const [value, setValue] = useState(initial)
  return (
    <ModelRoutesEditor
      providers={providers}
      models={models}
      value={value}
      onChange={(next) => {
        setValue(next)
        onChange?.(next)
      }}
    />
  )
}

const NAMES = {
  'role-select-default': 'config.modelRouteDefault',
  'role-effort-default': 'config.modelRouteDefault: config.modelRouteEffort',
  'role-select-background': 'config.modelRouteBackground',
  'role-effort-background': 'config.modelRouteBackground: config.modelRouteEffort',
} as const

/** The trigger of one of the four fields: models open the shared panel, efforts are selects. */
function triggerOf(id: keyof typeof NAMES): HTMLElement {
  const role = id.startsWith('role-select-') ? 'button' : 'combobox'
  return screen.getByRole(role, { name: NAMES[id] })
}

/** Opens a model field, narrows it with the search box and picks the matching row. */
async function chooseModel(user: ReturnType<typeof userEvent.setup>, id: keyof typeof NAMES, search: string, option: RegExp) {
  await user.click(triggerOf(id))
  await user.type(await screen.findByRole('combobox', { name: 'chat.modelSelectorSearch' }), search)
  await user.click(screen.getByRole('option', { name: option }))
}

async function choose(user: ReturnType<typeof userEvent.setup>, id: keyof typeof NAMES, option: string) {
  await user.click(triggerOf(id))
  await user.click(await screen.findByRole('option', { name: option }))
}

describe('ModelRoutesEditor', () => {
  it('offers only the efforts the default model declares, in order, and applies the choice', async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    render(<Harness initial={{ default: 'p:big' }} onChange={onChange} />)

    await user.click(triggerOf('role-effort-default'))
    const options = (await screen.findAllByRole('option')).map((o) => o.textContent)
    expect(options).toEqual(['config.modelRouteEffortAuto', 'config.modelRouteEffortOff', 'low', 'high'])
    await user.click(screen.getByRole('option', { name: 'high' }))
    expect(onChange).toHaveBeenLastCalledWith({ default: 'p:big', defaultEffort: 'high' })
  })

  it('disables the effort for a model that never thinks and explains why', () => {
    render(<Harness initial={{ default: 'p:small' }} />)
    expect(triggerOf('role-effort-default')).toBeDisabled()
    expect(screen.getAllByText('config.modelRouteEffortUnsupported').length).toBeGreaterThan(0)
  })

  it('drops an effort the newly chosen default model does not declare', async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    render(<Harness initial={{ default: 'p:big', defaultEffort: 'low' }} onChange={onChange} />)

    await chooseModel(user, 'role-select-default', 'other', /OTHER/)
    expect(onChange).toHaveBeenLastCalledWith(expect.objectContaining({ default: 'q:other', defaultEffort: '' }))
  })

  it('keeps an effort the newly chosen default model also declares', async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    render(<Harness initial={{ default: 'q:other', defaultEffort: 'high' }} onChange={onChange} />)

    await chooseModel(user, 'role-select-default', 'big', /BIG/)
    expect(onChange).toHaveBeenLastCalledWith(expect.objectContaining({ default: 'p:big', defaultEffort: 'high' }))
  })

  it('lets the background model be the default model or a different one', async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    render(<Harness initial={{ default: 'p:big' }} onChange={onChange} />)

    // "Same as the default" follows the default model's efforts, minus "off", which is the unset choice.
    await user.click(triggerOf('role-effort-background'))
    expect((await screen.findAllByRole('option')).map((o) => o.textContent)).toEqual(['config.modelRouteBackgroundEffortOff', 'low', 'high'])
    await user.click(screen.getByRole('option', { name: 'low' }))
    expect(onChange).toHaveBeenLastCalledWith({ default: 'p:big', backgroundEffort: 'low' })

    // Choosing a model that cannot think clears the effort and disables the control.
    await chooseModel(user, 'role-select-background', 'small', /SMALL/)
    expect(onChange).toHaveBeenLastCalledWith(expect.objectContaining({ background: 'p:small', backgroundEffort: '' }))
    expect(triggerOf('role-effort-background')).toBeDisabled()
  })

  it('keeps the default and background routes independent', async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    render(<Harness initial={{ default: 'p:big', defaultEffort: 'high', background: 'q:other', backgroundEffort: 'medium' }} onChange={onChange} />)

    await choose(user, 'role-effort-default', 'low')
    expect(onChange).toHaveBeenLastCalledWith({ default: 'p:big', defaultEffort: 'low', background: 'q:other', backgroundEffort: 'medium' })
  })

  it('has no auto choice: an unset default shows the model the backend falls back to', async () => {
    const user = userEvent.setup()
    render(<Harness initial={{ default: '' }} />)
    expect(triggerOf('role-select-default')).toHaveTextContent('BIG')

    await user.click(triggerOf('role-select-default'))
    expect(await screen.findByRole('option', { name: /BIG/ })).toHaveAttribute('aria-selected', 'true')
    expect(screen.queryByRole('option', { name: /auto/i })).not.toBeInTheDocument()
    // Providers are separate tabs; a disabled provider is not offered.
    expect(screen.getAllByRole('tab').map((tab) => tab.textContent)).toEqual(['P2', 'Q1'])
  })

  it('keeps "same as default" as the first background choice', async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    render(<Harness initial={{ default: 'p:big', background: 'q:other' }} onChange={onChange} />)
    expect(triggerOf('role-select-background')).toHaveTextContent('OTHER')

    await user.click(triggerOf('role-select-background'))
    const options = await screen.findAllByRole('option')
    expect(options[0]).toHaveTextContent('config.modelRouteBackgroundSame')
    await user.click(options[0])
    expect(onChange).toHaveBeenLastCalledWith(expect.objectContaining({ background: '' }))
    // Choosing closes the panel.
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('shows a stored "off" background effort as the single off choice', () => {
    render(<Harness initial={{ default: 'p:big', backgroundEffort: 'off' }} />)
    expect(triggerOf('role-effort-background')).toHaveTextContent('config.modelRouteBackgroundEffortOff')
  })
})
