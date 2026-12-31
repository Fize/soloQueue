package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/prompt"
	"github.com/xiaobaitu/soloqueue/internal/session"
)

// ErrProfileLLMUnavailable is returned by a ProfileLLM when no fast model is configured.
var ErrProfileLLMUnavailable = errors.New("fast model is not configured")

// ProfileLLM runs one short, non-streaming completion on the fast model.
type ProfileLLM func(ctx context.Context, system, user string) (string, error)

// WithProfileLLM sets the model used to draft and update the user profile.
func WithProfileLLM(fn ProfileLLM) MuxOption {
	return func(m *Mux) { m.profileLLM = fn }
}

// ProfileEvidence returns long-term memory entries that may concern the user,
// limited to those recorded after since. A zero since means no limit. It
// returns nothing when long-term memory is not configured.
type ProfileEvidence func(ctx context.Context, since time.Time) ([]prompt.ProfileEvidenceItem, error)

// WithProfileEvidence sets the long-term memory source for profile updates.
func WithProfileEvidence(fn ProfileEvidence) MuxOption {
	return func(m *Mux) { m.profileEvidence = fn }
}

const profileLLMTimeout = 30 * time.Second

// maxProfileEvidence bounds how many memory entries are shown to the model.
const maxProfileEvidence = 24

func (m *Mux) promptConfig() *prompt.PromptConfig {
	return &prompt.PromptConfig{
		RolesDir:  filepath.Join(m.workDir, "persona", "roles"),
		GlobalDir: filepath.Join(m.workDir, "persona", "global"),
	}
}

// writeProfileContentError reports why content cannot be saved. Only content
// that looks like a secret is refused; size is a reminder, never a reason.
func (m *Mux) writeProfileContentError(w http.ResponseWriter, err error) {
	body := map[string]any{"error": err.Error()}
	if errors.Is(err, prompt.ErrSensitiveContent) {
		body["code"] = "sensitive"
	}
	m.writeJSON(w, http.StatusUnprocessableEntity, body)
}

func (m *Mux) rebuildAfterProfileChange() {
	if m.rebuildPrompt == nil {
		return
	}
	if err := m.rebuildPrompt(); err != nil {
		m.log.Warn(logger.CatApp, "failed to rebuild system prompt after profile update", "err", err.Error())
	}
}

// UserProfileResponse describes the current user.md.
type UserProfileResponse struct {
	Content string `json:"content"`
	Hash    string `json:"hash"`
	// BudgetBytes is the recommended size; it is a reminder, not a limit.
	BudgetBytes int      `json:"budget_bytes"`
	Fields      []string `json:"fields"`
	CanUndo     bool     `json:"can_undo"`
	AIAvailable bool     `json:"ai_available"`
}

func (m *Mux) userProfileResponse(cfg *prompt.PromptConfig) UserProfileResponse {
	content := cfg.ReadUserProfile()
	return UserProfileResponse{
		Content:     content,
		Hash:        prompt.ProfileHash(content),
		BudgetBytes: prompt.UserProfileBudgetBytes,
		Fields:      prompt.UserProfileFields,
		CanUndo:     cfg.CanUndoUserProfile(),
		AIAvailable: m.profileLLM != nil,
	}
}

// GET /api/agents/l1/user-profile
func (m *Mux) handleGetUserProfile(w http.ResponseWriter, r *http.Request) {
	m.writeJSON(w, http.StatusOK, m.userProfileResponse(m.promptConfig()))
}

// UpdateUserProfileRequest is the body of PUT /api/agents/l1/user-profile.
// Exactly one of Content (direct edit) or Patches (accepted AI changes) is set.
type UpdateUserProfileRequest struct {
	Content      *string               `json:"content,omitempty"`
	Patches      []prompt.ProfilePatch `json:"patches,omitempty"`
	ExpectedHash *string               `json:"expected_hash,omitempty"`
}

