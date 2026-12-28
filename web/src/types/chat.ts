// ─── WebSocket Message Types ────────────────────────────────────────────────

import type { HarnessRef } from './agent'
import type { RuntimeStatus, AgentListResponse } from './agent'
import type { ErrandChange } from './errand'
import type {
  MessageSource,
  ClientSubscribe,
  ClientUnsubscribe,
  WSChatAck,
  WSCommandResult,
  WSFramesMessage,
  WSResyncRequired,
} from './transcript'

export interface WSStateMessage {
  type: "state";
  runtime?: RuntimeStatus;
  agents?: AgentListResponse;
}

export interface WSCancelConfirmed {
  type: "chat_cancel_confirmed";
  request_id: string;
  session_id: string;
}

export interface WSConnected {
  type: "connected";
}

export interface WSPong {
  type: "pong";
}

// ─── Desktop Notification ────────────────────────────────────────────────────

export interface NotificationPayload {
  category: string;   // "cron", "system", "agent", ...
  level:    "info" | "success" | "warning" | "error";
  title:    string;
  body:     string;
  /** Optional i18n code; the client renders its own localized body. */
  code?:    string;
  /** Untranslated technical detail used as a {{detail}} variable. */
  detail?:  string;
  timestamp: string;  // ISO8601
}

export interface WSNotificationMessage {
  type: "notification";
  notification: NotificationPayload;
}

/** An errand changed; the client refetches what it shows. */
export interface WSErrandUpdated {
  type: "errand_updated";
  errand: ErrandChange;
}

/** A preview was added, removed or changed state; the client refetches the list. */
export interface WSPreviewsUpdated {
  type: "previews_updated";
}

export interface CompactionStatus {
  id: string;
  status: "running" | "completed" | "failed" | "interrupted";
  reason?: string;
  started_at: string;
  finished_at?: string;
  error?: string;
  /** Browser-only deadline; history snapshots must never create an error notice. */
  noticeExpiresAt?: number;
  /** Browser-only ownership for suppressing the matching /compact error message. */
  requestId?: string;
}

/**
 * Messages the server sends. The conversation itself arrives only as ordered
 * transcript frames; every other message is runtime state or a reply to this
 * client.
 */
export type WSMessage =
  | WSFramesMessage
  | WSResyncRequired
  | WSChatAck
  | WSCommandResult
  | WSCancelConfirmed
  | WSStateMessage
  | WSNotificationMessage
  | WSErrandUpdated
  | WSPreviewsUpdated
  | WSConnected
  | WSPong;

// Client → server messages
export interface ClientChatSend {
  type: "chat_send";
  request_id: string;
  session_id: string;
  prompt: string;
  files?: { name: string; path: string }[];
  design_mode?: boolean;
  selected_element?: any;
  active_design_file?: string;
  has_drawings?: boolean;
}

export interface ClientChatCancel {
  type: "chat_cancel";
  request_id: string;
  session_id: string;
}

export type ClientMessage =
  | ClientChatSend
  | ClientChatCancel
  | ClientSubscribe
  | ClientUnsubscribe;

// ─── Chat Types ────────────────────────────────────────────────────────────

export interface ChatSession {
  id: string;
  type: "l1" | "l2";
  name: string;
  group?: string;
  agent_name?: string;
  agent_instance_id?: string;
  project_path?: string;
  /** Project checkout of an errand session whose worktree exists; the file panel can switch to it. */
  checkout_path?: string;
  /** Registered project the session belongs to; the path is the fallback. */
  project_id?: string;
  design_dir?: string;
  createdAt: string;
  /** Last conversation activity. Server-provided; absent on legacy payloads. */
  last_active_at?: string;
  /** True for a client-side placeholder that no server session backs yet. */
  draft?: boolean;
  /**
   * Placeholder only: the model chosen in the composer before the session
   * exists. It is applied when the first message creates the real session; a
   * server session always reports its model through the session model API.
   */
  model?: SessionModelSelection;
  ctxwin_used?: number;
  ctxwin_limit?: number;
  usage?: SessionUsage;
  plans?: string[];
}

export interface SessionModelSelection {
  harness?: HarnessRef;
  provider_id: string;
  model_id: string;
  reasoning_effort?: string;
}

export interface SessionModelView {
  provider_id: string;
  model_id: string;
  reasoning_effort?: string;
  /** Effective efforts for this model, in declaration order. Empty when thinking is off. */
  reasoning_efforts?: string[];
  name?: string;
}

/** What switching away from the current model would cost in prefix cache. */
export interface CacheAdvice {
  state: 'none' | 'cold' | 'partial' | 'warm';
  /** Display name of the model the conversation cache was built by. */
  model?: string;
}

