import type {
  CreateErrandRequest,
  Errand,
  ErrandEvent,
  ErrandSettings,
  ErrandStatus,
  UpdateErrandRequest,
} from '@/types'
import { request } from './core'

// ─── Errand APIs (docs/errands.md) ──────────────────────────────────────────

const base = (id: string) => `/errands/${encodeURIComponent(id)}`

export async function listErrands(opts?: { statuses?: ErrandStatus[]; projectId?: string }): Promise<Errand[]> {
  const params = new URLSearchParams()
  if (opts?.statuses?.length) params.set('status', opts.statuses.join(','))
  if (opts?.projectId) params.set('project_id', opts.projectId)
  const qs = params.toString()
  const data = await request<{ errands: Errand[] | null }>(`/errands${qs ? `?${qs}` : ''}`)
  return data.errands ?? []
}

export interface CreateErrandResult {
  errand: Errand
  /** Set when the errand was created but could not be queued. */
  warning?: string
}

export async function createErrand(data: CreateErrandRequest): Promise<CreateErrandResult> {
  return request<CreateErrandResult>('/errands', { method: 'POST', body: JSON.stringify(data) })
}

export async function getErrand(id: string): Promise<{ errand: Errand; events: ErrandEvent[] }> {
  const data = await request<{ errand: Errand; events: ErrandEvent[] | null }>(base(id))
  return { errand: data.errand, events: data.events ?? [] }
}

export async function updateErrand(id: string, data: UpdateErrandRequest): Promise<Errand> {
  const res = await request<{ errand: Errand }>(base(id), { method: 'PUT', body: JSON.stringify(data) })
  return res.errand
}

export async function setErrandStatus(id: string, to: ErrandStatus, note = ''): Promise<Errand> {
  const res = await request<{ errand: Errand }>(`${base(id)}/status`, {
    method: 'POST',
    body: JSON.stringify({ to, note }),
  })
  return res.errand
}

export async function commentOnErrand(id: string, body: string): Promise<Errand> {
  const res = await request<{ errand: Errand }>(`${base(id)}/comments`, {
    method: 'POST',
    body: JSON.stringify({ body }),
  })
  return res.errand
}

export async function deleteErrand(id: string): Promise<void> {
  await request(base(id), { method: 'DELETE' })
}

/** Merges a done errand's branch into the branch it was forked from. */
export async function mergeErrand(id: string): Promise<Errand> {
  const res = await request<{ errand: Errand }>(`${base(id)}/merge`, { method: 'POST' })
  return res.errand
}

/** Pushes the errand branch to the project's remote. */
export async function pushErrand(id: string): Promise<Errand> {
  const res = await request<{ errand: Errand }>(`${base(id)}/push`, { method: 'POST' })
  return res.errand
}

/** Removes the errand's worktree; the branch is kept. */
export async function removeErrandWorktree(id: string, force = false): Promise<Errand> {
  const res = await request<{ errand: Errand }>(`${base(id)}/worktree${force ? '?force=1' : ''}`, {
    method: 'DELETE',
  })
  return res.errand
}

export async function getErrandSettings(): Promise<ErrandSettings> {
  return request<ErrandSettings>('/errands/settings')
}

export async function updateErrandSettings(data: ErrandSettings): Promise<ErrandSettings> {
  return request<ErrandSettings>('/errands/settings', { method: 'PUT', body: JSON.stringify(data) })
}