// PUT /api/agents/l1/user-profile
func (m *Mux) handleUpdateUserProfile(w http.ResponseWriter, r *http.Request) {
	var req UpdateUserProfileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if (req.Content == nil) == (len(req.Patches) == 0) {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "provide exactly one of content or patches"})
		return
	}
	cfg := m.promptConfig()
	current := cfg.ReadUserProfile()
	if req.ExpectedHash != nil && *req.ExpectedHash != prompt.ProfileHash(current) {
		m.writeJSON(w, http.StatusConflict, map[string]string{"error": "user profile changed; reload and retry", "hash": prompt.ProfileHash(current)})
		return
	}

	next := ""
	if req.Content != nil {
		next = *req.Content
	} else {
		var err error
		if next, err = prompt.ApplyProfilePatches(current, req.Patches); err != nil {
			m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	if err := prompt.CheckUserProfile(next); err != nil {
		m.writeProfileContentError(w, err)
		return
	}
	if err := cfg.SaveUserProfile(next); err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.rebuildAfterProfileChange()
	m.writeJSON(w, http.StatusOK, m.userProfileResponse(cfg))
}

// DraftUserProfileRequest is the body of POST /api/agents/l1/user-profile/draft.
type DraftUserProfileRequest struct {
	Answers map[string]string `json:"answers,omitempty"`
	Text    string            `json:"text,omitempty"`
}

// DraftUserProfileResponse is an unsaved draft.
type DraftUserProfileResponse struct {
	Content string `json:"content"`
	Source  string `json:"source"` // "llm" or "template"
}

// POST /api/agents/l1/user-profile/draft — never writes to disk.
func (m *Mux) handleDraftUserProfile(w http.ResponseWriter, r *http.Request) {
	var req DraftUserProfileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	hasInput := strings.TrimSpace(req.Text) != ""
	for _, v := range req.Answers {
		hasInput = hasInput || strings.TrimSpace(v) != ""
	}
	if !hasInput {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "provide answers or text"})
		return
	}

	draft, source := "", "template"
	if m.profileLLM != nil {
		ctx, cancel := context.WithTimeout(r.Context(), profileLLMTimeout)
		reply, err := m.profileLLM(ctx, prompt.UserProfileDraftSystem(), prompt.UserProfileDraftUser(req.Answers, req.Text))
		cancel()
		if err == nil {
			if fields, perr := prompt.ParseDraftFields(reply); perr == nil && len(fields) > 0 {
				draft, source = prompt.RenderUserProfile(fields, ""), "llm"
			}
		}
	}
	if draft == "" {
		draft = prompt.ProfileFromAnswers(req.Answers, req.Text)
	}
	if err := prompt.CheckUserProfile(draft); err != nil {
		m.writeProfileContentError(w, err)
		return
	}
	m.writeJSON(w, http.StatusOK, DraftUserProfileResponse{Content: draft, Source: source})
}

// PatchUserProfileRequest is the body of POST /api/agents/l1/user-profile/patch.
// Text is optional: without it the proposal is derived from long-term memory.
type PatchUserProfileRequest struct {
	Text string `json:"text,omitempty"`
}

// PatchUserProfileResponse lists proposed changes; nothing is written.
type PatchUserProfileResponse struct {
	Patches  []prompt.ProfilePatch `json:"patches"`
	BaseHash string                `json:"base_hash"`
	// ProjectedBytes is the profile size with every proposed change applied and
	// BudgetBytes the recommended size, so the UI can remind the user. Nothing
	// is refused for being long.
	ProjectedBytes int `json:"projected_bytes,omitempty"`
	BudgetBytes    int `json:"budget_bytes"`
	// Mode is "text" when the user described the change and "memory" when it
	// was derived from long-term memory.
	Mode string `json:"mode"`
	// Reason explains an empty result: "no_evidence" when memory had nothing
	// usable, "nothing_new" when it had nothing recorded since the profile was
	// last saved.
	Reason string `json:"reason,omitempty"`
}

