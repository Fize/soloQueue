import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ProfileTab } from './ProfileTab'

const mocks = vi.hoisted(() => ({
  getAgentProfile: vi.fn(),
  updateAgentProfile: vi.fn(),
  getQQBotsConfig: vi.fn(),
  getWeChatBotsConfig: vi.fn(),
  getTelegramBotsConfig: vi.fn(), getWecomBotsConfig: vi.fn(),
  listGlobalRules: vi.fn(),
  getGlobalRule: vi.fn(),
  saveGlobalRule: vi.fn(),
  deleteGlobalRule: vi.fn(),
  resetSoul: vi.fn(),
  resetStyle: vi.fn(),
  getUserProfile: vi.fn(),
  saveUserProfile: vi.fn(),
  draftUserProfile: vi.fn(),
  proposeUserProfilePatch: vi.fn(),
  undoUserProfile: vi.fn(),
  getPersonaState: vi.fn(),
  resetPersonaState: vi.fn(),
}))

vi.mock('@/lib/api', () => mocks)

vi.mock('@/lib/i18n', () => ({
  useTranslation: () => ({
    t: (key: string, vars?: Record<string, string | number>) => (vars ? `${key}:${JSON.stringify(vars)}` : key),
  }),
}))

vi.mock('@/components/ui/confirm-dialog', () => ({
  ConfirmDialog: ({
    open,
    onOpenChange,
    title,
    message,
    onConfirm,
    loading,
  }: {
    open: boolean
    onOpenChange: (open: boolean) => void
    title: string
    message: string
    onConfirm: () => void
    loading?: boolean
  }) =>
    open ? (
      <div role="dialog" aria-label={title}>
        <p>{message}</p>
        <button onClick={onConfirm} disabled={loading}>confirm rule deletion</button>
        <button onClick={() => onOpenChange(false)} disabled={loading}>cancel rule deletion</button>
      </div>
    ) : null,
}))

describe('ProfileTab custom rule deletion', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.getAgentProfile.mockResolvedValue({ soul: '', style: '', rules: '' })
    mocks.getUserProfile.mockResolvedValue({ content: '', hash: 'h', budget_bytes: 1536, fields: [], can_undo: false, ai_available: true })
    mocks.getQQBotsConfig.mockResolvedValue([])
    mocks.getWeChatBotsConfig.mockResolvedValue([])
    mocks.getTelegramBotsConfig.mockResolvedValue([])
    mocks.getWecomBotsConfig.mockResolvedValue([])
    mocks.listGlobalRules.mockResolvedValue([{ filename: 'custom.md', size: 42 }])
    mocks.getPersonaState.mockResolvedValue({ exists: false })
  })

  it('uses a custom confirmation, keeps cancel safe, and prevents duplicate deletion while pending', async () => {
    let resolveDelete!: () => void
    mocks.deleteGlobalRule.mockImplementation(
      () => new Promise<void>((resolve) => { resolveDelete = resolve }),
    )
    const nativeConfirm = vi.spyOn(window, 'confirm').mockImplementation(() => {
      throw new Error('native confirm must not be called')
    })
    render(<ProfileTab />)

    const deleteButton = await screen.findByRole('button', { name: 'profile.deleteRule' })
    fireEvent.click(deleteButton)
    expect(screen.getByRole('dialog', { name: 'profile.deleteRule' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'cancel rule deletion' }))
    expect(mocks.deleteGlobalRule).not.toHaveBeenCalled()

    fireEvent.click(deleteButton)
    const confirmButton = screen.getByRole('button', { name: 'confirm rule deletion' })
    fireEvent.click(confirmButton)

    await waitFor(() => expect(confirmButton).toBeDisabled())
    fireEvent.click(confirmButton)
    expect(mocks.deleteGlobalRule).toHaveBeenCalledTimes(1)
    expect(mocks.deleteGlobalRule).toHaveBeenCalledWith('custom.md')
    expect(nativeConfirm).not.toHaveBeenCalled()

    resolveDelete()
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(mocks.listGlobalRules).toHaveBeenCalledTimes(2)
  })
})

