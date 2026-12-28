// ─── Agent Types ─────────────────────────────────────────────────────────────

export type AgentState = "idle" | "processing" | "stopping" | "stopped";

export interface AgentInfo {
  id: string;
  instance_id: string;
  name: string;
  state: AgentState;
  model_id: string;
  provider_id: string;
  /** Name of the local coding CLI the agent runs on; absent is the built-in engine. */
  engine?: string;
  group: string;
  is_leader: boolean;
  task_type: string;
  thinking_enabled?: boolean;
  reasoning_effort?: string;
  level_locked?: boolean;
  last_level?: string;
  error_count: number;
  last_error: string;
  pending_delegations: number;
  mailbox_high: number;
  mailbox_normal: number;
  is_qbot?: boolean;
  iteration?: number;
}

export interface SupervisorInfo {
  group: string;
  leader_id: string;
  children_ids: string[];
}

export interface AgentListResponse {
  agents: AgentInfo[];
  supervisors: SupervisorInfo[];
}

export interface AgentProfile {
  soul: string;
  style: string;
  rules: string;
  channels?: Record<string, string>;
  notify_channel?: string;
}

export interface AgentConfig {
  raw_config: string;
  system_prompt: string;
  name: string;
  description: string;
  model: string;
  group: string;
  is_leader: boolean;
  mcp_servers: string[];
}

export interface UpdateAgentProfileRequest {
  soul?: string;
  style?: string;
  rules?: string;
  channels?: Record<string, string> | null;
  notify_channel?: string | null;
}

export interface PersonaState {
  exists: boolean;
  familiarity?: string;
  humor?: string;
  patience?: string;
  tone?: string;
  because?: string;
  mood?: string;
  set_at?: string;
}

export interface PersonaRefreshResult extends PersonaState {
  /** What moved, e.g. "familiarity: 0.5 -> 0.6"; "no field changes" or "initialized" otherwise. */
  changed: string;
}

export interface UserProfile {
  content: string;
  hash: string;
  /** Recommended size in bytes: a reminder, never a limit. */
  budget_bytes: number;
  fields: string[];
  can_undo: boolean;
  ai_available: boolean;
}

export type UserProfilePatchOp = "replace" | "append" | "remove";

export interface UserProfilePatch {
  field: string;
  op: UserProfilePatchOp;
  old?: string;
  new?: string;
  /** Verbatim long-term memory quote that supports a memory-derived change. */
  source?: string;
}

export interface UserProfilePatchProposal {
  patches: UserProfilePatch[];
  base_hash: string;
  /** Profile size with every proposed change applied; compare with budget_bytes. */
  projected_bytes?: number;
  budget_bytes: number;
  /** "text" when the user described the change, "memory" when derived from long-term memory. */
  mode: "text" | "memory";
  /** "no_evidence": memory had nothing usable; "nothing_new": nothing recorded since the profile was last saved. */
  reason?: "no_evidence" | "nothing_new";
}

export interface UserProfileDraft {
  content: string;
  source: "llm" | "template";
}

export interface UserProfileDraftRequest {
  answers?: Record<string, string>;
  text?: string;
}

export interface SaveUserProfileRequest {
  content?: string;
  patches?: UserProfilePatch[];
  expected_hash?: string;
}

export interface GlobalRuleFile {
  filename: string;
  size: number;
  /** learned.md: maintained by the assistant through ManageRule. */
  managed?: boolean;
  can_undo?: boolean;
}

export interface GlobalRuleContent {
  filename: string;
  content: string;
}

export interface UpdateAgentConfigRequest {
  raw_config?: string;
  system_prompt?: string;
  channels?: Record<string, string> | null;
  notify_channel?: string | null;
}

export interface AgentTemplate {
  id: string;
  name: string;
  description: string;
  is_leader: boolean;
  group: string;
  /** Configured model as `provider:id`; empty when none is configured. */
  model_id: string;
  /** Reasoning effort for `model_id`; empty lets the provider decide. */
  reasoning_effort?: string;
}

export interface TeamInfo {
  name: string;
  description: string;
  skill_ids?: string[];
  skills_configured?: boolean;
  agents: AgentTemplate[];
}

export interface TeamListResponse {
  teams: TeamInfo[];
}

// ─── Runtime Types ───────────────────────────────────────────────────────────

export type Segment =
  | { type: "thinking"; text: string }
  | { type: "content"; text: string }
  | {
      type: "tool_call";
      call_id: string;
      name: string;
      args: string;
      agent_instance_id?: string;
      dispatch_id?: string;
      result: string;
      error: string;
      done: boolean;
      duration_ms: number;
    };

export interface AgentStreamState {
  agent_id: string;
  request_id?: string;
  dispatch_id?: string;
  processing: boolean;
  segments: Segment[];
  iteration: number;
  error?: string;
  started_at?: string;
}

