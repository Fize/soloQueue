package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/session"
	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

// sessionModelView is the wire shape of a model selection. Empty fields mean
// "use the configured default model". ReasoningEfforts is the capability set the
// model declares; an empty ReasoningEffort means "not specified".
type sessionModelView struct {
	ProviderID       string   `json:"provider_id"`
	ModelID          string   `json:"model_id"`
	ReasoningEffort  string   `json:"reasoning_effort,omitempty"`
	ReasoningEfforts []string `json:"reasoning_efforts,omitempty"`
	Name             string   `json:"name,omitempty"`
}

// sessionModelResponse reports the stored selection and the model that will
// actually run the next turn. Source is "user" for a stored selection, else what
// auto mode resolves to: "leader" (the team leader's configured model),
// "leader_unavailable" (it is configured but missing or disabled, so the turn
// fails) or "default" (the configured default model). In a harness session
// Source is "harness" and only Harness is set: the choice is the harness's own.
type sessionModelResponse struct {
	Harness   *harnessView      `json:"harness,omitempty"`
	Selection *sessionModelView `json:"selection"`
	Effective *sessionModelView `json:"effective"`
	Source    string            `json:"source"`
}

type sessionModelRequest struct {
	Harness         *harness.Ref `json:"harness"`
	ProviderID      string       `json:"provider_id"`
	ModelID         string       `json:"model_id"`
	ReasoningEffort string       `json:"reasoning_effort"`
	// ConfirmCacheLoss acknowledges that the switch discards a live prefix cache.
	ConfirmCacheLoss bool `json:"confirm_cache_loss,omitempty"`
}

func (m *Mux) sessionModelResponseFor(sel session.ModelSelection) sessionModelResponse {
	return m.sessionModelResponseWithLeader(sel, "")
}

// sessionModelResponseWithLeader reports a session's model; group names the
// team of an L2 session, whose auto mode runs on the leader's model.
func (m *Mux) sessionModelResponseWithLeader(sel session.ModelSelection, group string) sessionModelResponse {
	if m.configSvc == nil {
		return sessionModelResponse{Source: "default"}
	}
	lookup := session.ModelLookupForConfig(m.configSvc)
	resp := sessionModelResponse{Source: "default"}

	if sel.IsAuto() {
		if group != "" {
			ref, effort := m.teamLeaderModel(group)
			route, configured, err := config.ResolveAgentModel(m.configSvc.Get(), ref, effort)
			if err != nil {
				resp.Source = "leader_unavailable"
				return resp
			}
			if configured {
				resp.Source = "leader"
				resp.Effective = &sessionModelView{
					ProviderID:       route.Model.ProviderID,
					ModelID:          route.Model.ID,
					ReasoningEffort:  route.Effort,
					ReasoningEfforts: route.Model.Thinking.ReasoningEfforts,
					Name:             route.Model.Name,
				}
				return resp
			}
		}
		if model := m.configSvc.DefaultModel(); model != nil {
			resp.Effective = &sessionModelView{
				ProviderID:       model.ProviderID,
				ModelID:          model.ID,
				ReasoningEfforts: model.Thinking.ReasoningEfforts,
				Name:             model.Name,
			}
		}
		return resp
	}

	resp.Selection = &sessionModelView{
		ProviderID:      sel.ProviderID,
		ModelID:         sel.ModelID,
		ReasoningEffort: sel.ReasoningEffort,
	}
	resp.Source = "user"
	if spec, ok := lookup(sel.ProviderID, sel.ModelID); ok {
		resp.Selection.ReasoningEfforts = spec.ReasoningEfforts
		resp.Effective = &sessionModelView{
			ProviderID:       spec.ProviderID,
			ModelID:          spec.APIModel,
			ReasoningEffort:  sel.ReasoningEffort,
			ReasoningEfforts: spec.ReasoningEfforts,
			Name:             spec.Name,
		}
	}
	return resp
}

// decodeSessionModelRequest reads and validates a model selection body.
func (m *Mux) decodeSessionModelRequest(r *http.Request) (session.ModelSelection, bool, error) {
	var req sessionModelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return session.ModelSelection{}, false, err
	}
	if req.Harness != nil {
		return session.ModelSelection{}, false, session.ErrHarnessSession
	}
	sel, err := session.NormalizeModelSelection(session.ModelSelection{
		ProviderID:      req.ProviderID,
		ModelID:         req.ModelID,
		ReasoningEffort: req.ReasoningEffort,
	}, session.ModelLookupForConfig(m.configSvc))
	if err != nil {
		return session.ModelSelection{}, false, err
	}
	return sel, req.ConfirmCacheLoss, nil
}

