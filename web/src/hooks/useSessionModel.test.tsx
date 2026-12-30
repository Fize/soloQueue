import { act, renderHook, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { NEEDS_CONFIRMATION, useSessionModel } from './useSessionModel'
import { compactSession, getSessionModel, setSessionModel } from '@/lib/api'
import { APIError } from '@/transport/http-client'
import { useChatStore } from '@/stores/chatStore'

vi.mock('@/lib/api', () => ({
  getSessionModel: vi.fn(),
  setSessionModel: vi.fn(),
  compactSession: vi.fn(),
}))

const serverState = {
  selection: { provider_id: 'tencent', model_id: 'kimi-k3', reasoning_efforts: ['low', 'high'] },
  effective: { provider_id: 'tencent', model_id: 'kimi-k3-pro', name: 'Kimi K3.1 Pro' },
  source: 'user' as const,
}

beforeEach(() => {
  vi.clearAllMocks()
  useChatStore.setState({ sessions: [], drafts: [], pendingModel: null, activeSessionId: null })
  vi.mocked(getSessionModel).mockResolvedValue({
    selection: null,
    effective: { provider_id: 'tencent', model_id: 'kimi-k3', name: 'Kimi K3.1 Pro' },
    source: 'default',
  })
})

describe('useSessionModel', () => {
  it('previews the leader without saving it and respects a draft override', async () => {
    const id = useChatStore.getState().beginDraft('engineering')
    const leader = { model: 'chatgpt:gpt-6.3-astra', reasoning_effort: 'medium' }
    const { result } = renderHook(() => useSessionModel(id, leader))
    expect(result.current.state).toEqual({
      source: 'leader', selection: null,
      effective: { provider_id: 'chatgpt', model_id: 'gpt-6.3-astra', reasoning_effort: 'medium' },
    })
    expect(useChatStore.getState().drafts[0].model).toBeFalsy()
    await act(async () => { await result.current.select(serverState.selection) })
    expect(result.current.state?.source).toBe('user')
    expect(result.current.state?.effective?.model_id).toBe('kimi-k3')
  })

  it('never asks the server for a chat that does not exist yet', async () => {
    const draftId = useChatStore.getState().beginDraft('engineering')

    const draft = renderHook(() => useSessionModel(draftId))
    const welcome = renderHook(() => useSessionModel(undefined))

    await waitFor(() => expect(getSessionModel).not.toHaveBeenCalled())
    expect(draft.result.current.state).toBeNull()
    expect(welcome.result.current.state).toBeNull()
  })

  it('keeps a selection made on the welcome screen for the next chat', async () => {
    const { result } = renderHook(() => useSessionModel(undefined))

    await act(async () => {
      await result.current.select({ provider_id: 'tencent', model_id: 'kimi-k3' })
    })

    expect(setSessionModel).not.toHaveBeenCalled()
    expect(useChatStore.getState().pendingModel).toEqual({
      provider_id: 'tencent',
      model_id: 'kimi-k3',
    })
    expect(result.current.state?.source).toBe('user')
    expect(result.current.state?.effective?.model_id).toBe('kimi-k3')
  })

  it('keeps a placeholder selection on the draft row', async () => {
    const draftId = useChatStore.getState().beginDraft('engineering')

    const { result } = renderHook(() => useSessionModel(draftId))

    await act(async () => {
      await result.current.select({ provider_id: 'tencent', model_id: 'kimi-k3' })
    })

    // The placeholder has no session id to write to; the first message applies it.
    expect(setSessionModel).not.toHaveBeenCalled()
    expect(useChatStore.getState().drafts[0].model).toEqual({
      provider_id: 'tencent',
      model_id: 'kimi-k3',
    })
    // The welcome-screen choice is a different slot and stays untouched.
    expect(useChatStore.getState().pendingModel).toBeNull()
    expect(result.current.state?.effective?.model_id).toBe('kimi-k3')
  })

  it('clears the draft override when auto is selected', async () => {
    const draftId = useChatStore.getState().beginDraft('engineering')
    useChatStore.getState().setDraftModel(draftId, { provider_id: 'tencent', model_id: 'kimi-k3' })

    const { result } = renderHook(() => useSessionModel(draftId))

    expect(result.current.state?.selection?.model_id).toBe('kimi-k3')

    await act(async () => {
      await result.current.select({ provider_id: '', model_id: '' })
    })

    expect(useChatStore.getState().drafts[0].model).toBeUndefined()
    expect(result.current.state).toBeNull()
  })

  it('mirrors the server state for a real session', async () => {
    vi.mocked(getSessionModel).mockResolvedValue(serverState)

    const { result } = renderHook(() => useSessionModel('l2:abc'))

    await waitFor(() => expect(result.current.state?.effective?.name).toBe('Kimi K3.1 Pro'))
    expect(getSessionModel).toHaveBeenCalledWith('l2:abc')

    vi.mocked(setSessionModel).mockResolvedValue(serverState)
    await act(async () => {
      await result.current.select({ provider_id: 'tencent', model_id: 'kimi-k3' })
    })
    expect(setSessionModel).toHaveBeenCalledWith('l2:abc', {
      provider_id: 'tencent',
      model_id: 'kimi-k3',
    })
  })

  it('reuses the last known selection instead of falling back to auto after a remount', async () => {
    vi.mocked(getSessionModel).mockResolvedValue(serverState)
    const first = renderHook(() => useSessionModel('l2:remount'))
    await waitFor(() => expect(first.result.current.state?.source).toBe('user'))
    first.unmount()

    // A remounted composer must not read as "Auto" while the refetch is in flight.
    vi.mocked(getSessionModel).mockImplementation(() => new Promise(() => {}))
    const second = renderHook(() => useSessionModel('l2:remount'))

    expect(second.result.current.state?.selection?.model_id).toBe('kimi-k3')
    expect(second.result.current.state?.source).toBe('user')
  })

  it('keeps the known selection when the refetch fails', async () => {
    vi.mocked(getSessionModel).mockResolvedValue(serverState)
    const first = renderHook(() => useSessionModel('l2:offline'))
    await waitFor(() => expect(first.result.current.state?.selection?.model_id).toBe('kimi-k3'))
    first.unmount()

    vi.mocked(getSessionModel).mockRejectedValue(new Error('offline'))
    const second = renderHook(() => useSessionModel('l2:offline'))

    await waitFor(() => expect(getSessionModel).toHaveBeenCalledTimes(2))
    expect(second.result.current.state?.selection?.model_id).toBe('kimi-k3')
  })

  describe('cache loss confirmation', () => {
    const cache = { state: 'warm' as const, model: 'Kimi K3.1 Pro' }
    const target = { provider_id: 'tencent', model_id: 'kimi-k3' }
    const held = () =>
      new APIError('switching model discards cached tokens', 409, 'cache_loss', { cache })

    it('holds the switch back and keeps the displayed model', async () => {
      vi.mocked(setSessionModel).mockRejectedValueOnce(held())
      const { result } = renderHook(() => useSessionModel('l1'))
      await waitFor(() => expect(getSessionModel).toHaveBeenCalled())

      let outcome: unknown
      await act(async () => {
        outcome = await result.current.select(target)
      })

      expect(outcome).toBe(NEEDS_CONFIRMATION)
      expect(result.current.pendingCacheLoss).toEqual({ selection: target, cache })
      expect(result.current.error).toBeNull()
    })

    it('retries with the confirmation flag once the user agrees', async () => {
      vi.mocked(setSessionModel).mockRejectedValueOnce(held()).mockResolvedValueOnce(serverState)
      const { result } = renderHook(() => useSessionModel('l1'))
      await act(async () => {
        await result.current.select(target)
      })

      await act(async () => {
        await result.current.confirmCacheLoss()
      })

      expect(compactSession).not.toHaveBeenCalled()
      expect(setSessionModel).toHaveBeenLastCalledWith('l1', target, { confirmCacheLoss: true })
      expect(result.current.pendingCacheLoss).toBeNull()
      expect(result.current.state).toEqual(serverState)
    })

    it('compacts before switching when asked to', async () => {
      vi.mocked(setSessionModel).mockRejectedValueOnce(held()).mockResolvedValueOnce(serverState)
      vi.mocked(compactSession).mockResolvedValueOnce(undefined)
      const { result } = renderHook(() => useSessionModel('l1'))
      await act(async () => {
        await result.current.select(target)
      })

      await act(async () => {
        await result.current.confirmCacheLoss({ compact: true })
      })

      expect(compactSession).toHaveBeenCalledWith('l1')
      expect(vi.mocked(compactSession).mock.invocationCallOrder[0]).toBeLessThan(
        vi.mocked(setSessionModel).mock.invocationCallOrder[1],
      )
      expect(setSessionModel).toHaveBeenLastCalledWith('l1', target, { confirmCacheLoss: true })
    })

    it('does not switch when compaction fails', async () => {
      vi.mocked(setSessionModel).mockRejectedValueOnce(held())
      vi.mocked(compactSession).mockRejectedValueOnce(new Error('compact failed'))
      const { result } = renderHook(() => useSessionModel('l1'))
      await act(async () => {
        await result.current.select(target)
      })

      let ok = true
      await act(async () => {
        ok = await result.current.confirmCacheLoss({ compact: true })
      })

      expect(ok).toBe(false)
      expect(setSessionModel).toHaveBeenCalledTimes(1)
      expect(result.current.error).toBe('compact failed')
    })

    it('drops a held-back switch on cancel', async () => {
      vi.mocked(setSessionModel).mockRejectedValueOnce(held())
      const { result } = renderHook(() => useSessionModel('l1'))
      await act(async () => {
        await result.current.select(target)
      })

      act(() => result.current.dismissCacheLoss())

      expect(result.current.pendingCacheLoss).toBeNull()
      expect(setSessionModel).toHaveBeenCalledTimes(1)
    })
  })
})
