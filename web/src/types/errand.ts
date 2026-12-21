// Errands (差事): work handed to agents. Mirrors internal/errand (docs/errands.md).

export type ErrandStatus =
  | 'inbox'
  | 'todo'
  | 'doing'
  | 'blocked'
  | 'waiting_user'
  | 'takeover'
  | 'paused'
  | 'split'
  | 'done'
  | 'cancelled'

export type ErrandActor = 'user' | 'dispatcher' | 'runner' | 'agent' | 'sync'

export interface Errand {
  id: string
  parent_id?: string
  title: string
  notes: string
  status: ErrandStatus
  priority: number
  due_at?: string
  project_id: string
  target_team: string
  session_id?: string
  base_ref?: string
  base_commit?: string
  branch?: string
  worktree_path?: string
  worktree_state: 'none' | 'ready' | 'removed'
  source: string
  external_id?: string
  external_url?: string
  source_state: string
  origin: 'user' | 'sync' | 'agent'
  lease_until?: string
  stall_count: number
  finished_at?: string
  last_synced_at?: string
  created_at: string
  updated_at: string
}

export interface ErrandEvent {
  id: string
  errand_id: string
  at: string
  actor: ErrandActor
  kind: string
  body: string
  run_id?: string
}

export interface CreateErrandRequest {
  title: string
  notes?: string
  priority?: number
  due_at?: string
  project_id?: string
  target_team?: string
  /** Queue right away; the errand stays in inbox when it cannot be queued. */
  status?: 'inbox' | 'todo'
}

export interface UpdateErrandRequest {
  title?: string
  notes?: string
  priority?: number
  /** null clears the due date. */
  due_at?: string | null
  project_id?: string
  target_team?: string
}

export interface ErrandSettings {
  enabled: boolean
  workHours: string[]
  workDays: string[]
  dispatchInterval: string
  maxParallel: number
  stallRounds: number
  cancelledWorktreeTtl: string
}

/** Payload of the `errand_updated` WebSocket message. */
export interface ErrandChange {
  id: string
  status?: ErrandStatus
  session_id?: string
  deleted?: boolean
}
