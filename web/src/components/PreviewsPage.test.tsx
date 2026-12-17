import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { Preview } from '@/lib/api'

vi.mock('@/lib/api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/api')>()),
  listPreviews: vi.fn(),
  registerPreview: vi.fn(),
  stopPreview: vi.fn(),
  getPreviewLogs: vi.fn(),
}))

import { getPreviewLogs, listPreviews, registerPreview, stopPreview } from '@/lib/api'
import { usePreviewStore } from '@/stores/previewStore'
import { wsManager } from '@/lib/websocket'
import { PreviewsPage } from './PreviewsPage'
import { SessionPreviewPanel } from './SessionPreviewPanel'

function preview(overrides: Partial<Preview> = {}): Preview {
  return {
    id: 'abcd2345',
    name: 'site',
    source: 'session',
    owner_id: 'sess1',
    work_dir: '/repo/web',
    command: 'pnpm dev --port $PORT',
    port: 41234,
    status: 'running',
    started_at: '2026-12-17T09:00:00Z',
    ...overrides,
  }
}

describe('PreviewsPage', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    usePreviewStore.setState({ previews: [], loaded: false, error: null })
  })

  it('lists previews with a link beside the console origin', async () => {
    vi.mocked(listPreviews).mockResolvedValue([preview()])
    render(<PreviewsPage />)
    const link = await screen.findByRole('link', { name: /open/i })
    expect(link.getAttribute('href')).toBe(`http://p-abcd2345.localhost${window.location.port ? `:${window.location.port}` : ''}/`)
    expect(screen.getByText(/pnpm dev --port \$PORT/)).toBeTruthy()

    vi.mocked(getPreviewLogs).mockResolvedValue('ready in 300ms')
    fireEvent.click(screen.getByTitle('Logs'))
    expect(await screen.findByText('ready in 300ms')).toBeTruthy()
  })

  it('registers a port and stops a preview after confirmation', async () => {
    vi.mocked(listPreviews).mockResolvedValue([])
    vi.mocked(registerPreview).mockResolvedValue(preview({ source: 'manual', id: 'zzzz2345' }))
    render(<PreviewsPage />)
    await screen.findByText('No previews.')

    const add = screen.getByRole('button', { name: /add/i })
    expect((add as HTMLButtonElement).disabled).toBe(true)
    fireEvent.change(screen.getByPlaceholderText('3000'), { target: { value: '8080x' } })
    fireEvent.change(screen.getByPlaceholderText('My app'), { target: { value: 'api' } })
    vi.mocked(listPreviews).mockResolvedValue([preview({ source: 'manual', id: 'zzzz2345', name: 'api', port: 8080 })])
    fireEvent.click(add)
    await waitFor(() => expect(registerPreview).toHaveBeenCalledWith('api', 8080))
    await screen.findByText('api')

    vi.mocked(stopPreview).mockResolvedValue()
    vi.mocked(listPreviews).mockResolvedValue([])
    fireEvent.click(screen.getByTitle('Stop'))
    const confirm = await screen.findAllByRole('button', { name: 'Stop' })
    fireEvent.click(confirm[confirm.length - 1])
    await waitFor(() => expect(stopPreview).toHaveBeenCalledWith('zzzz2345'))
    await screen.findByText('No previews.')
  })

  it('refreshes on previews_updated once the list was loaded', async () => {
    vi.mocked(listPreviews).mockResolvedValue([])
    wsManager.dispatch({ type: 'previews_updated' })
    expect(listPreviews).not.toHaveBeenCalled()

    await usePreviewStore.getState().fetchPreviews()
    vi.mocked(listPreviews).mockResolvedValue([preview()])
    wsManager.dispatch({ type: 'previews_updated' })
    await waitFor(() => expect(usePreviewStore.getState().previews).toHaveLength(1))
  })
})

describe('SessionPreviewPanel', () => {
  it('shows only the previews the session started', async () => {
    vi.mocked(listPreviews).mockResolvedValue([
      preview({ id: 'aaaa2345', name: 'mine', owner_id: 'sess1' }),
      preview({ id: 'bbbb2345', name: 'theirs', owner_id: 'other', port: 1 }),
    ])
    usePreviewStore.setState({ previews: [], loaded: false, error: null })
    render(<SessionPreviewPanel sessionId="l2:sess1" />)
    expect(await screen.findByText('mine')).toBeTruthy()
    expect(screen.queryByText('theirs')).toBeNull()
  })
})
