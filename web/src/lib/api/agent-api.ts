import type {
  AgentProfile,
  AgentConfig,
  UpdateAgentProfileRequest,
  UpdateAgentConfigRequest,
  TeamListResponse,
  TeamResponse,
  AgentResponse,
  AgentListResponse,
  CreateTeamRequest,
  UpdateTeamRequest,
  CreateAgentRequest,
  UpdateAgentRequest,
  BuiltinTeamCatalogItem,
  InstallBuiltinTeamsResponse,
  Project,
  CronTask,
  CreateCronTaskRequest,
  UpdateCronTaskRequest,
  CronExecutionRecord,
  CronHistoryDetail,
  GlobalRuleFile,
  GlobalRuleContent,
  UserProfile,
  PersonaState,
  PersonaRefreshResult,
  UserProfileDraft,
  UserProfileDraftRequest,
  UserProfilePatchProposal,
  SaveUserProfileRequest,
  HarnessInfo,
  HarnessStatus,
} from "@/types";
import { request } from "./core";

// ─── Agent APIs ───────────────────────────────────────────────────────────────

export async function getAgentProfile(id: string): Promise<AgentProfile> {
  return request<AgentProfile>(`/agents/${id}/profile`);
}

export async function updateAgentProfile(
  id: string,
  data: UpdateAgentProfileRequest,
): Promise<AgentProfile> {
  return request<AgentProfile>(`/agents/${id}/profile`, {
    method: "PUT",
    body: JSON.stringify(data),
  });
}

export async function getAgentConfig(id: string): Promise<AgentConfig> {
  return request<AgentConfig>(`/agents/${id}/config`);
}

export async function updateAgentConfig(
  id: string,
  data: UpdateAgentConfigRequest,
): Promise<AgentConfig> {
  return request<AgentConfig>(`/agents/${id}/config`, {
    method: "PUT",
    body: JSON.stringify(data),
  });
}

export async function getTeams(): Promise<TeamListResponse> {
  return request<TeamListResponse>("/teams");
}

export async function getLiveAgents(): Promise<AgentListResponse> {
  return request<AgentListResponse>("/agents/live");
}

export async function listGlobalRules(): Promise<GlobalRuleFile[]> {
  return request<GlobalRuleFile[]>('/agents/l1/global-rules');
}

export async function getGlobalRule(filename: string): Promise<GlobalRuleContent> {
  return request<GlobalRuleContent>(`/agents/l1/global-rules/${encodeURIComponent(filename)}`);
}

export async function saveGlobalRule(filename: string, content: string): Promise<GlobalRuleFile> {
  return request<GlobalRuleFile>(`/agents/l1/global-rules/${encodeURIComponent(filename)}`, {
    method: 'PUT',
    body: JSON.stringify({ content }),
  });
}

export async function deleteGlobalRule(filename: string): Promise<void> {
  await request<void>(`/agents/l1/global-rules/${encodeURIComponent(filename)}`, {
    method: 'DELETE',
  });
}

/** Restores the previous version of learned.md (the assistant-maintained rules). */
export async function undoLearnedRules(): Promise<GlobalRuleContent> {
  return request<GlobalRuleContent>('/agents/l1/learned-rules/undo', { method: 'POST' });
}

// ─── L1 user profile (user.md) & Soul ──────────────────────────────────────

export async function getUserProfile(): Promise<UserProfile> {
  return request<UserProfile>('/agents/l1/user-profile');
}

export async function saveUserProfile(data: SaveUserProfileRequest): Promise<UserProfile> {
  return request<UserProfile>('/agents/l1/user-profile', {
    method: 'PUT',
    body: JSON.stringify(data),
  });
}

/** Drafts a profile without saving it. */
export async function draftUserProfile(data: UserProfileDraftRequest): Promise<UserProfileDraft> {
  return request<UserProfileDraft>('/agents/l1/user-profile/draft', {
    method: 'POST',
    body: JSON.stringify(data),
  });
}

/**
 * Proposes field-level changes without saving them. With empty text the
 * proposal is derived from long-term memory.
 */
export async function proposeUserProfilePatch(text = ''): Promise<UserProfilePatchProposal> {
  return request<UserProfilePatchProposal>('/agents/l1/user-profile/patch', {
    method: 'POST',
    body: JSON.stringify({ text }),
  });
}

export async function undoUserProfile(): Promise<UserProfile> {
  return request<UserProfile>('/agents/l1/user-profile/undo', { method: 'POST' });
}

