import type {
  FileInfo,
  DependenciesResponse,
  SetDependenciesRequest,
  SessionListResponse,
  CreateL2SessionResponse,
  ChangesResponse,
  FileChange,
  TranscriptSnapshot,
  SessionModelState,
  SessionModelSelection,
} from '@/types'
import {
  request,
  requestBlob,
  requestForm,
  requestRootJson,
  requestText,
} from './core'
import {
  requestConditionalBlob,
  requestConditionalJson,
  type ConditionalResponse,
} from '@/transport/http-client'

// ─── File APIs ──────────────────────────────────────────────────────────────────

export async function listFiles(dir: string): Promise<FileInfo[]> {
  return request<FileInfo[]>(`/files/list?dir=${encodeURIComponent(dir)}`)
}

export async function listFilesConditional(
  dir: string,
  etag?: string
): Promise<ConditionalResponse<FileInfo[]>> {
  return requestConditionalJson<FileInfo[]>(`/files/list?dir=${encodeURIComponent(dir)}`, etag)
}

export async function toggleFileCheckbox(path: string, index: number): Promise<{ status: string }> {
  return request<{ status: string }>('/files/toggle-checkbox', {
    method: 'POST',
    body: JSON.stringify({ path, index }),
  })
}

export async function saveFile(path: string, content: string): Promise<void> {
  await request<void>('/files/save', {
    method: 'POST',
    body: JSON.stringify({ path, content }),
  })
}

export async function readFile(path: string): Promise<string> {
  return requestText(`/files/content?path=${encodeURIComponent(path)}`)
}

export async function readFileBytes(path: string): Promise<ArrayBuffer> {
  const blob = await requestBlob(`/files/content?path=${encodeURIComponent(path)}`)
  return blob.arrayBuffer()
}

export async function readFileBytesConditional(
  path: string,
  etag?: string
): Promise<ConditionalResponse<ArrayBuffer>> {
  const response = await requestConditionalBlob(
    `/files/content?path=${encodeURIComponent(path)}`,
    etag
  )
  if (response.status === 'not-modified') return response
  return { ...response, data: await response.data.arrayBuffer() }
}

// ─── Dependency APIs ───────────────────────────────────────────────────────────

export async function getDependencies(todoId: string): Promise<DependenciesResponse> {
  return request<DependenciesResponse>(`/todos/${todoId}/dependencies`)
}

export async function setDependencies(todoId: string, data: SetDependenciesRequest): Promise<void> {
  await request(`/todos/${todoId}/dependencies`, {
    method: 'PUT',
    body: JSON.stringify(data),
  })
}

// ─── Session / Chat APIs ────────────────────────────────────────────────────

export async function listSessions(): Promise<SessionListResponse> {
  return request<SessionListResponse>('/session/list')
}

export async function cancelSession(sessionId: string): Promise<void> {
  await request('/session/cancel', {
    method: 'POST',
    body: JSON.stringify({ session_id: sessionId }),
  })
}

export async function createL2Session(
  group: string,
  workDir?: string,
  projectId?: string
): Promise<CreateL2SessionResponse> {
  return request<CreateL2SessionResponse>('/session/l2', {
    method: 'POST',
    body: JSON.stringify({ group, work_dir: workDir || '', project_id: projectId || '' }),
  })
}

