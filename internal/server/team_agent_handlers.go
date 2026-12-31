package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/drivers"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

type BuiltinTeamMemberResponse struct {
	Name     string `json:"name"`
	IsLeader bool   `json:"is_leader"`
}

type BuiltinTeamResponse struct {
	ID            string                         `json:"id"`
	Name          string                         `json:"name"`
	DisplayName   string                         `json:"display_name"`
	Description   string                         `json:"description"`
	Leader        string                         `json:"leader"`
	Members       []BuiltinTeamMemberResponse    `json:"members"`
	Status        store.BuiltinTeamInstallStatus `json:"status"`
	MissingAgents []string                       `json:"missing_agents"`
	Conflicts     []string                       `json:"conflicts"`
}

// ─── Response Types ─────────────────────────────────────────────────────────

// TeamResponse is the response for GET/POST/PUT /api/teams/{name}.
type TeamResponse struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Description      string          `json:"description"`
	SkillIDs         []string        `json:"skill_ids"`
	SkillsConfigured bool            `json:"skills_configured"`
	Agents           []AgentResponse `json:"agents,omitempty"`
	CreatedAt        string          `json:"created_at"`
	UpdatedAt        string          `json:"updated_at"`
}

// AgentResponse is the response for agent CRUD endpoints.
type AgentResponse struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Description     string            `json:"description"`
	TeamName        string            `json:"team_name"`
	IsLeader        bool              `json:"is_leader"`
	Model           string            `json:"model"`
	ReasoningEffort string            `json:"reasoning_effort,omitempty"`
	SystemPrompt    string            `json:"system_prompt"`
	MCPServers      []string          `json:"mcp_servers"`
	SkillIDs        []string          `json:"skill_ids"`
	Channels        map[string]string `json:"channels,omitempty"`
	NotifyChannel   string            `json:"notify_channel,omitempty"`
	Harness         *harness.Ref      `json:"harness,omitempty"`
	CreatedAt       string            `json:"created_at"`
	UpdatedAt       string            `json:"updated_at"`
}

// ─── Conversion Helpers ─────────────────────────────────────────────────────

// teamToResponse converts a store.Team to a TeamResponse.
func teamToResponse(t *store.Team, agents []AgentResponse) TeamResponse {
	return TeamResponse{
		ID:               t.ID,
		Name:             t.Name,
		Description:      t.Description,
		SkillIDs:         normalizedSkillIDs(t.SkillIDs),
		SkillsConfigured: t.SkillsConfigured,
		Agents:           agents,
		CreatedAt:        t.CreatedAt,
		UpdatedAt:        t.UpdatedAt,
	}
}

// agentToResponse converts a store.Agent to an AgentResponse.
func agentToResponse(a *store.Agent, skillIDs []string) AgentResponse {
	mcp := a.MCPServers
	if mcp == nil {
		mcp = []string{}
	}
	if skillIDs == nil {
		skillIDs = []string{}
	}
	return AgentResponse{
		ID:              a.ID,
		Name:            a.Name,
		Description:     a.Description,
		TeamName:        a.TeamName,
		IsLeader:        a.IsLeader,
		Model:           a.Model,
		ReasoningEffort: a.ReasoningEffort,
		SystemPrompt:    a.SystemPrompt,
		MCPServers:      mcp,
		SkillIDs:        skillIDs,
		Channels:        a.Channels,
		NotifyChannel:   a.NotifyChannel,
		Harness:         a.Harness.Clone(),
		CreatedAt:       a.CreatedAt,
		UpdatedAt:       a.UpdatedAt,
	}
}

func (m *Mux) teamSkillIDs(ctx context.Context, a *store.Agent) []string {
	if m.teamstore != nil && a.TeamName != "" {
		if team, err := m.teamstore.GetTeamByName(ctx, a.TeamName); err == nil && team.SkillsConfigured {
			return team.SkillIDs
		}
	}
	return []string{}
}

// ─── Team Handlers ──────────────────────────────────────────────────────────