/** Read-only view of what the assistant has inferred about the user. */
export async function getPersonaState(): Promise<PersonaState> {
  return request<PersonaState>('/agents/l1/persona-state');
}

/**
 * Runs the reflection now on the current conversation and recent memory instead
 * of waiting for the next compaction. Refused with a coded error when there is
 * nothing to learn from, when it ran moments ago, or when no model is usable.
 */
export async function refreshPersonaState(): Promise<PersonaRefreshResult> {
  return request<PersonaRefreshResult>('/agents/l1/persona-state/refresh', { method: 'POST' });
}

export async function resetPersonaState(): Promise<PersonaState> {
  return request<PersonaState>('/agents/l1/persona-state/reset', { method: 'POST' });
}

/** Restores the default style guidance; the assistant's current name is kept. */
export async function resetStyle(): Promise<AgentProfile> {
  return request<AgentProfile>('/agents/l1/style/reset', { method: 'POST' });
}

export async function resetSoul(): Promise<AgentProfile> {
  return request<AgentProfile>('/agents/l1/soul/reset', { method: 'POST' });
}

// ─── Team CRUD APIs ─────────────────────────────────────────────────────────

export async function listTeams(): Promise<TeamResponse[]> {
  const data = await request<{ teams: TeamResponse[] }>("/teams");
  return data.teams ?? [];
}

export async function getTeam(name: string): Promise<TeamResponse> {
  return request<TeamResponse>(`/teams/${encodeURIComponent(name)}`);
}

export async function createTeam(
  data: CreateTeamRequest,
): Promise<TeamResponse> {
  return request<TeamResponse>("/teams", {
    method: "POST",
    body: JSON.stringify(data),
  });
}

export async function updateTeam(
  name: string,
  data: UpdateTeamRequest,
): Promise<TeamResponse> {
  return request<TeamResponse>(`/teams/${encodeURIComponent(name)}`, {
    method: "PUT",
    body: JSON.stringify(data),
  });
}

export async function deleteTeam(name: string): Promise<void> {
  await request(`/teams/${encodeURIComponent(name)}`, { method: "DELETE" });
}

export async function listBuiltinTeams(): Promise<BuiltinTeamCatalogItem[]> {
  const data = await request<{ teams: BuiltinTeamCatalogItem[] }>("/builtin-teams");
  return data.teams ?? [];
}

export async function installBuiltinTeams(
  teamIds: string[],
): Promise<InstallBuiltinTeamsResponse> {
  return request<InstallBuiltinTeamsResponse>("/builtin-teams/install", {
    method: "POST",
    body: JSON.stringify({ team_ids: teamIds }),
  });
}

// ─── Agent CRUD APIs ────────────────────────────────────────────────────────

export async function listAgents(team?: string): Promise<AgentResponse[]> {
  const query = team ? `?team=${encodeURIComponent(team)}` : "";
  const data = await request<{ agents: AgentResponse[] }>(`/agents${query}`);
  return data.agents ?? [];
}

export async function getAgent(name: string): Promise<AgentResponse> {
  return request<AgentResponse>(`/agents/${encodeURIComponent(name)}`);
}

export async function createAgent(
  data: CreateAgentRequest,
): Promise<AgentResponse> {
  return request<AgentResponse>("/agents", {
    method: "POST",
    body: JSON.stringify(data),
  });
}

export async function updateAgent(
  name: string,
  data: UpdateAgentRequest,
): Promise<AgentResponse> {
  return request<AgentResponse>(`/agents/${encodeURIComponent(name)}`, {
    method: "PUT",
    body: JSON.stringify(data),
  });
}

export async function deleteAgent(name: string): Promise<void> {
  await request(`/agents/${encodeURIComponent(name)}`, { method: "DELETE" });
}

// ─── Project APIs ───────────────────────────────────────────────────────────

export async function listProjects(): Promise<Project[]> {
  const data = await request<{ projects: Project[] }>("/projects");
  return data.projects ?? [];
}

export async function getProject(id: string): Promise<Project> {
  return request<Project>(`/projects/${encodeURIComponent(id)}`);
}

export async function createProject(
  data: Omit<Project, "created_at" | "updated_at">,
): Promise<Project> {
  return request<Project>("/projects", {
    method: "POST",
    body: JSON.stringify(data),
  });
}