export interface SessionModelState {
  /** Set, with nothing else, when the session runs on a local coding CLI. */
  harness?: HarnessRef;
  selection: SessionModelView | null;
  effective: SessionModelView | null;
  /**
   * `user`: a stored selection. Otherwise what auto mode runs on: `leader` (the
   * team leader's configured model), `leader_unavailable` (configured but missing
   * or disabled, so turns fail) or `default` (the configured default model).
   * `harness`: see `harness`.
   */
  source: 'harness' | 'user' | 'default' | 'leader' | 'leader_unavailable';
}

export interface SessionUsage {
  current_segment: number;
  lifetime: SessionUsageTotals;
  segments?: Array<{ index: number; totals: SessionUsageTotals }>;
}

export interface SessionUsageTotals {
  input_tokens: number;
  output_tokens: number;
  total_tokens: number;
  cache_hit_tokens: number;
  cache_miss_tokens: number;
  cache_input_tokens: number;
}

export interface ChatRouteInfo {
  requestId: string;
  sessionId: string;
  taskLevel: string;
  modelId: string;
  providerId?: string;
  agentInstanceId?: string;
}

/** Speed figures of one assistant iteration inside a bubble. */
export interface IterationSpeed {
  /** Item id; stable across re-renders. */
  id: string
  /** Final figures from the backend (absent while the iteration streams). */
  ttftMs?: number
  genMs?: number
  completionTokens?: number
  /** Live estimate inputs, used until the final figures arrive. */
  startedAt?: string
  estimatedTokens?: number
}

export interface ChatMessage {
  queued?: boolean;
  queueError?: boolean;
  queueCancelled?: boolean;
  queuedImageCount?: number;
  id: string;
  /** Stable backend request ownership used to reconcile history with live frames. */
  requestId?: string;
  /** Page-lifetime worked preferences carried through history hydration; never persisted. */
  workedStateKeys?: Record<string, string>;
  role: "user" | "assistant";
  /** Origin of a user message; absent on legacy rows and command echoes. */
  source?: MessageSource;
  segments: ChatSegment[];
  timestamp: string;
  files?: { name: string; path: string }[];
  /** The owning request is still producing output for this bubble. */
  running?: boolean;
  /** The request resumed after other items; this bubble continues its reply. */
  continuation?: boolean;
  /** One entry per assistant iteration that produced output. */
  speeds?: IterationSpeed[];
}

/**
 * Payload of the composer's `fill-chat-input` event: a rewound message's text
 * together with the attachments it was sent with, so the image is not lost.
 */
export interface RewindFillDetail {
  text: string;
  files: { name: string; path: string }[];
}

export type ChatSegment =
  | {
      type: "thinking";
      text: string;
      /** Reasoning tokens the model spent in this round, when the provider reported them. */
      reasoningTokens?: number;
    }
  | { type: "content"; text: string }
  | { type: "compact"; text: string }
  | {
      type: "tool_call";
      callId: string;
      name: string;
      args: string;
      result?: string;
      error?: string;
      durationMs?: number;
      finishedAt?: string;
      iterationId?: string;
      done: boolean;
      agentInstanceId?: string;
      dispatchId?: string;
    }
  | {
      type: "delegation";
      agentName: string;
      task: string;
      status: "running" | "completed" | "failed" | "cancelled";
      durationMs?: number;
      resultContent?: string;
    }
  | { type: "error"; text: string };

export interface SessionListResponse {
  sessions: ChatSession[];
}

export interface CreateL2SessionResponse {
  id: string;
  name: string;
  group: string;
  agent_name: string;
  project_path?: string;
  project_id?: string;
  design_dir?: string;
  created_at: string;
  plans?: string[];
}

// ─── Session Changes / Diff Types ───────────────────────────────────────────

export interface DiffLine {
  type: "add" | "del" | "ctx";
  content: string;
  old_num?: number;
  new_num?: number;
}

export interface DiffHunk {
  old_start: number;
  old_lines: number;
  new_start: number;
  new_lines: number;
  lines: DiffLine[];
}

export interface FileChange {
  path: string;
  status: "added" | "modified" | "deleted" | "renamed";
  old_path?: string;
  additions: number;
  deletions: number;
  binary: boolean;
  size_bytes?: number;
  revision: string;
  hunks?: DiffHunk[];
}

export interface ChangesResponse {
  changes: FileChange[];
  total_additions: number;
  total_deletions: number;
  is_git_repo: boolean;
  base_ref?: string;
  plans?: string[];
}
