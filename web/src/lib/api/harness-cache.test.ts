import { expect, it, vi } from 'vitest'
import { request } from './core'
import { checkHarness } from './agent-api'

vi.mock('./core', () => ({ request: vi.fn() }))

it('shares pending checks, fetches unknown levels once and refreshes on demand', async () => {
  const call = vi.mocked(request)
  const first = {
    state: 'ready',
    models: [
      { id: 'a', efforts: [] },
      { id: 'b', efforts: null },
    ],
  }
  call.mockResolvedValueOnce(first)
  await Promise.all([checkHarness('agy'), checkHarness('agy')])
  await checkHarness('agy', false, '', 'a')
  expect(call).toHaveBeenCalledTimes(1)
  call.mockResolvedValueOnce({
    state: 'ready',
    models: [
      { id: 'a', efforts: null },
      { id: 'b', efforts: ['high'] },
    ],
  })
  await checkHarness('agy', false, '', 'b')
  expect(call).toHaveBeenLastCalledWith('/harnesses/agy/check?model=b', { method: 'POST' })
  expect((await checkHarness('agy', false, '', 'a')).models[0].efforts).toEqual([])
  await checkHarness('agy', false, '', 'b')
  expect(call).toHaveBeenCalledTimes(2)
  call.mockResolvedValue(first)
  await checkHarness('agy', true)
  await checkHarness('agy', false, 'l2:other')
  expect(call).toHaveBeenCalledTimes(4)
})