export async function deleteL2Session(id: string): Promise<void> {
  await request(`/session/l2/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export async function rewindSession(sessionId: string, targetTs: string): Promise<void> {
  await request('/session/rewind', {
    method: 'POST',
    body: JSON.stringify({ session_id: sessionId, target_ts: targetTs }),
  })
}

export async function deleteSessionMessages(
  sessionId: string,
  targetTsList: string[]
): Promise<void> {
  await request('/session/delete', {
    method: 'POST',
    body: JSON.stringify({ session_id: sessionId, target_ts_list: targetTsList }),
  })
}

// sessionModelPath maps a session id to its model endpoint. "l1" keeps the
// single-session endpoint; L2 sessions carry their own metadata file.
function sessionModelPath(sessionId?: string): string {
  if (!sessionId || sessionId === 'l1') return '/session/model'
  const id = sessionId.startsWith('l2:') ? sessionId.slice(3) : sessionId
  return `/session/l2/${encodeURIComponent(id)}/model`
}

export async function getSessionModel(sessionId?: string): Promise<SessionModelState> {
  return request<SessionModelState>(sessionModelPath(sessionId))
}

export async function setSessionModel(
  sessionId: string | undefined,
  selection: SessionModelSelection,
  options: { confirmCacheLoss?: boolean } = {},
): Promise<SessionModelState> {
  return request<SessionModelState>(sessionModelPath(sessionId), {
    method: 'PUT',
    body: JSON.stringify(
      selection.harness ? { harness: selection.harness } : options.confirmCacheLoss ? { ...selection, confirm_cache_loss: true } : selection,
    ),
  })
}

/** Summarizes older context so a following model switch has little to re-read. */
export async function compactSession(sessionId: string): Promise<void> {
  await request('/session/compact', {
    method: 'POST',
    body: JSON.stringify({ session_id: sessionId }),
  })
}

export async function listL2Groups(): Promise<string[]> {
  const data = await request<{ groups: string[] }>('/session/groups')
  return data.groups ?? []
}

export async function fetchTranscript(
  sessionId: string,
  options: { before?: string; limit?: number } = {}
): Promise<TranscriptSnapshot> {
  const params = new URLSearchParams({ session_id: sessionId })
  if (options.before) params.set('before', options.before)
  if (options.limit) params.set('limit', String(options.limit))
  return request<TranscriptSnapshot>(`/session/transcript?${params.toString()}`)
}

export async function uploadFile(
  file: File,
  sessionId?: string
): Promise<{ name: string; path: string; size: number }> {
  const formData = new FormData()
  formData.append('file', file)
  if (sessionId) {
    formData.append('session_id', sessionId)
  }

  return requestForm<{ name: string; path: string; size: number }>('/session/upload', formData, {
    method: 'POST',
  })
}

export async function getSessionChanges(sessionId: string): Promise<ChangesResponse> {
  const id = sessionId.startsWith('l2:') ? sessionId.slice(3) : sessionId
  return request<ChangesResponse>(`/session/l2/${encodeURIComponent(id)}/changes`)
}

export async function getSessionChangeDiff(
  sessionId: string,
  path: string,
  expectedRevision: string
): Promise<FileChange> {
  const id = sessionId.startsWith('l2:') ? sessionId.slice(3) : sessionId
  const params = new URLSearchParams({ path, expected_revision: expectedRevision })
  return request<FileChange>(
    `/session/l2/${encodeURIComponent(id)}/changes/diff?${params.toString()}`
  )
}

// ─── Misc ────────────────────────────────────────────────────────────────────

export async function getHealthInfo(): Promise<{ status: string; work_dir?: string }> {
  return requestRootJson<{ status: string; work_dir?: string }>('/healthz', {
    waitForBackend: false,
  })
}

// ─── Stats APIs ───────────────────────────────────────────────────────────────

export interface TokenStat {
  period: string
  usage_type: string
  team_id: string
  model_name: string
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  cache_hit_tokens: number
  cache_miss_tokens: number
}

export interface RouterStat {
  period: string
  classification_source: string
  classification_level: string
  count: number
}

export async function getTokenStats(
  timeframe: string,
  teamId?: string,
  fromDate?: string,
  toDate?: string
): Promise<TokenStat[]> {
  const query = new URLSearchParams()
  query.append('timeframe', timeframe)
  if (teamId) query.append('team_id', teamId)
  if (fromDate) query.append('from', fromDate)
  if (toDate) query.append('to', toDate)
  return request<TokenStat[]>(`/stats/tokens?${query.toString()}`)
}

export async function getRouterStats(
  timeframe: string,
  teamId?: string,
  fromDate?: string,
  toDate?: string,
  signal?: AbortSignal
): Promise<RouterStat[]> {
  const query = new URLSearchParams()
  query.append('timeframe', timeframe)
  if (teamId) query.append('team_id', teamId)
  if (fromDate) query.append('from', fromDate)
  if (toDate) query.append('to', toDate)
  return request<RouterStat[]>(`/stats/router?${query.toString()}`, { signal })
}

export async function getStatTeams(): Promise<string[]> {
  return request<string[]>('/stats/teams')
}

export interface ClassifierStat {
  period: string
  ft_count: number
  llm_count: number
  llm_error_count: number
  agreed_count: number
  avg_ft_conf: number
  avg_llm_conf: number
  total_count: number
}

export async function getClassifierStats(
  timeframe: string,
  fromDate?: string,
  toDate?: string
): Promise<ClassifierStat[]> {
  const query = new URLSearchParams()
  query.append('timeframe', timeframe)
  if (fromDate) query.append('from', fromDate)
  if (toDate) query.append('to', toDate)
  return request<ClassifierStat[]>(`/stats/classifier?${query.toString()}`)
}

// ─── Slash commands ─────────────────────────────────────────────────────────────

export interface SlashCommandInfo {
  name: string
  aliases?: string[]
  usage: string
  summary: string
}

export async function listSlashCommands(channel = 'web'): Promise<SlashCommandInfo[]> {
  const res = await request<{ commands: SlashCommandInfo[] }>(`/commands?channel=${encodeURIComponent(channel)}`)
  return res.commands ?? []
}