func (m *Mux) handleListBuiltinTeams(w http.ResponseWriter, r *http.Request) {
	if m.teamstore == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "team store is not available"})
		return
	}
	views, err := m.teamstore.ListBuiltinTeamStatuses(r.Context())
	if err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	result := make([]BuiltinTeamResponse, 0, len(views))
	for _, view := range views {
		item := BuiltinTeamResponse{
			ID:            view.Spec.ID,
			Name:          view.Spec.Name,
			DisplayName:   view.Spec.DisplayName,
			Description:   view.Spec.Description,
			Status:        view.Status,
			MissingAgents: view.MissingAgents,
			Conflicts:     view.Conflicts,
			Members:       make([]BuiltinTeamMemberResponse, 0, len(view.Spec.Agents)),
		}
		for _, member := range view.Spec.Agents {
			item.Members = append(item.Members, BuiltinTeamMemberResponse{Name: member.Name, IsLeader: member.IsLeader})
			if member.IsLeader {
				item.Leader = member.Name
			}
		}
		result = append(result, item)
	}
	m.writeJSON(w, http.StatusOK, map[string]any{"teams": result})
}

func (m *Mux) handleInstallBuiltinTeams(w http.ResponseWriter, r *http.Request) {
	if m.teamstore == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "team store is not available"})
		return
	}
	if m.sessionMgr != nil {
		if sess := m.sessionMgr.Session(); sess != nil && !sess.Idle() {
			m.writeJSON(w, http.StatusConflict, map[string]string{
				"code":  "session_busy",
				"error": "the L1 session is busy",
			})
			return
		}
	}

	var req struct {
		TeamIDs []string `json:"team_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"code": "invalid_team_ids", "error": "invalid request"})
		return
	}
	results, err := m.teamstore.InstallBuiltinTeams(r.Context(), req.TeamIDs)
	if err != nil {
		status := http.StatusBadRequest
		code := "invalid_team_ids"
		if errors.Is(err, store.ErrBuiltinTeamConflict) {
			status = http.StatusConflict
			code = "builtin_team_conflict"
		}
		m.writeJSON(w, status, map[string]string{"code": code, "error": err.Error()})
		return
	}

	refreshed := true
	restartRequired := false
	if m.reloadTeamCatalog != nil {
		if err := m.reloadTeamCatalog(); err != nil {
			refreshed = false
			restartRequired = true
			if m.log != nil {
				m.log.Warn(logger.CatApp, "failed to reload runtime team catalog", "err", err.Error())
			}
		}
	}
	m.writeJSON(w, http.StatusCreated, map[string]any{
		"results":           results,
		"runtime_refreshed": refreshed,
		"restart_required":  restartRequired,
	})
}

// handleListTeams returns all teams and their agents.
// GET /api/teams
func (m *Mux) handleListTeams(w http.ResponseWriter, r *http.Request) {
	teams, err := m.teamstore.ListTeams(r.Context())
	if err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	result := make([]TeamInfoResponse, 0, len(teams))
	for _, t := range teams {
		agents, err := m.teamstore.ListAgentsByTeam(r.Context(), t.Name)
		if err != nil {
			m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		agtResp := make([]AgentTemplateResponse, 0, len(agents))
		for _, a := range agents {
			agtResp = append(agtResp, AgentTemplateResponse{
				ID:              a.ID,
				Name:            a.Name,
				Description:     a.Description,
				IsLeader:        a.IsLeader,
				Group:           a.TeamName,
				ModelID:         a.Model,
				ReasoningEffort: a.ReasoningEffort,
			})
		}
		result = append(result, TeamInfoResponse{
			ID:               t.ID,
			Name:             t.Name,
			Description:      t.Description,
			SkillIDs:         normalizedSkillIDs(t.SkillIDs),
			SkillsConfigured: t.SkillsConfigured,
			Agents:           agtResp,
			CreatedAt:        t.CreatedAt,
			UpdatedAt:        t.UpdatedAt,
		})
	}

	m.writeJSON(w, http.StatusOK, TeamListResponse{Teams: result})
}

func normalizedSkillIDs(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}

// createTeamRequest is the JSON body for POST /api/teams.
type createTeamRequest struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	SkillIDs    *[]string `json:"skill_ids,omitempty"`
}

// handleCreateTeam creates a new team.
// POST /api/teams
func (m *Mux) handleCreateTeam(w http.ResponseWriter, r *http.Request) {
	var req createTeamRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid request: %v", err)})
		return
	}
	if req.Name == "" {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}

	t := &store.Team{
		Name:        req.Name,
		Description: req.Description,
	}
	if req.SkillIDs != nil {
		t.SkillIDs = append([]string(nil), (*req.SkillIDs)...)
		t.SkillsConfigured = true
	}
	if err := m.teamstore.CreateTeam(r.Context(), t); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	m.writeJSON(w, http.StatusCreated, teamToResponse(t, nil))
}

// handleGetTeam returns a single team with its agents.
// GET /api/teams/{name}
func (m *Mux) handleGetTeam(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")

	t, err := m.teamstore.GetTeamByName(r.Context(), name)
	if err != nil {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	agents, err := m.teamstore.ListAgentsByTeam(r.Context(), name)
	if err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	agtResp := make([]AgentResponse, 0, len(agents))
	for i := range agents {
		agtResp = append(agtResp, agentToResponse(&agents[i], m.teamSkillIDs(r.Context(), &agents[i])))
	}
	m.writeJSON(w, http.StatusOK, teamToResponse(t, agtResp))
}

// updateTeamRequest is the JSON body for PUT /api/teams/{name}.
type updateTeamRequest struct {
	Description *string   `json:"description,omitempty"`
	SkillIDs    *[]string `json:"skill_ids,omitempty"`
}

// handleUpdateTeam updates an existing team.
// PUT /api/teams/{name}
func (m *Mux) handleUpdateTeam(w http.ResponseWriter, r *http.Request) {

	name := chi.URLParam(r, "name")

	// Fetch existing team first to preserve fields
	existing, err := m.teamstore.GetTeamByName(r.Context(), name)
	if err != nil {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}

	var req updateTeamRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid request: %v", err)})
		return
	}

	if req.Description != nil {
		existing.Description = *req.Description
	}
	if req.SkillIDs != nil {
		existing.SkillIDs = append([]string(nil), (*req.SkillIDs)...)
		existing.SkillsConfigured = true
	}

	if err := m.teamstore.UpdateTeam(r.Context(), name, existing); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	// Re-fetch to get updated timestamps
	updated, _ := m.teamstore.GetTeamByName(r.Context(), name)
	if updated == nil {
		updated = existing
	}

	// Rebuild prompt if callback is set
	m.maybeRebuildPrompt(w)

	m.writeJSON(w, http.StatusOK, teamToResponse(updated, nil))
}

// handleDeleteTeam removes a team by name.
// DELETE /api/teams/{name}
func (m *Mux) handleDeleteTeam(w http.ResponseWriter, r *http.Request) {

	name := chi.URLParam(r, "name")
	agents, err := m.teamstore.ListAgentsByTeam(r.Context(), name)
	if err != nil {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if len(agents) > 0 {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "team has agents; remove or reassign them before deleting the team"})
		return
	}
	if m.configSvc != nil && teamHasChannelBinding(m.configSvc.Get(), name) {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "team has channel bindings; unbind them before deleting the team"})
		return
	}
	if err := m.teamstore.DeleteTeam(r.Context(), name); err != nil {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}

	m.maybeRebuildPrompt(w)

	m.writeJSON(w, http.StatusOK, map[string]string{"deleted": name})
}

// ─── Agent Handlers ─────────────────────────────────────────────────────────

// handleListAgents returns all agents, optionally filtered by team.
// GET /api/agents?team=<name>
func (m *Mux) handleListAgents(w http.ResponseWriter, r *http.Request) {
	teamName := r.URL.Query().Get("team")

	var agents []store.Agent
	var err error
	if teamName != "" {
		agents, err = m.teamstore.ListAgentsByTeam(r.Context(), teamName)
	} else {
		agents, err = m.teamstore.ListAgents(r.Context())
	}
	if err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	result := make([]AgentResponse, 0, len(agents))
	for i := range agents {
		result = append(result, agentToResponse(&agents[i], m.teamSkillIDs(r.Context(), &agents[i])))
	}
	m.writeJSON(w, http.StatusOK, map[string]any{"agents": result})
}

// createAgentRequest is the JSON body for POST /api/agents.
type createAgentRequest struct {
	Name            string            `json:"name"`
	Description     string            `json:"description"`
	TeamName        string            `json:"team_name"`
	IsLeader        bool              `json:"is_leader"`
	Model           string            `json:"model"`
	ReasoningEffort string            `json:"reasoning_effort"`
	SystemPrompt    string            `json:"system_prompt"`
	MCPServers      []string          `json:"mcp_servers"`
	Channels        map[string]string `json:"channels,omitempty"`
	NotifyChannel   string            `json:"notify_channel,omitempty"`
	Harness         *harness.Ref      `json:"harness,omitempty"`
}

// handleCreateAgent creates a new agent.
// POST /api/agents
func (m *Mux) handleCreateAgent(w http.ResponseWriter, r *http.Request) {
	var req createAgentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid request: %v", err)})
		return
	}
	if req.Name == "" {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	if req.TeamName == "" {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "team_name is required"})
		return
	}
	req.Model, req.ReasoningEffort = config.NormalizeAgentModel(req.Model, req.ReasoningEffort)
	if err := errors.Join(m.validateAgentHarness(req.IsLeader, req.Harness),
		m.validateAgentModel(req.IsLeader && !req.Harness.Enabled(), req.Model, req.ReasoningEffort, "")); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	telegramBots, err := m.prepareTelegramBinding(r.Context(), req.Name, "", req.Channels["telegram"], req.TeamName)
	if err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	wecomBots, err := m.prepareWecomBinding(r.Context(), req.Name, "", req.Channels["wecom"], req.TeamName)
	if err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	a := &store.Agent{
		Name:            req.Name,
		Description:     req.Description,
		TeamName:        req.TeamName,
		IsLeader:        req.IsLeader,
		Model:           req.Model,
		ReasoningEffort: req.ReasoningEffort,
		SystemPrompt:    req.SystemPrompt,
		MCPServers:      req.MCPServers,
		Channels:        req.Channels,
		NotifyChannel:   req.NotifyChannel,
		Harness:         req.Harness.Clone(),
	}
	if err := m.teamstore.CreateAgent(r.Context(), a); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := m.saveBotBindings(telegramBots, wecomBots); err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	m.maybeRebuildPrompt(w)

	m.writeJSON(w, http.StatusCreated, agentToResponse(a, m.teamSkillIDs(r.Context(), a)))
}

// handleGetAgent returns a single agent by name.
// GET /api/agents/{name}
func (m *Mux) handleGetAgent(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")

	a, err := m.teamstore.GetAgentByName(r.Context(), name)
	if err != nil {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	m.writeJSON(w, http.StatusOK, agentToResponse(a, m.teamSkillIDs(r.Context(), a)))
}

// updateAgentRequest is the JSON body for PUT /api/agents/{name}.
type updateAgentRequest struct {
	Description     *string            `json:"description,omitempty"`
	TeamName        *string            `json:"team_name,omitempty"`
	IsLeader        *bool              `json:"is_leader,omitempty"`
	Model           *string            `json:"model,omitempty"`
	ReasoningEffort *string            `json:"reasoning_effort,omitempty"`
	SystemPrompt    *string            `json:"system_prompt,omitempty"`
	MCPServers      *[]string          `json:"mcp_servers,omitempty"`
	Channels        *map[string]string `json:"channels,omitempty"`
	NotifyChannel   *string            `json:"notify_channel,omitempty"`
	// Harness replaces the engine; an empty id selects the native one.
	Harness *harness.Ref `json:"harness,omitempty"`
}

// handleUpdateAgent updates an existing agent.
// PUT /api/agents/{name}
func (m *Mux) handleUpdateAgent(w http.ResponseWriter, r *http.Request) {

	name := chi.URLParam(r, "name")

	// Fetch existing agent first to preserve fields
	existing, err := m.teamstore.GetAgentByName(r.Context(), name)
	if err != nil {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	previous := *existing
	previous.Channels = cloneStringMap(existing.Channels)
	previous.MCPServers = append([]string(nil), existing.MCPServers...)

	var req updateAgentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid request: %v", err)})
		return
	}

	oldTelegramID := existing.Channels["telegram"]
	oldWecomID := existing.Channels["wecom"]
	if req.Description != nil {
		existing.Description = *req.Description
	}
	if req.TeamName != nil {
		existing.TeamName = *req.TeamName
	}
	if req.IsLeader != nil {
		existing.IsLeader = *req.IsLeader
	}
	if req.Model != nil {
		existing.Model = *req.Model
	}
	if req.ReasoningEffort != nil {
		existing.ReasoningEffort = *req.ReasoningEffort
	}
	if req.Harness != nil {
		existing.Harness = req.Harness.Clone()
		if err := m.validateAgentHarness(existing.IsLeader, existing.Harness); err != nil {
			m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	} else if !existing.IsLeader && previous.IsLeader {
		existing.Harness = nil // only a leader can run on one
	}
	// The model is checked only when this request touches it or the leader
	// role, so a partial update (e.g. a channel binding) of a leader saved
	// before models were configurable is not blocked.
	if req.Model != nil || req.ReasoningEffort != nil || req.IsLeader != nil || req.Harness != nil {
		existing.Model, existing.ReasoningEffort = config.NormalizeAgentModel(existing.Model, existing.ReasoningEffort)
		if err := m.validateAgentModel(existing.IsLeader && !existing.Harness.Enabled(), existing.Model, existing.ReasoningEffort, previous.Model); err != nil {
			m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	if req.SystemPrompt != nil {
		existing.SystemPrompt = *req.SystemPrompt
	}
	if req.MCPServers != nil {
		existing.MCPServers = *req.MCPServers
	}
	if req.Channels != nil {
		existing.Channels = *req.Channels
	}
	if req.NotifyChannel != nil {
		existing.NotifyChannel = *req.NotifyChannel
	}
	if req.Channels != nil && existing.NotifyChannel != "" {
		if _, ok := existing.Channels[existing.NotifyChannel]; !ok {
			existing.NotifyChannel = ""
		}
	}
	var telegramBots []config.TelegramBotConfig
	var wecomBots []config.WecomBotConfig
	if req.Channels != nil || req.TeamName != nil {
		telegramBots, err = m.prepareTelegramBinding(r.Context(), existing.Name, oldTelegramID, existing.Channels["telegram"], existing.TeamName)
		if err != nil {
			m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		wecomBots, err = m.prepareWecomBinding(r.Context(), existing.Name, oldWecomID, existing.Channels["wecom"], existing.TeamName)
		if err != nil {
			m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}

	}

	if err := m.teamstore.UpdateAgent(r.Context(), name, existing); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := m.saveBotBindings(telegramBots, wecomBots); err != nil {
		if rollbackErr := m.teamstore.UpdateAgent(r.Context(), name, &previous); rollbackErr != nil && m.log != nil {
			m.log.Warn(logger.CatConfig, "failed to roll back agent after channel binding save failure", "agent", name, "err", rollbackErr.Error())
		}
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	// Re-fetch to get updated timestamps
	updated, _ := m.teamstore.GetAgentByName(r.Context(), name)
	if updated == nil {
		updated = existing
	}

	m.maybeRebuildPrompt(w)

	m.writeJSON(w, http.StatusOK, agentToResponse(updated, m.teamSkillIDs(r.Context(), updated)))
}

// handleDeleteAgent removes an agent by name.
// DELETE /api/agents/{name}
func (m *Mux) handleDeleteAgent(w http.ResponseWriter, r *http.Request) {

	name := chi.URLParam(r, "name")
	if err := m.teamstore.DeleteAgent(r.Context(), name); err != nil {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}

	m.maybeRebuildPrompt(w)

	m.writeJSON(w, http.StatusOK, map[string]string{"deleted": name})
}

// validateAgentHarness checks the harness an agent selects. Its model and
// effort are the harness's own names, which only that program can judge.
func (m *Mux) validateAgentHarness(isLeader bool, ref *harness.Ref) error {
	chosen := ref.Clone()
	if chosen == nil {
		return nil
	}
	if !isLeader {
		return errors.New("only a team leader can run on a local harness")
	}
	_, err := drivers.Lookup(chosen.ID, m.harnessProgram(chosen.ID).Command)
	return err
}

// validateAgentModel checks an agent's model and reasoning effort against the
// live settings: a leader must configure a model, a member may inherit its
// leader's. On a harness a leader needs none either, so it is checked like a
// member. storedRef is the model saved before this request.
func (m *Mux) validateAgentModel(isLeader bool, ref, effort, storedRef string) error {
	if m.configSvc == nil {
		return nil
	}
	return config.ValidateAgentModel(m.configSvc.Get(), isLeader, ref, effort, storedRef)
}

// maybeRebuildPrompt triggers a prompt rebuild if the callback is set.
// Logs a warning on failure but does not fail the request.
func (m *Mux) maybeRebuildPrompt(w http.ResponseWriter) {
	if m.rebuildPrompt != nil {
		if err := m.rebuildPrompt(); err != nil {
			if m.log != nil {
				m.log.Warn(logger.CatApp, "failed to rebuild system prompt after team/agent change", "err", err.Error())
			}
		}
	}
}

func cloneStringMap(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}
	dst := make(map[string]string, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}
