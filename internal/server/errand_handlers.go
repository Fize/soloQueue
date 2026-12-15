package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/errand"
)

// ─── Errands ─────────────────────────────────────────────────────────────

func (m *Mux) errandsAvailable(w http.ResponseWriter) bool {
	if m.errands == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "errands are not available"})
		return false
	}
	return true
}

// writeErrandError maps store errors to HTTP statuses.
func (m *Mux) writeErrandError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, errand.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, errand.ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, errand.ErrTransition):
		status = http.StatusConflict
	}
	m.writeJSON(w, status, map[string]string{"error": err.Error()})
}

// resolveErrandAssignment validates a project id and team name. Empty values
// pass through unchanged so an errand can stay unassigned in inbox.
func (m *Mux) resolveErrandAssignment(ctx context.Context, projectID, team string) (string, string, error) {
	projectID = strings.TrimSpace(projectID)
	team = strings.TrimSpace(team)
	if projectID != "" {
		p, err := m.errandDir.Project(ctx, projectID)
		if err != nil {
			return "", "", err
		}
		projectID = p.ID
	}
	if team != "" {
		name, err := m.errandDir.Team(ctx, team)
		if err != nil {
			return "", "", err
		}
		team = name
	}
	return projectID, team, nil
}

// GET /api/errands?status=todo,doing&project_id=...
func (m *Mux) handleListErrands(w http.ResponseWriter, r *http.Request) {
	if !m.errandsAvailable(w) {
		return
	}
	var f errand.ListFilter
	for _, raw := range strings.Split(r.URL.Query().Get("status"), ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		st := errand.Status(raw)
		if !st.Valid() {
			m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown status " + raw})
			return
		}
		f.Statuses = append(f.Statuses, st)
	}
	f.ProjectID = strings.TrimSpace(r.URL.Query().Get("project_id"))
	items, err := m.errands.List(r.Context(), f)
	if err != nil {
		m.writeErrandError(w, err)
		return
	}
	m.writeJSON(w, http.StatusOK, map[string]any{"errands": items})
}

type createErrandRequest struct {
	Title      string     `json:"title"`
	Notes      string     `json:"notes"`
	Priority   int        `json:"priority"`
	DueAt      *time.Time `json:"due_at"`
	ProjectID  string     `json:"project_id"`
	TargetTeam string     `json:"target_team"`
	// Status optionally queues the errand right away ("todo").
	Status string `json:"status"`
}

// POST /api/errands
func (m *Mux) handleCreateErrand(w http.ResponseWriter, r *http.Request) {
	if !m.errandsAvailable(w) {
		return
	}
	var req createErrandRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if req.Status != "" && req.Status != string(errand.StatusInbox) && req.Status != string(errand.StatusTodo) {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "a new errand starts in inbox or todo"})
		return
	}
	projectID, team, err := m.resolveErrandAssignment(r.Context(), req.ProjectID, req.TargetTeam)
	if err != nil {
		m.writeErrandError(w, err)
		return
	}
	e, err := m.errands.Create(r.Context(), errand.CreateInput{
		Title: req.Title, Notes: req.Notes, Priority: req.Priority, DueAt: req.DueAt,
		ProjectID: projectID, TargetTeam: team, Origin: errand.OriginUser,
	})
	if err != nil {
		m.writeErrandError(w, err)
		return
	}
	if req.Status == string(errand.StatusTodo) {
		queued, err := m.errands.Transition(r.Context(), e.ID, errand.StatusTodo, errand.ActorUser, "")
		if err != nil {
			// The errand exists in inbox; report why it could not be queued.
			m.writeJSON(w, http.StatusCreated, map[string]any{"errand": e, "warning": err.Error()})
			return
		}
		e = queued
	}
	m.writeJSON(w, http.StatusCreated, map[string]any{"errand": e})
}

// GET /api/errands/{id}
func (m *Mux) handleGetErrand(w http.ResponseWriter, r *http.Request) {
	if !m.errandsAvailable(w) {
		return
	}
	id := chi.URLParam(r, "id")
	e, err := m.errands.Get(r.Context(), id)
	if err != nil {
		m.writeErrandError(w, err)
		return
	}
	events, err := m.errands.ListEvents(r.Context(), id, 200)
	if err != nil {
		m.writeErrandError(w, err)
		return
	}
	m.writeJSON(w, http.StatusOK, map[string]any{"errand": e, "events": events})
}