// profileModTime is when user.md was last saved, or the zero time when there is
// no profile content yet, in which case every memory is new to it.
func profileModTime(cfg *prompt.PromptConfig, content string) time.Time {
	if strings.TrimSpace(content) == "" {
		return time.Time{}
	}
	info, err := os.Stat(cfg.UserProfilePath())
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// POST /api/agents/l1/user-profile/patch
func (m *Mux) handlePatchUserProfile(w http.ResponseWriter, r *http.Request) {
	var req PatchUserProfileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if m.profileLLM == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "ai_unavailable"})
		return
	}
	cfg := m.promptConfig()
	current := cfg.ReadUserProfile()
	text := strings.TrimSpace(req.Text)
	resp := PatchUserProfileResponse{Patches: []prompt.ProfilePatch{}, BaseHash: prompt.ProfileHash(current), BudgetBytes: prompt.UserProfileBudgetBytes, Mode: "text"}

	ctx, cancel := context.WithTimeout(r.Context(), profileLLMTimeout)
	defer cancel()

	system, user := prompt.UserProfilePatchSystem(), prompt.UserProfilePatchUser(current, text)
	var evidence []prompt.ProfileEvidenceItem
	if text == "" {
		resp.Mode = "memory"
		// Memories recorded before the profile was last saved are assumed to be
		// reflected in it already (or deliberately declined), so only newer ones
		// are offered.
		since := profileModTime(cfg, current)
		if m.profileEvidence != nil {
			var err error
			if evidence, err = m.profileEvidence(ctx, since); err != nil && len(evidence) == 0 {
				m.writeJSON(w, http.StatusBadGateway, map[string]string{"error": "memory_unavailable"})
				return
			}
		}
		if len(evidence) > maxProfileEvidence {
			evidence = evidence[:maxProfileEvidence]
		}
		if len(evidence) == 0 {
			resp.Reason = "no_evidence"
			if !since.IsZero() {
				resp.Reason = "nothing_new"
			}
			m.writeJSON(w, http.StatusOK, resp)
			return
		}
		system, user = prompt.UserProfileMemorySystem(), prompt.UserProfileMemoryUser(current, evidence)
	}

	reply, err := m.profileLLM(ctx, system, user)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, ErrProfileLLMUnavailable) {
			status = http.StatusServiceUnavailable
		}
		m.writeJSON(w, status, map[string]string{"error": "ai_unavailable"})
		return
	}
	patches, err := prompt.ParsePatches(reply)
	if err != nil {
		m.writeJSON(w, http.StatusBadGateway, map[string]string{"error": "ai returned an unusable answer"})
		return
	}
	if resp.Mode == "memory" {
		patches = prompt.GroundPatches(patches, evidence)
	}
	if len(patches) > 0 {
		// Dry run so the user is never offered changes that cannot be applied.
		next, err := prompt.ApplyProfilePatches(current, patches)
		if err == nil {
			err = prompt.CheckUserProfile(next)
		}
		if err != nil {
			m.writeProfileContentError(w, err)
			return
		}
		resp.Patches = patches
		resp.ProjectedBytes = len(next)
	}
	m.writeJSON(w, http.StatusOK, resp)
}

// POST /api/agents/l1/user-profile/undo
func (m *Mux) handleUndoUserProfile(w http.ResponseWriter, r *http.Request) {
	cfg := m.promptConfig()
	if _, err := cfg.UndoUserProfile(); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, prompt.ErrNoUserProfileHistory) {
			status = http.StatusConflict
		}
		m.writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	m.rebuildAfterProfileChange()
	m.writeJSON(w, http.StatusOK, m.userProfileResponse(cfg))
}

// POST /api/agents/l1/learned-rules/undo restores the previous learned.md.
func (m *Mux) handleUndoLearnedRules(w http.ResponseWriter, r *http.Request) {
	cfg := m.promptConfig()
	content, err := cfg.UndoLearnedRules()
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, prompt.ErrNoLearnedRuleHistory) {
			status = http.StatusConflict
		}
		m.writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	m.rebuildAfterProfileChange()
	m.writeJSON(w, http.StatusOK, map[string]any{
		"filename": prompt.LearnedRulesFile,
		"content":  content,
		"can_undo": cfg.CanUndoLearnedRules(),
	})
}

