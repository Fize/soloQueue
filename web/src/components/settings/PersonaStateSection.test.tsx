import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { APIError } from '@/lib/api/core'
import { PersonaStateSection } from './PersonaStateSection'

const mocks = vi.hoisted(() => ({ getPersonaState: vi.fn(), resetPersonaState: vi.fn(), refreshPersonaState: vi.fn() }))

vi.mock('@/lib/api', () => mocks)
vi.mock('@/lib/i18n', () => ({
  useTranslation: () => ({
    t: (key: string, vars?: Record<string, string | number>) => (vars ? `${key}:${JSON.stringify(vars)}` : key),
  }),
}))
vi.mock('@/components/ui/confirm-dialog', () => ({
  ConfirmDialog: ({ open, onConfirm, onOpenChange }: { open: boolean; onConfirm: () => void; onOpenChange: (o: boolean) => void }) =>
    open ? (
      <div role="dialog">
        <button onClick={onConfirm}>confirm reset</button>
        <button onClick={() => onOpenChange(false)}>cancel reset</button>
      </div>
    ) : null,
}))

const formed = {
  exists: true,
  familiarity: '0.6',
  humor: '0.3',
  tone: 'calm and supportive',
  because: '2026-12-01 asked for shorter answers',
  set_at: '2026-12-01T21:00:00+08:00',
}

describe('PersonaStateSection', () => {
  beforeEach(() => vi.clearAllMocks())

  it('shows an empty state with no reset action before anything has formed', async () => {
    mocks.getPersonaState.mockResolvedValue({ exists: false })
    render(<PersonaStateSection />)
    expect(await screen.findByText('profile.personaEmpty')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'profile.personaReset' })).not.toBeInTheDocument()
  })

  it('is read-only: it lists the values and evidence without any editing control', async () => {
    mocks.getPersonaState.mockResolvedValue(formed)
    render(<PersonaStateSection />)
    expect(await screen.findByText('calm and supportive')).toBeInTheDocument()
    expect(screen.getByText('0.6')).toBeInTheDocument()
    expect(screen.getByText('2026-12-01 asked for shorter answers')).toBeInTheDocument()
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument()
    expect(screen.queryByText('profile.personaPatience')).not.toBeInTheDocument() // unset fields are hidden
  })

  it('resets only after confirmation', async () => {
    mocks.getPersonaState.mockResolvedValue(formed)
    mocks.resetPersonaState.mockResolvedValue({ exists: false })
    render(<PersonaStateSection />)

    fireEvent.click(await screen.findByRole('button', { name: 'profile.personaReset' }))
    fireEvent.click(screen.getByRole('button', { name: 'cancel reset' }))
    expect(mocks.resetPersonaState).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'profile.personaReset' }))
    fireEvent.click(screen.getByRole('button', { name: 'confirm reset' }))
    await waitFor(() => expect(mocks.resetPersonaState).toHaveBeenCalledTimes(1))
    expect(await screen.findByText('profile.personaEmpty')).toBeInTheDocument()
  })

  it('keeps the values and reports the error when reset fails', async () => {
    mocks.getPersonaState.mockResolvedValue(formed)
    mocks.resetPersonaState.mockRejectedValue(new Error('boom'))
    render(<PersonaStateSection />)
    fireEvent.click(await screen.findByRole('button', { name: 'profile.personaReset' }))
    fireEvent.click(screen.getByRole('button', { name: 'confirm reset' }))
    expect(await screen.findByText('boom')).toBeInTheDocument()
    expect(screen.getByText('calm and supportive')).toBeInTheDocument()
  })

  describe('updating now', () => {
    const refreshed = { ...formed, familiarity: '0.7', changed: 'familiarity: 0.6 -> 0.7' }

    it('is available even before anything has formed, and shows the new values', async () => {
      mocks.getPersonaState.mockResolvedValue({ exists: false })
      mocks.refreshPersonaState.mockResolvedValue({ ...refreshed, changed: 'initialized' })
      render(<PersonaStateSection />)

      fireEvent.click(await screen.findByRole('button', { name: /profile.personaRefresh/ }))
      expect(await screen.findByText('0.7')).toBeInTheDocument()
      expect(screen.getByRole('status')).toHaveTextContent('profile.personaRefreshedFirst')
    })

    it('shows what changed and that open conversations keep their values', async () => {
      mocks.getPersonaState.mockResolvedValue(formed)
      mocks.refreshPersonaState.mockResolvedValue(refreshed)
      render(<PersonaStateSection />)

      fireEvent.click(await screen.findByRole('button', { name: /profile.personaRefresh/ }))
      const status = await screen.findByRole('status')
      expect(status).toHaveTextContent('profile.personaRefreshed:{"changed":"familiarity: 0.6 -> 0.7"}')
      expect(status).toHaveTextContent('profile.personaRefreshNote')
      expect(screen.getByText('0.7')).toBeInTheDocument()
    })

    it('says so when there was nothing to adjust', async () => {
      mocks.getPersonaState.mockResolvedValue(formed)
      mocks.refreshPersonaState.mockResolvedValue({ ...formed, changed: 'no field changes' })
      render(<PersonaStateSection />)
      fireEvent.click(await screen.findByRole('button', { name: /profile.personaRefresh/ }))
      expect(await screen.findByRole('status')).toHaveTextContent('profile.personaRefreshedNone')
    })

    it.each([
      ['no_evidence', 409, {}, 'profile.personaRefreshNoEvidence'],
      ['too_soon', 429, { retry_after_seconds: 1501 }, 'profile.personaRefreshTooSoon:{"minutes":26}'],
      ['ai_unavailable', 503, {}, 'profile.aboutAiUnavailable'],
      ['reflection_failed', 502, {}, 'profile.personaRefreshFailed'],
    ])('explains a %s refusal and keeps the current values', async (code, status, details, message) => {
      mocks.getPersonaState.mockResolvedValue(formed)
      mocks.refreshPersonaState.mockRejectedValue(new APIError('server text that must not be shown', status, code, details))
      render(<PersonaStateSection />)

      fireEvent.click(await screen.findByRole('button', { name: /profile.personaRefresh/ }))
      const alert = await screen.findByRole('alert')
      expect(alert).toHaveTextContent(message)
      expect(alert).not.toHaveTextContent('server text')
      expect(screen.getByText('calm and supportive')).toBeInTheDocument()
    })

    it('blocks a second click and the reset while it runs', async () => {
      mocks.getPersonaState.mockResolvedValue(formed)
      let finish!: (v: unknown) => void
      mocks.refreshPersonaState.mockImplementation(() => new Promise((resolve) => { finish = resolve }))
      render(<PersonaStateSection />)

      const button = await screen.findByRole('button', { name: /profile.personaRefresh/ })
      fireEvent.click(button)
      await waitFor(() => expect(button).toBeDisabled())
      fireEvent.click(button)
      expect(mocks.refreshPersonaState).toHaveBeenCalledTimes(1)
      expect(screen.getByRole('button', { name: 'profile.personaReset' })).toBeDisabled()

      finish(refreshed)
      await waitFor(() => expect(button).toBeEnabled())
    })
  })
})