// GET /api/errands/{id}/events
func (m *Mux) handleListErrandEvents(w http.ResponseWriter, r *http.Request) {
	if !m.errandsAvailable(w) {
		return
	}
	id := chi.URLParam(r, "id")
	if _, err := m.errands.Get(r.Context(), id); err != nil {
		m.writeErrandError(w, err)
		return
	}
	events, err := m.errands.ListEvents(r.Context(), id, 0)
	if err != nil {
		m.writeErrandError(w, err)
		return
	}
	m.writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

// updateErrandRequest uses raw messages so an explicit null clears due_at
// while an absent field leaves it alone.
type updateErrandRequest struct {
	Title      *string         `json:"title"`
	Notes      *string         `json:"notes"`
	Priority   *int            `json:"priority"`
	DueAt      json.RawMessage `json:"due_at"`
	ProjectID  *string         `json:"project_id"`
	TargetTeam *string         `json:"target_team"`
}

// PUT /api/errands/{id}
func (m *Mux) handleUpdateErrand(w http.ResponseWriter, r *http.Request) {
	if !m.errandsAvailable(w) {
		return
	}
	var req updateErrandRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	in := errand.UpdateInput{Title: req.Title, Notes: req.Notes, Priority: req.Priority}
	if len(req.DueAt) > 0 {
		var due *time.Time
		if !bytes.Equal(bytes.TrimSpace(req.DueAt), []byte("null")) {
			var t time.Time
			if err := json.Unmarshal(req.DueAt, &t); err != nil {
				m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "due_at must be an RFC3339 time or null"})
				return
			}
			due = &t
		}
		in.DueAt = &due
	}
	if req.ProjectID != nil || req.TargetTeam != nil {
		project, team := "", ""
		if req.ProjectID != nil {
			project = *req.ProjectID
		}
		if req.TargetTeam != nil {
			team = *req.TargetTeam
		}
		project, team, err := m.resolveErrandAssignment(r.Context(), project, team)
		if err != nil {
			m.writeErrandError(w, err)
			return
		}
		if req.ProjectID != nil {
			in.ProjectID = &project
		}
		if req.TargetTeam != nil {
			in.TargetTeam = &team
		}
	}
	e, err := m.errands.Update(r.Context(), chi.URLParam(r, "id"), in, errand.ActorUser)
	if err != nil {
		m.writeErrandError(w, err)
		return
	}
	m.writeJSON(w, http.StatusOK, map[string]any{"errand": e})
}

// POST /api/errands/{id}/status {"to": "paused", "note": "..."}
func (m *Mux) handleErrandStatus(w http.ResponseWriter, r *http.Request) {
	if !m.errandsAvailable(w) {
		return
	}
	var req struct {
		To   string `json:"to"`
		Note string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	e, err := m.errands.Transition(r.Context(), chi.URLParam(r, "id"), errand.Status(req.To), errand.ActorUser, req.Note)
	if err != nil {
		m.writeErrandError(w, err)
		return
	}
	m.writeJSON(w, http.StatusOK, map[string]any{"errand": e})
}

// POST /api/errands/{id}/comments {"body": "..."}
func (m *Mux) handleErrandComment(w http.ResponseWriter, r *http.Request) {
	if !m.errandsAvailable(w) {
		return
	}
	var req struct {
		Body string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	e, err := m.errands.Comment(r.Context(), chi.URLParam(r, "id"), errand.ActorUser, req.Body)
	if err != nil {
		m.writeErrandError(w, err)
		return
	}
	m.writeJSON(w, http.StatusOK, map[string]any{"errand": e})
}

// DELETE /api/errands/{id}
func (m *Mux) handleDeleteErrand(w http.ResponseWriter, r *http.Request) {
	if !m.errandsAvailable(w) {
		return
	}
	if err := m.errands.Delete(r.Context(), chi.URLParam(r, "id")); err != nil {
		m.writeErrandError(w, err)
		return
	}
	m.writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// GET /api/errands/settings
func (m *Mux) handleGetErrandSettings(w http.ResponseWriter, r *http.Request) {
	if m.configSvc == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "config service not available"})
		return
	}
	m.writeJSON(w, http.StatusOK, m.configSvc.Get().Errands.Normalized())
}

// PUT /api/errands/settings
func (m *Mux) handleUpdateErrandSettings(w http.ResponseWriter, r *http.Request) {
	if m.configSvc == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "config service not available"})
		return
	}
	var cfg config.ErrandsConfig
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if err := m.configSvc.UpdateErrands(cfg); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	m.triggerOnConfigChange()
	m.writeJSON(w, http.StatusOK, m.configSvc.Get().Errands.Normalized())
}
