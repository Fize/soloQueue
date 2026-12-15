import { create } from 'zustand'
import { getErrand, listErrands } from '@/lib/api'
import type { Errand, ErrandChange } from '@/types'

interface ErrandState {
  errands: Errand[]
  loaded: boolean
  loading: boolean
  error: string | null
  fetchErrands: () => Promise<void>
  /** Replaces or inserts one errand, e.g. after a mutation returned it. */
  upsert: (e: Errand) => void
  remove: (id: string) => void
  /** Applies an `errand_updated` WebSocket notification. */
  applyChange: (c: ErrandChange) => Promise<void>
}

let inflight: Promise<void> | null = null

export const useErrandStore = create<ErrandState>((set, get) => ({
  errands: [],
  loaded: false,
  loading: false,
  error: null,

  fetchErrands: () => {
    if (inflight) return inflight
    set({ loading: true })
    inflight = (async () => {
      try {
        const errands = await listErrands()
        set({ errands, loaded: true, loading: false, error: null })
      } catch (err) {
        set({ loading: false, error: err instanceof Error ? err.message : String(err) })
      } finally {
        inflight = null
      }
    })()
    return inflight
  },

  upsert: (e) =>
    set((s) => {
      const i = s.errands.findIndex((x) => x.id === e.id)
      if (i < 0) return { errands: [e, ...s.errands] }
      const errands = s.errands.slice()
      errands[i] = e
      return { errands }
    }),

  remove: (id) => set((s) => ({ errands: s.errands.filter((x) => x.id !== id) })),

  applyChange: async (c) => {
    if (c.deleted) {
      get().remove(c.id)
      return
    }
    // Nobody has looked at the list yet; the first visit loads it fresh.
    if (!get().loaded) return
    try {
      const { errand } = await getErrand(c.id)
      get().upsert(errand)
    } catch {
      // Deleted in between, or the backend is briefly unavailable; the next
      // full load corrects the list.
    }
  },
}))