export interface SessionRuntimeState {
  session_id: string;
	request_id?: string;
	agent_instance_id?: string;
      dispatch_id?: string;
	model_id?: string;
	provider_id?: string;
	task_type?: string;
  state: 'idle' | 'starting' | 'streaming' | 'delegating' | 'cancelling' | 'error';
  revision: number;
  ctxwin_used: number;
  ctxwin_limit: number;
  delegating: boolean;
  terminal_code?: string;
  error?: string;
  started_at?: string;
}

export interface RuntimeStatus {
  phase: string;
  prompt_tokens: number;
  output_tokens: number;
  cache_hit_tokens: number;
  cache_miss_tokens: number;
  context_pct: number;
  current_tokens: number;
  max_tokens: number;
  current_iter: number;
  content_deltas: number;
  active_delegations: number;
  total_agents: number;
  running_agents: number;
  idle_agents: number;
  total_errors: number;
  http_addr: string;
  agent_streams: Record<string, AgentStreamState>;
  sessions?: Record<string, SessionRuntimeState>;
}

// ─── Dependency Types ─────────────────────────────────────────────────────────

export interface DependenciesResponse {
  todo_id: string;
  depends_on: string[];
  blockers: string[];
}

export interface SetDependenciesRequest {
  depends_on: string[];
}

// ─── Team & Agent CRUD Types (DB-backed) ────────────────────────────────────

export interface TeamResponse {
  id: string;
  name: string;
  description: string;
  skill_ids: string[];
  skills_configured?: boolean;
  agents?: AgentResponse[];
  created_at: string;
  updated_at: string;
}

/** A local coding CLI with the model and effort chosen for it, in its own names. */
export interface HarnessRef {
  id: string;
  model?: string;
  effort?: string;
  /** Whether it may hand sub-tasks to other teams; absent means yes. */
  cross_team?: boolean;
}

export interface HarnessInfo {
  id: string;
  name: string;
  configured_path: string;
  /** Service variables that make the CLI bill an API account. */
  billing_env: string[];
  /** Runs on the generic ACP driver. */
  experimental?: boolean;
  /** Starts a CLI added in settings.yaml, where it is also changed. */
  command?: string[];
}

export interface HarnessModel {
  id: string;
  name: string;
  description?: string;
  current?: boolean;
  efforts?: string[] | null;
}

export interface HarnessStatus {
  state: 'ready' | 'not_installed' | 'not_signed_in' | 'failed';
  path?: string;
  version?: string;
  detail?: string;
  command?: string;
  models: HarnessModel[];
}

export interface AgentResponse {
  id: string;
  name: string;
  description: string;
  team_name: string;
  is_leader: boolean;
  /** Configured model as `provider:id`; empty inherits (member) or runs on the default (legacy leader). */
  model: string;
  reasoning_effort?: string;
  system_prompt: string;
  mcp_servers: string[];
  skill_ids: string[];
  channels?: Record<string, string>;
  notify_channel?: string;
  /** Local coding CLI a leader's work runs on; absent is the built-in engine. */
  harness?: HarnessRef;
  created_at: string;
  updated_at: string;
}

export interface CreateTeamRequest {
  name: string;
  description?: string;
  skill_ids?: string[];
}

export interface UpdateTeamRequest {
  description?: string;
  skill_ids?: string[];
}

export type BuiltinTeamInstallStatus =
  | 'available'
  | 'partial'
  | 'installed'
  | 'conflict';

export interface BuiltinTeamMember {
  name: string;
  is_leader: boolean;
}

export interface BuiltinTeamCatalogItem {
  id: string;
  name: string;
  display_name: string;
  description: string;
  leader: string;
  members: BuiltinTeamMember[];
  status: BuiltinTeamInstallStatus;
  missing_agents: string[];
  conflicts: string[];
}

export interface BuiltinTeamInstallResult {
  id: string;
  status: BuiltinTeamInstallStatus;
  created_team: boolean;
  created_agents: string[];
}

export interface InstallBuiltinTeamsResponse {
  results: BuiltinTeamInstallResult[];
  runtime_refreshed: boolean;
  restart_required: boolean;
}

export interface Project {
  id: string;
  name: string;
  path: string;
  description: string;
  /** Command run in every new errand worktree, e.g. "pnpm install". */
  worktree_setup?: string;
  created_at: string;
  updated_at: string;
}

export interface CreateAgentRequest {
  name: string;
  description?: string;
  team_name: string;
  is_leader?: boolean;
  model?: string;
  reasoning_effort?: string;
  system_prompt?: string;
  mcp_servers?: string[];
  channels?: Record<string, string>;
  notify_channel?: string;
  /** An empty id selects the built-in engine. */
  harness?: HarnessRef;
}

export interface UpdateAgentRequest {
  description?: string;
  team_name?: string;
  is_leader?: boolean;
  model?: string;
  reasoning_effort?: string;
  system_prompt?: string;
  mcp_servers?: string[];
  channels?: Record<string, string> | null;
  notify_channel?: string | null;
  /** An empty id selects the built-in engine. */
  harness?: HarnessRef;
}
