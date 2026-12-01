import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { APIError } from '@/lib/api/core'
import { fieldValue, UserProfileSection } from './UserProfileSection'

const mocks = vi.hoisted(() => ({
  getUserProfile: vi.fn(),
  saveUserProfile: vi.fn(),
  draftUserProfile: vi.fn(),
  proposeUserProfilePatch: vi.fn(),
  undoUserProfile: vi.fn(),
}))

vi.mock('@/lib/api', () => mocks)
vi.mock('@/lib/i18n', () => ({
  useTranslation: () => ({
    t: (key: string, vars?: Record<string, string | number>) => (vars ? `${key}:${JSON.stringify(vars)}` : key),
  }),
}))
vi.mock('@/components/ui/markdown-preview', () => ({
  MarkdownPreview: ({ content }: { content: string }) => <pre data-testid="preview">{content}</pre>,
}))

const FIELDS = ['Name / how to address me', 'Role / occupation', 'Language & timezone']

function profile(overrides: Record<string, unknown> = {}) {
  return { content: '', hash: 'h0', budget_bytes: 1536, fields: FIELDS, can_undo: false, ai_available: true, ...overrides }
}

describe('fieldValue', () => {
  it('reads a template field and ignores other lines', () => {
    const content = '# About me\n- Role / occupation: dev\n- Language & timezone: UTC+8\nfree text'
    expect(fieldValue(content, 'Role / occupation')).toBe('dev')
    expect(fieldValue(content, 'Name / how to address me')).toBe('')
  })
})

