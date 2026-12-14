import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, expect, it, vi } from 'vitest'
import { useState } from 'react'

import { SafetyTab } from './SafetyTab'

const mocks = vi.hoisted(() => ({
  getToolsConfig: vi.fn(),
  patchToolsConfig: vi.fn(),
  getSessionConfig: vi.fn(),
  updateSessionConfig: vi.fn(),
  toastSuccess: vi.fn(),
}))

vi.mock('@/lib/api', () => ({
  getToolsConfig: mocks.getToolsConfig,
  patchToolsConfig: mocks.patchToolsConfig,
  getSessionConfig: mocks.getSessionConfig,
  updateSessionConfig: mocks.updateSessionConfig,
}))

vi.mock('@/lib/i18n', () => {
  const t = (key: string) => key
  return { useTranslation: () => ({ t }) }
})

vi.mock('sonner', () => ({
  toast: { success: mocks.toastSuccess, error: vi.fn() },
}))

// A stand-in section with local UI state that a remount would reset.
vi.mock('./ConfigTab/ToolsSection', () => ({
  ToolsSection: ({ onSave }: { onSave: () => void }) => {
    const [draft, setDraft] = useState('')
    return (
      <div>
        <input aria-label="draft" value={draft} onChange={(e) => setDraft(e.target.value)} />
        <button onClick={onSave}>save tools</button>
      </div>
    )
  },
}))

vi.mock('./ConfigTab/SessionSection', () => ({
  SessionSection: () => null,
}))

beforeEach(() => {
  vi.clearAllMocks()
  mocks.getToolsConfig.mockResolvedValue({ maxFileSize: 1 })
  mocks.getSessionConfig.mockResolvedValue({})
  mocks.patchToolsConfig.mockResolvedValue({})
})

it('refreshes after a save without unmounting the page', async () => {
  render(<SafetyTab />)
  const draft = await screen.findByLabelText('draft')
  fireEvent.change(draft, { target: { value: 'unsaved' } })

  fireEvent.click(screen.getByRole('button', { name: 'save tools' }))

  await waitFor(() => expect(mocks.toastSuccess).toHaveBeenCalledWith('config.toastToolsUpdated'))
  await waitFor(() => expect(mocks.getToolsConfig).toHaveBeenCalledTimes(2))
  expect(screen.queryByText('common.loading')).not.toBeInTheDocument()
  expect(screen.getByLabelText('draft')).toHaveValue('unsaved')
})