// writeCacheLoss answers a switch that needs the user's confirmation first.
func (m *Mux) writeCacheLoss(w http.ResponseWriter, loss *session.CacheLossError) {
	m.writeJSON(w, http.StatusConflict, map[string]any{
		"error": loss.Error(),
		"code":  "cache_loss",
		"cache": loss.Advice,
	})
}

// GET /api/session/model
func (m *Mux) handleGetSessionModel(w http.ResponseWriter, r *http.Request) {
	if m.configSvc == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "config service not available"})
		return
	}
	if m.sessionMgr == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "session manager not configured"})
		return
	}
	sess := m.sessionMgr.Session()
	if sess == nil {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": "no active session"})
		return
	}
	m.writeJSON(w, http.StatusOK, m.sessionModelResponseFor(sess.ModelSelection()))
}

// PUT /api/session/model
func (m *Mux) handleSetSessionModel(w http.ResponseWriter, r *http.Request) {
	if m.configSvc == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "config service not available"})
		return
	}
	if m.sessionMgr == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "session manager not configured"})
		return
	}
	sess := m.sessionMgr.Session()
	if sess == nil {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": "no active session"})
		return
	}
	sel, confirm, err := m.decodeSessionModelRequest(r)
	if err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := sess.ChangeModelSelection(sel, confirm); err != nil {
		if loss, ok := session.IsCacheLoss(err); ok {
			m.writeCacheLoss(w, loss)
			return
		}
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.writeJSON(w, http.StatusOK, m.sessionModelResponseFor(sess.ModelSelection()))
}

// l2SessionModelSelection resolves the stored selection of an L2 session,
// including one that was created but never activated: it has no meta.json yet,
// but it already exists and reports auto until a model is chosen.
func (m *Mux) l2SessionModelSelection(id string) (session.ModelSelection, bool) {
	if sess := m.activatedL2Session(id); sess != nil {
		return sess.ModelSelection(), true
	}
	if m.l2Store != nil {
		return m.l2Store.ModelSelection(id)
	}
	meta, err := session.LoadMeta(m.workDir, id)
	if err != nil {
		return session.ModelSelection{}, false
	}
	return meta.Model, true
}

// persistL2SessionModel stores a validated selection. A session that is not
// loaded keeps its choice on disk so the next activation picks it up.
func (m *Mux) persistL2SessionModel(id string, sel session.ModelSelection, confirm bool) error {
	if sess := m.activatedL2Session(id); sess != nil {
		return sess.ChangeModelSelection(sel, confirm)
	}
	if !confirm {
		if err := m.checkInactiveL2CacheLoss(id, sel); err != nil {
			return err
		}
	}
	if m.l2Store != nil {
		return m.l2Store.SetModelSelection(id, sel)
	}
	if _, err := session.LoadMeta(m.workDir, id); err != nil {
		return session.ErrL2SessionNotFound
	}
	return session.MergeAndSave(m.workDir, id, func(meta *session.SessionMeta) {
		meta.Model = sel
	})
}

// GET /api/session/l2/{id}/model
func (m *Mux) handleGetL2SessionModel(w http.ResponseWriter, r *http.Request) {
	if m.configSvc == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "config service not available"})
		return
	}
	id := strings.TrimPrefix(chi.URLParam(r, "id"), "l2:")
	if id == "" {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "session id is required"})
		return
	}
	if h := m.l2SessionHarness(id); h != nil {
		m.writeJSON(w, http.StatusOK, sessionModelResponse{Source: "harness", Harness: newHarnessView(h)})
		return
	}
	sel, ok := m.l2SessionModelSelection(id)
	if !ok {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return
	}
	m.writeJSON(w, http.StatusOK, m.sessionModelResponseWithLeader(sel, m.l2SessionGroup(id)))
}