// POST /api/agents/l1/style/reset restores the default style guidance and keeps
// the assistant's current name.
func (m *Mux) handleResetStyle(w http.ResponseWriter, r *http.Request) {
	if _, err := m.promptConfig().ResetStyle(); err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.rebuildAfterProfileChange()
	m.handleGetAgentProfile(w, r)
}

// POST /api/agents/l1/soul/reset restores the default Soul.
func (m *Mux) handleResetSoul(w http.ResponseWriter, r *http.Request) {
	if err := m.promptConfig().ResetSoul(); err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.rebuildAfterProfileChange()
	m.handleGetAgentProfile(w, r)
}

func (m *Mux) personaStatePath() string {
	return filepath.Join(m.workDir, "persona", "roles", "state.md")
}

// GET /api/agents/l1/persona-state — read-only view of what the assistant has
// inferred about the user. state.md is written only by the nightly reflection.
func (m *Mux) handleGetPersonaState(w http.ResponseWriter, r *http.Request) {
	state, err := session.ReadPersonaState(m.personaStatePath())
	if err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.writeJSON(w, http.StatusOK, state)
}

// POST /api/agents/l1/persona-state/reset clears the inferred state; the next
// reflection starts again from the Soul and Style baselines.
func (m *Mux) handleResetPersonaState(w http.ResponseWriter, r *http.Request) {
	if err := session.ResetPersonaState(m.personaStatePath()); err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.handleGetPersonaState(w, r)
}

// PersonaRefresh runs the persona reflection now and returns what changed.
type PersonaRefresh func(ctx context.Context) (changed string, err error)

// WithPersonaRefresh sets the function behind "update now" on the persona state.
func WithPersonaRefresh(fn PersonaRefresh) MuxOption {
	return func(m *Mux) { m.personaRefresh = fn }
}

const personaRefreshTimeout = 90 * time.Second

// PersonaRefreshResponse is the result of a manual update.
type PersonaRefreshResponse struct {
	session.PersonaState
	// Changed summarizes what moved, e.g. "familiarity: 0.8 -> 0.9"; it reads
	// "no field changes" when the reflection found nothing to adjust.
	Changed string `json:"changed"`
}

// POST /api/agents/l1/persona-state/refresh runs the reflection immediately on
// the current conversation and recent memory, instead of waiting for the next
// compaction. The once-a-day gate does not apply; a short cooldown does.
func (m *Mux) handleRefreshPersonaState(w http.ResponseWriter, r *http.Request) {
	if m.personaRefresh == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "ai_unavailable", "code": "ai_unavailable"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), personaRefreshTimeout)
	defer cancel()
	changed, err := m.personaRefresh(ctx)
	if err != nil {
		var tooSoon *session.PersonaTooSoonError
		switch {
		case errors.As(err, &tooSoon):
			m.writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"error": err.Error(), "code": "too_soon", "retry_after_seconds": int(tooSoon.RetryAfter.Seconds()) + 1,
			})
		case errors.Is(err, session.ErrNoPersonaEvidence), errors.Is(err, session.ErrNoSession):
			m.writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "no_evidence"})
		case errors.Is(err, session.ErrPersonaUnavailable):
			m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error(), "code": "ai_unavailable"})
		default:
			m.writeJSON(w, http.StatusBadGateway, map[string]string{"error": "reflection failed", "code": "reflection_failed"})
		}
		return
	}
	state, err := session.ReadPersonaState(m.personaStatePath())
	if err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if changed == "" {
		changed = "no field changes"
	}
	m.writeJSON(w, http.StatusOK, PersonaRefreshResponse{PersonaState: state, Changed: changed})
}