export async function updateProject(
  id: string,
  data: Partial<Omit<Project, "created_at" | "updated_at">>,
): Promise<Project> {
  return request<Project>(`/projects/${encodeURIComponent(id)}`, {
    method: "PUT",
    body: JSON.stringify(data),
  });
}

/** Deletes a project and every session in its directory; files are kept. */
export async function deleteProject(id: string): Promise<{ sessionsDeleted: number }> {
  const data = await request<{ sessions_deleted?: number }>(
    `/projects/${encodeURIComponent(id)}`,
    { method: "DELETE" },
  );
  return { sessionsDeleted: data?.sessions_deleted ?? 0 };
}

export async function getProjectBranches(projectId: string): Promise<string[]> {
  const data = await request<{ branches: string[] }>(
    `/projects/${encodeURIComponent(projectId)}/branches`,
  );
  return data.branches ?? [];
}

// ─── Cron Task APIs ──────────────────────────────────────────────────────────

export async function listCronTasks(): Promise<CronTask[]> {
  return request<CronTask[]>("/cron");
}

export async function createCronTask(
  data: CreateCronTaskRequest,
): Promise<CronTask> {
  return request<CronTask>("/cron", {
    method: "POST",
    body: JSON.stringify(data),
  });
}

export async function updateCronTask(
  id: string,
  data: UpdateCronTaskRequest,
): Promise<CronTask> {
  return request<CronTask>(`/cron/${id}`, {
    method: "PUT",
    body: JSON.stringify(data),
  });
}

export async function deleteCronTask(id: string): Promise<void> {
  await request(`/cron/${id}`, { method: "DELETE" });
}

// ─── Cron Execution History APIs ────────────────────────────────────────────

export async function listCronHistory(
  taskId: string,
  opts?: { limit?: number; offset?: number },
): Promise<CronExecutionRecord[]> {
  const params = new URLSearchParams();
  if (opts?.limit) params.set("limit", String(opts.limit));
  if (opts?.offset) params.set("offset", String(opts.offset));
  const qs = params.toString();
  return request<CronExecutionRecord[]>(`/cron/${taskId}/history${qs ? `?${qs}` : ""}`);
}

export async function getCronHistory(
  taskId: string,
  execId: string,
): Promise<CronHistoryDetail> {
  return request<CronHistoryDetail>(`/cron/${taskId}/history/${execId}`);
}

// ─── Local coding CLIs ──────────────────────────────────────────────────────

export async function listHarnesses(): Promise<HarnessInfo[]> {
  const data = await request<{ harnesses: HarnessInfo[] }>("/harnesses");
  return data.harnesses ?? [];
}

/** Starts the CLI to read its login and models. A good result is reused for a while unless `refresh` is set. */
const catalogs = new Map<string, { at: number; status: HarnessStatus }>()
const loading = new Map<string, Promise<HarnessStatus>>()

export async function checkHarness(id: string, refresh = false, session = '', model = ''): Promise<HarnessStatus> {
  const key = JSON.stringify([id, session])
  const cached = catalogs.get(key)
  const selected = cached?.status.models.find(m => m.id === model)
  if (!refresh && cached && Date.now() - cached.at < 600000 && (!model || (selected && selected.efforts !== null))) return cached.status
  const query = new URLSearchParams()
  if (refresh) query.set('refresh', '1')
  if (session) query.set('session', session)
  if (model) query.set('model', model)
  const url = `/harnesses/${encodeURIComponent(id)}/check` + (query.size ? '?' + query : '')
  const pending = loading.get(url)
  if (pending) return pending
  const task = request<HarnessStatus>(url, { method: "POST" }).then(status => {
    if (status.state === 'ready') {
      const previous = catalogs.get(key)
      if (!refresh && previous && previous.status.path === status.path && Date.now() - previous.at < 600000) {
        for (const m of status.models) {
          if (m.efforts === null) m.efforts = previous.status.models.find(old => old.id === m.id)?.efforts ?? null
        }
      }
      const oldest = catalogs.keys().next().value
      if (catalogs.size >= 64 && oldest !== undefined) catalogs.delete(oldest)
      catalogs.set(key, { at: Date.now(), status })
    }
    return status
  }).finally(() => loading.delete(url))
  loading.set(url, task)
  return task
}

export async function updateHarnessPath(id: string, path: string): Promise<void> {
  await request(`/harnesses/${encodeURIComponent(id)}`, { method: "PUT", body: JSON.stringify({ path }) });
  catalogs.clear()
}