// PUT /api/session/l2/{id}/model
func (m *Mux) handleSetL2SessionModel(w http.ResponseWriter, r *http.Request) {
	if m.configSvc == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "config service not available"})
		return
	}
	id := strings.TrimPrefix(chi.URLParam(r, "id"), "l2:")
	if id == "" {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "session id is required"})
		return
	}
	var err error
	var result *harness.Ref
	var sel session.ModelSelection
	if h := m.l2SessionHarness(id); h != nil {
		var req struct {
			Harness *harness.Ref `json:"harness"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			m.writeJSON(w, 400, map[string]string{"error": "invalid request"})
			return
		}
		if req.Harness == nil || (req.Harness.ID != "" && req.Harness.ID != h.ID) {
			err = session.ErrHarnessSession
		} else {
			h.Model, h.Effort = strings.TrimSpace(req.Harness.Model), strings.TrimSpace(req.Harness.Effort)
			if strings.ContainsAny(h.Model+h.Effort, "\x00\r\n") {
				m.writeJSON(w, 400, map[string]string{"error": "invalid CLI selection"})
				return
			}
			if m.l2Store != nil {
				err = m.l2Store.ChangeHarnessModel(id, *h)
			} else if _, e := session.LoadMeta(m.workDir, id); e != nil {
				err = session.ErrL2SessionNotFound
			} else {
				err = session.PersistHarnessModel(m.workDir, id, *h)
			}
			result = h
		}
	} else {
		var confirm bool
		sel, confirm, err = m.decodeSessionModelRequest(r)
		if err != nil {
			m.writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		err = m.persistL2SessionModel(id, sel, confirm)
	}
	if errors.Is(err, session.ErrSessionBusy) {
		m.writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	if err == nil && result != nil {
		m.writeJSON(w, 200, sessionModelResponse{Source: "harness", Harness: newHarnessView(result)})
		return
	}
	if err != nil {
		if loss, ok := session.IsCacheLoss(err); ok {
			m.writeCacheLoss(w, loss)
			return
		}
		if errors.Is(err, session.ErrL2SessionNotFound) {
			m.writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
			return
		}
		if errors.Is(err, session.ErrHarnessSession) {
			m.writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.writeJSON(w, http.StatusOK, m.sessionModelResponseWithLeader(sel, m.l2SessionGroup(id)))
}

// l2SessionGroup returns the team an L2 session belongs to, or "".
func (m *Mux) l2SessionGroup(id string) string {
	if m.l2Store != nil {
		if entry := m.l2Store.GetEntry(id); entry != nil {
			return entry.Group
		}
	}
	if meta, err := session.LoadMeta(m.workDir, id); err == nil && meta != nil {
		return meta.Group
	}
	return ""
}

// teamLeaderModel returns the model and effort the leader of group configures.
func (m *Mux) teamLeaderModel(group string) (ref, effort string) {
	if leader := m.teamLeader(group); leader != nil {
		return leader.Model, leader.ReasoningEffort
	}
	return "", ""
}

// teamLeader returns the leader of group, or nil.
func (m *Mux) teamLeader(group string) *store.Agent {
	if m.teamstore == nil || group == "" {
		return nil
	}
	agents, err := m.teamstore.ListAgentsByTeam(context.Background(), group)
	if err != nil {
		return nil
	}
	for i := range agents {
		if agents[i].IsLeader {
			return &agents[i]
		}
	}
	return nil
}

// l2SessionHarness returns the harness an L2 session runs on, or nil.
func (m *Mux) l2SessionHarness(id string) *harness.Ref {
	var selected *harness.Ref
	if leader := m.teamLeader(m.l2SessionGroup(id)); leader != nil {
		selected = leader.Harness
	}
	if h, err := session.ResolveHarness(m.workDir, id, selected); err == nil && h != nil {
		ref := h.Ref()
		return &ref
	}
	return nil
}

// l2AutoModelLookup resolves what auto mode runs on in an L2 session of group.
func (m *Mux) l2AutoModelLookup(group string) session.DefaultModelLookup {
	leader := session.LeaderModelLookupFor(m.configSvc, group, func() (string, string) {
		return m.teamLeaderModel(group)
	})
	return session.LeaderOrDefault(leader, session.DefaultModelLookupForConfig(m.configSvc))
}

func (m *Mux) activatedL2Session(id string) *session.Session {
	if m.l2Store == nil {
		return nil
	}
	return m.l2Store.GetActivated(id)
}

// checkInactiveL2CacheLoss applies the cache-loss rule to a session that is not
// loaded, from the call history its meta.json kept.
func (m *Mux) checkInactiveL2CacheLoss(id string, next session.ModelSelection) error {
	meta, err := session.LoadMeta(m.workDir, id)
	if err != nil || meta == nil || meta.LastCall == nil || m.configSvc == nil {
		return nil
	}
	advice := session.AssessModelSwitch(meta.LastCall, meta.Model, next,
		session.ModelLookupForConfig(m.configSvc), m.l2AutoModelLookup(m.l2SessionGroup(id)), time.Now())
	if advice.NeedsConfirmation() {
		return &session.CacheLossError{Advice: advice}
	}
	return nil
}
