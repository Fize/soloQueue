import { request } from './core'

export type PreviewSource = 'session' | 'manual'
export type PreviewStatus = 'starting' | 'running' | 'exited'

export interface Preview {
  id: string
  name: string
  source: PreviewSource
  owner_id?: string
  work_dir?: string
  command?: string
  port: number
  status: PreviewStatus
  exit_code?: number
  started_at: string
}

export async function listPreviews(): Promise<Preview[]> {
  const data = await request<{ previews: Preview[] | null }>('/previews')
  return data.previews ?? []
}

export async function registerPreview(name: string, port: number): Promise<Preview> {
  const data = await request<{ preview: Preview }>('/previews', {
    method: 'POST',
    body: JSON.stringify({ name, port }),
  })
  return data.preview
}

export async function stopPreview(id: string): Promise<void> {
  await request(`/previews/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export async function getPreviewLogs(id: string): Promise<string> {
  const data = await request<{ logs: string }>(`/previews/${encodeURIComponent(id)}/logs`)
  return data.logs
}