describe('UserProfileSection', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.getUserProfile.mockResolvedValue(profile())
  })

  it('offers AI generation when empty and disables AI actions without a fast model', async () => {
    const { unmount } = render(<UserProfileSection />)
    expect(await screen.findByText('profile.aboutEmpty')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /profile.aboutGenerate/ })).toBeEnabled()
    unmount()

    mocks.getUserProfile.mockResolvedValue(profile({ ai_available: false }))
    render(<UserProfileSection />)
    expect(await screen.findByRole('button', { name: /profile.aboutGenerate/ })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'profile.aboutEdit' })).toBeEnabled()
    expect(screen.getByText('profile.aboutAiUnavailable')).toBeInTheDocument()
  })

  it('drafts from answers, lets the user edit the draft, and only then saves', async () => {
    mocks.draftUserProfile.mockResolvedValue({ content: '# About me\n- Role / occupation: dev\n', source: 'llm' })
    mocks.saveUserProfile.mockResolvedValue(profile({ content: '# About me\n- Role / occupation: dev lead\n', hash: 'h1' }))
    render(<UserProfileSection />)

    fireEvent.click(await screen.findByRole('button', { name: /profile.aboutGenerate/ }))
    fireEvent.change(screen.getByLabelText('Role / occupation'), { target: { value: 'dev' } })
    fireEvent.click(screen.getByRole('button', { name: /profile.aboutRun/ }))

    const editor = await screen.findByRole('textbox')
    expect(mocks.draftUserProfile).toHaveBeenCalledWith({ answers: { 'Role / occupation': 'dev' }, text: '' })
    expect(mocks.saveUserProfile).not.toHaveBeenCalled()

    fireEvent.change(editor, { target: { value: '# About me\n- Role / occupation: dev lead\n' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))
    await waitFor(() => expect(mocks.saveUserProfile).toHaveBeenCalledWith({ content: '# About me\n- Role / occupation: dev lead\n', expected_hash: 'h0' }))
    expect(await screen.findByTestId('preview')).toHaveTextContent('dev lead')
  })

  it('tells the user when the draft is a plain template fill', async () => {
    mocks.draftUserProfile.mockResolvedValue({ content: '# About me\n- Role / occupation: dev\n', source: 'template' })
    render(<UserProfileSection />)
    fireEvent.click(await screen.findByRole('button', { name: /profile.aboutGenerate/ }))
    fireEvent.change(screen.getByLabelText('profile.aboutFreeText'), { target: { value: 'I am a dev' } })
    fireEvent.click(screen.getByRole('button', { name: /profile.aboutRun/ }))
    expect(await screen.findByText('profile.aboutDraftTemplate')).toBeInTheDocument()
  })

  it('only reminds the user when the text is over the recommended size, and still saves it', async () => {
    mocks.getUserProfile.mockResolvedValue(profile({ budget_bytes: 10 }))
    mocks.saveUserProfile.mockResolvedValue(profile({ budget_bytes: 10, content: '01234567890', hash: 'h1' }))
    render(<UserProfileSection />)
    fireEvent.click(await screen.findByRole('button', { name: 'profile.aboutEdit' }))
    expect(screen.queryByText(/profile.overBudget/)).not.toBeInTheDocument()

    fireEvent.change(screen.getByRole('textbox'), { target: { value: '01234567890' } })
    expect(screen.getByText(/11 \/ 10 B/)).toBeInTheDocument()
    expect(screen.getByRole('status')).toHaveTextContent('profile.overBudget:{"size":11,"budget":10}')
    expect(screen.getByRole('button', { name: 'common.save' })).toBeEnabled()

    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))
    await waitFor(() => expect(mocks.saveUserProfile).toHaveBeenCalledWith({ content: '01234567890', expected_hash: 'h0' }))
  })

  describe('updating with AI', () => {
    const content = '# About me\n- Role / occupation: engineer\n- Language & timezone: UTC+8\n'
    const patches = [
      { field: 'Role / occupation', op: 'replace', new: 'tech lead' },
      { field: 'Language & timezone', op: 'append', new: 'zh-CN' },
    ]

    beforeEach(() => {
      mocks.getUserProfile.mockResolvedValue(profile({ content, hash: 'h1' }))
      mocks.proposeUserProfilePatch.mockResolvedValue({ patches, base_hash: 'h1', mode: 'text' })
    })

    async function propose() {
      render(<UserProfileSection />)
      fireEvent.click(await screen.findByRole('button', { name: /profile.aboutUpdate/ }))
      fireEvent.change(screen.getByRole('textbox'), { target: { value: 'I became a tech lead' } })
      fireEvent.click(screen.getByRole('button', { name: /profile.aboutPropose/ }))
      await screen.findByText(/tech lead/)
    }

    it('shows the current value next to each proposal and applies only the selected ones', async () => {
      mocks.saveUserProfile.mockResolvedValue(profile({ content, hash: 'h2' }))
      await propose()
      expect(screen.getByText(/profile.aboutCurrent: engineer/)).toBeInTheDocument()
      expect(mocks.saveUserProfile).not.toHaveBeenCalled()

      fireEvent.click(screen.getAllByRole('checkbox')[1]) // unselect the language change
      fireEvent.click(screen.getByRole('button', { name: /profile.aboutApply/ }))
      await waitFor(() => expect(mocks.saveUserProfile).toHaveBeenCalledWith({ patches: [patches[0]], expected_hash: 'h1' }))
    })

    it('does not save when everything is unselected', async () => {
      await propose()
      fireEvent.click(screen.getAllByRole('checkbox')[0])
      fireEvent.click(screen.getAllByRole('checkbox')[1])
      expect(screen.getByRole('button', { name: /profile.aboutApply/ })).toBeDisabled()
    })

    it('reports a conflict instead of overwriting a newer profile', async () => {
      mocks.saveUserProfile.mockRejectedValue(new APIError('user profile changed; reload and retry', 409))
      await propose()
      fireEvent.click(screen.getByRole('button', { name: /profile.aboutApply/ }))
      expect(await screen.findByText('profile.aboutConflict')).toBeInTheDocument()
    })

    it('needs no input: an empty update asks the backend to look through long-term memory', async () => {
      mocks.proposeUserProfilePatch.mockResolvedValue({
        patches: [{ field: 'Role / occupation', op: 'replace', new: 'tech lead', source: 'I am now a tech lead at Acme' }],
        base_hash: 'h1',
        mode: 'memory',
      })
      render(<UserProfileSection />)
      fireEvent.click(await screen.findByRole('button', { name: /profile.aboutUpdate/ }))
      const suggest = screen.getByRole('button', { name: /profile.aboutPropose/ })
      expect(suggest).toBeEnabled()
      fireEvent.click(suggest)

      expect(await screen.findByText('profile.aboutFromMemory')).toBeInTheDocument()
      expect(mocks.proposeUserProfilePatch).toHaveBeenCalledWith('')
      expect(screen.getByText(/profile.aboutSource: “I am now a tech lead at Acme”/)).toBeInTheDocument()
      expect(mocks.saveUserProfile).not.toHaveBeenCalled()
    })

    it('explains when memory has nothing to suggest', async () => {
      mocks.proposeUserProfilePatch.mockResolvedValue({ patches: [], base_hash: 'h1', mode: 'memory', reason: 'no_evidence' })
      render(<UserProfileSection />)
      fireEvent.click(await screen.findByRole('button', { name: /profile.aboutUpdate/ }))
      fireEvent.click(screen.getByRole('button', { name: /profile.aboutPropose/ }))
      expect(await screen.findByText('profile.aboutNoEvidence')).toBeInTheDocument()
      expect(screen.queryByRole('button', { name: /profile.aboutApply/ })).not.toBeInTheDocument()
    })

    it('distinguishes "no memory at all" from "nothing new since the last save"', async () => {
      mocks.proposeUserProfilePatch.mockResolvedValue({ patches: [], base_hash: 'h1', mode: 'memory', reason: 'nothing_new' })
      render(<UserProfileSection />)
      fireEvent.click(await screen.findByRole('button', { name: /profile.aboutUpdate/ }))
      fireEvent.click(screen.getByRole('button', { name: /profile.aboutPropose/ }))
      expect(await screen.findByText('profile.aboutNothingNew')).toBeInTheDocument()
      expect(screen.queryByText('profile.aboutNoEvidence')).not.toBeInTheDocument()
    })

    it('skipping changes nothing and does not call the model', async () => {
      render(<UserProfileSection />)
      fireEvent.click(await screen.findByRole('button', { name: /profile.aboutUpdate/ }))
      fireEvent.click(screen.getByRole('button', { name: 'profile.aboutSkip' }))
      expect(mocks.proposeUserProfilePatch).not.toHaveBeenCalled()
      expect(mocks.saveUserProfile).not.toHaveBeenCalled()
      expect(screen.getByRole('button', { name: /profile.aboutUpdate/ })).toBeInTheDocument() // back to the view
      expect(screen.getByTestId('preview')).toHaveTextContent('engineer')
    })

    it('can skip a proposal without applying anything', async () => {
      await propose()
      fireEvent.click(screen.getByRole('button', { name: 'profile.aboutSkip' }))
      expect(mocks.saveUserProfile).not.toHaveBeenCalled()
      expect(screen.getByTestId('preview')).toHaveTextContent('engineer')
    })

    it('says so when nothing needs to change', async () => {
      mocks.proposeUserProfilePatch.mockResolvedValue({ patches: [], base_hash: 'h1', mode: 'text' })
      render(<UserProfileSection />)
      fireEvent.click(await screen.findByRole('button', { name: /profile.aboutUpdate/ }))
      fireEvent.change(screen.getByRole('textbox'), { target: { value: 'nothing new' } })
      fireEvent.click(screen.getByRole('button', { name: /profile.aboutPropose/ }))
      expect(await screen.findByText('profile.aboutNoChanges')).toBeInTheDocument()
    })

    it('maps an unavailable model to a helpful message', async () => {
      mocks.proposeUserProfilePatch.mockRejectedValue(new APIError('ai_unavailable', 503))
      render(<UserProfileSection />)
      fireEvent.click(await screen.findByRole('button', { name: /profile.aboutUpdate/ }))
      fireEvent.change(screen.getByRole('textbox'), { target: { value: 'x' } })
      fireEvent.click(screen.getByRole('button', { name: /profile.aboutPropose/ }))
      expect(await screen.findByText('profile.aboutAiUnavailable')).toBeInTheDocument()
    })
  })

  it('undoes the last change', async () => {
    mocks.getUserProfile.mockResolvedValue(profile({ content: '# About me\n- Role / occupation: new\n', can_undo: true }))
    mocks.undoUserProfile.mockResolvedValue(profile({ content: '# About me\n- Role / occupation: old\n', can_undo: false }))
    render(<UserProfileSection />)
    fireEvent.click(await screen.findByRole('button', { name: /profile.aboutUndo/ }))
    await waitFor(() => expect(screen.getByTestId('preview')).toHaveTextContent('old'))
    expect(screen.queryByRole('button', { name: /profile.aboutUndo/ })).not.toBeInTheDocument()
  })

  describe('size reminders', () => {
    const content = '# About me\n- Role / occupation: engineer\n'

    it('reminds before applying when all changes together are long, and applies them when asked', async () => {
      mocks.getUserProfile.mockResolvedValue(profile({ content, hash: 'h1' }))
      const patches = [
        { field: 'Main projects or domains', op: 'append', new: 'a very long list of projects' },
        { field: 'Role / occupation', op: 'replace', new: 'tech lead' },
      ]
      mocks.proposeUserProfilePatch.mockResolvedValue({ patches, base_hash: 'h1', mode: 'text', projected_bytes: 1670, budget_bytes: 1536 })
      mocks.saveUserProfile.mockResolvedValue(profile({ content, hash: 'h2' }))
      render(<UserProfileSection />)
      fireEvent.click(await screen.findByRole('button', { name: /profile.aboutUpdate/ }))
      fireEvent.change(screen.getByRole('textbox'), { target: { value: 'changes' } })
      fireEvent.click(screen.getByRole('button', { name: /profile.aboutPropose/ }))

      expect(await screen.findByText('profile.aboutProposalTooLarge:{"size":1670,"budget":1536}')).toBeInTheDocument()
      const apply = screen.getByRole('button', { name: /profile.aboutApply/ })
      expect(apply).toBeEnabled()
      fireEvent.click(apply)
      await waitFor(() => expect(mocks.saveUserProfile).toHaveBeenCalledWith({ patches, expected_hash: 'h1' }))
    })

    it('shows no reminder when the proposal fits', async () => {
      mocks.getUserProfile.mockResolvedValue(profile({ content, hash: 'h1' }))
      mocks.proposeUserProfilePatch.mockResolvedValue({
        patches: [{ field: 'Role / occupation', op: 'replace', new: 'tech lead' }],
        base_hash: 'h1', mode: 'text', projected_bytes: 100, budget_bytes: 1536,
      })
      render(<UserProfileSection />)
      fireEvent.click(await screen.findByRole('button', { name: /profile.aboutUpdate/ }))
      fireEvent.change(screen.getByRole('textbox'), { target: { value: 'changes' } })
      fireEvent.click(screen.getByRole('button', { name: /profile.aboutPropose/ }))
      await screen.findByText(/tech lead/)
      expect(screen.queryByRole('status')).not.toBeInTheDocument()
    })

    it('keeps a long draft editable and savable, with a reminder', async () => {
      mocks.draftUserProfile.mockResolvedValue({ content: 'x'.repeat(1700), source: 'llm' })
      render(<UserProfileSection />)
      fireEvent.click(await screen.findByRole('button', { name: /profile.aboutGenerate/ }))
      fireEvent.change(screen.getByLabelText('profile.aboutFreeText'), { target: { value: 'a long story' } })
      fireEvent.click(screen.getByRole('button', { name: /profile.aboutRun/ }))

      expect(await screen.findByRole('status')).toHaveTextContent('profile.overBudget:{"size":1700,"budget":1536}')
      expect(screen.getByRole('textbox')).toHaveValue('x'.repeat(1700))
      expect(screen.getByRole('button', { name: 'common.save' })).toBeEnabled()
    })

    it('reminds about a stored profile that is over the recommended size', async () => {
      mocks.getUserProfile.mockResolvedValue(profile({ content: 'x'.repeat(1700), budget_bytes: 1536 }))
      render(<UserProfileSection />)
      expect(await screen.findByRole('status')).toHaveTextContent('profile.overBudget:{"size":1700,"budget":1536}')
      expect(screen.getByRole('button', { name: 'profile.aboutEdit' })).toBeEnabled()
    })

    it('explains a rejected secret', async () => {
      mocks.getUserProfile.mockResolvedValue(profile({ content }))
      mocks.saveUserProfile.mockRejectedValue(new APIError('content looks like a secret or credential', 422, 'sensitive'))
      render(<UserProfileSection />)
      fireEvent.click(await screen.findByRole('button', { name: 'profile.aboutEdit' }))
      fireEvent.change(screen.getByRole('textbox'), { target: { value: 'password: hunter22x' } })
      fireEvent.click(screen.getByRole('button', { name: 'common.save' }))
      expect(await screen.findByText('profile.sensitive')).toBeInTheDocument()
    })
  })
})