describe('ProfileTab sections', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.getAgentProfile.mockResolvedValue({ soul: 'core soul', style: '- Tone: casual', rules: 'my rules' })
    mocks.getUserProfile.mockResolvedValue({ content: '', hash: 'h', budget_bytes: 1536, fields: [], can_undo: false, ai_available: true })
    mocks.getQQBotsConfig.mockResolvedValue([])
    mocks.getWeChatBotsConfig.mockResolvedValue([])
    mocks.getTelegramBotsConfig.mockResolvedValue([])
    mocks.getWecomBotsConfig.mockResolvedValue([])
    mocks.listGlobalRules.mockResolvedValue([])
    mocks.getPersonaState.mockResolvedValue({ exists: false })
  })

  it('orders style, about me, and rules before the collapsed Soul, each with an explanation', async () => {
    render(<ProfileTab />)
    await screen.findByText('profile.styleDesc')
    expect(screen.getByText('profile.rulesDesc')).toBeInTheDocument()
    expect(await screen.findByText('profile.aboutDesc')).toBeInTheDocument()

    const headings = screen.getAllByRole('heading', { level: 3 }).map((h) => h.textContent)
    const order = ['profile.style', 'profile.aboutTitle', 'profile.rules', 'profile.customRules', 'profile.personaTitle', 'profile.soulAdvanced']
    expect(order.map((h) => headings.indexOf(h))).toEqual([...order.map((h) => headings.indexOf(h))].sort((a, b) => a - b))
    expect(order.every((h) => headings.includes(h))).toBe(true)

    // The Soul stays hidden, with its warning, until the user opens the advanced section.
    expect(screen.queryByText('core soul')).not.toBeInTheDocument()
    expect(screen.queryByText('profile.soulWarning')).not.toBeInTheDocument()
  })

  it('shows the Soul warning and restores the default only after confirmation', async () => {
    mocks.resetSoul.mockResolvedValue({ soul: 'default soul', style: '- Tone: casual', rules: 'my rules' })
    render(<ProfileTab />)
    fireEvent.click(await screen.findByRole('button', { name: 'profile.soulShow' }))
    expect(screen.getByRole('alert')).toHaveTextContent('profile.soulWarning')
    expect(screen.getByText('core soul')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'profile.soulReset' }))
    expect(mocks.resetSoul).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'cancel rule deletion' }))
    expect(mocks.resetSoul).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'profile.soulReset' }))
    fireEvent.click(screen.getByRole('button', { name: 'confirm rule deletion' }))
    await waitFor(() => expect(mocks.resetSoul).toHaveBeenCalledTimes(1))
    expect(await screen.findByText('default soul')).toBeInTheDocument()
  })

  it('saves the style through the profile endpoint and only reminds when it is long', async () => {
    mocks.updateAgentProfile.mockResolvedValue({ soul: 'core soul', style: '- Tone: formal', rules: 'my rules' })
    render(<ProfileTab />)
    await screen.findByText('profile.styleDesc')

    const styleCard = screen.getByText('profile.style').closest('div.border') as HTMLElement
    fireEvent.click(within(styleCard).getByRole('button', { name: 'common.edit' }))
    const editor = within(styleCard).getByRole('textbox')

    fireEvent.change(editor, { target: { value: 'x'.repeat(2049) } })
    expect(within(styleCard).getByRole('button', { name: /common.save/ })).toBeEnabled()
    expect(within(styleCard).getByText('2049 / 2048 B')).toBeInTheDocument()
    expect(within(styleCard).getByRole('status')).toHaveTextContent('profile.overBudget:{"size":2049,"budget":2048}')

    fireEvent.change(editor, { target: { value: '- Tone: formal' } })
    fireEvent.click(within(styleCard).getByRole('button', { name: /common.save/ }))
    await waitFor(() => expect(mocks.updateAgentProfile).toHaveBeenCalledWith('main', { style: '- Tone: formal' }))
  })

  it('restores the default style only after confirmation, keeping the other sections', async () => {
    mocks.resetStyle.mockResolvedValue({ soul: 'core soul', style: '- Name: Aria\n- Tone: warm, direct and casual', rules: 'my rules' })
    render(<ProfileTab />)
    await screen.findByText('profile.styleDesc')
    const styleCard = screen.getByText('profile.style').closest('div.border') as HTMLElement

    fireEvent.click(within(styleCard).getByRole('button', { name: 'profile.styleReset' }))
    expect(screen.getByRole('dialog')).toHaveTextContent('profile.styleResetConfirm')
    fireEvent.click(screen.getByRole('button', { name: 'cancel rule deletion' }))
    expect(mocks.resetStyle).not.toHaveBeenCalled()

    fireEvent.click(within(styleCard).getByRole('button', { name: 'profile.styleReset' }))
    fireEvent.click(screen.getByRole('button', { name: 'confirm rule deletion' }))
    await waitFor(() => expect(mocks.resetStyle).toHaveBeenCalledTimes(1))
    expect(await screen.findByText(/Tone: warm, direct and casual/)).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(mocks.resetSoul).not.toHaveBeenCalled()
  })

  it('reports a failed style reset without losing the current style', async () => {
    mocks.resetStyle.mockRejectedValue(new Error('disk full'))
    render(<ProfileTab />)
    await screen.findByText('profile.styleDesc')
    const styleCard = screen.getByText('profile.style').closest('div.border') as HTMLElement

    fireEvent.click(within(styleCard).getByRole('button', { name: 'profile.styleReset' }))
    fireEvent.click(screen.getByRole('button', { name: 'confirm rule deletion' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('disk full')
    expect(screen.getByText(/Tone: casual/)).toBeInTheDocument()
  })
})
