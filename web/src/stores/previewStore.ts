import { create } from 'zustand'
import { listPreviews, type Preview } from '@/lib/api'

interface PreviewState {
  previews: Preview[]
  loaded: boolean
  error: string | null
  fetchPreviews: () => Promise<void>
  /** Applies a `previews_updated` WebSocket notification. */
  applyChange: () => void
}

let inflight: Promise<void> | null = null
let again = false

export const usePreviewStore = create<PreviewState>((set, get) => ({
  previews: [],
  loaded: false,
  error: null,

  fetchPreviews: () => {
    if (inflight) {
      // A change arrived mid-request: fetch once more when it finishes.
      again = true
      return inflight
    }
    inflight = (async () => {
      try {
        do {
          again = false
          const previews = await listPreviews()
          set({ previews, loaded: true, error: null })
        } while (again)
      } catch (err) {
        set({ error: err instanceof Error ? err.message : String(err) })
      } finally {
        inflight = null
      }
    })()
    return inflight
  },

  applyChange: () => {
    // Nobody has looked at previews yet; the first visit loads them fresh.
    if (!get().loaded) return
    void get().fetchPreviews()
  },
}))
