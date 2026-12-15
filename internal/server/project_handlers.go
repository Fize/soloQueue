package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"
	workdirutil "github.com/xiaobaitu/soloqueue/internal/infra/workdir"
	"github.com/xiaobaitu/soloqueue/internal/session"
	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

type createProjectRequest struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Path        string `json:"path"`
	Description string `json:"description"`
	// WorktreeSetup is nil when the client does not send it, which leaves
	// the stored command unchanged on update.
	WorktreeSetup *string `json:"worktree_setup"`
}

func (m *Mux) handleListProjects(w http.ResponseWriter, r *http.Request) {
	if m.teamstore == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "team store not available"})
		return
	}
	projects, err := m.teamstore.ListProjects(r.Context())
	if err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if projects == nil {
		projects = []store.Project{}
	}
	m.writeJSON(w, http.StatusOK, map[string]any{"projects": projects})
}

func (m *Mux) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	if m.teamstore == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "team store not available"})
		return
	}

	var req createProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid request: %v", err)})
		return
	}
	if req.ID == "" {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id is required"})
		return
	}
	if req.Name == "" {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	if req.Path == "" {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is required"})
		return
	}

	p := &store.Project{
		ID:          req.ID,
		Name:        req.Name,
		Path:        req.Path,
		Description: req.Description,
	}
	if req.WorktreeSetup != nil {
		p.WorktreeSetup = strings.TrimSpace(*req.WorktreeSetup)
	}

	if err := m.teamstore.CreateProject(r.Context(), p); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	m.writeJSON(w, http.StatusCreated, p)
}

func (m *Mux) handleGetProject(w http.ResponseWriter, r *http.Request) {
	if m.teamstore == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "team store not available"})
		return
	}
	id := chi.URLParam(r, "id")
	p, err := m.teamstore.GetProject(r.Context(), id)
	if err != nil {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	m.writeJSON(w, http.StatusOK, p)
}

func (m *Mux) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	if m.teamstore == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "team store not available"})
		return
	}
	id := chi.URLParam(r, "id")

	var req createProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid request: %v", err)})
		return
	}

	p, err := m.teamstore.GetProject(r.Context(), id)
	if err != nil {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}

	if req.Name != "" {
		p.Name = req.Name
	}
	if req.Path != "" {
		p.Path = req.Path
	}
	if req.Description != "" {
		p.Description = req.Description
	}
	if req.WorktreeSetup != nil {
		p.WorktreeSetup = strings.TrimSpace(*req.WorktreeSetup)
	}

	if err := m.teamstore.UpdateProject(r.Context(), id, p); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	m.writeJSON(w, http.StatusOK, p)
}

// handleDeleteProject removes a project together with every L2 session that
// works in its directory. Sessions are deleted first: if one cannot be
// removed the project stays, so the request can simply be retried. Files in
// the project directory are never touched. Sessions are kept when another
// registered project still points at the same directory.
func (m *Mux) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	if m.teamstore == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "team store not available"})
		return
	}
	id := chi.URLParam(r, "id")
	p, err := m.teamstore.GetProject(r.Context(), id)
	if err != nil {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}

	var sessionIDs []string
	if keys := directoryKeys(p.Path); len(keys) > 0 && !m.otherProjectSharesDir(r, p.ID, keys) {
		sessionIDs = m.l2SessionsInDir(keys)
	}
	for _, sid := range sessionIDs {
		if err := m.removeL2Session(r.Context(), sid); err != nil && !errors.Is(err, errL2SessionNotFound) {
			m.writeJSON(w, http.StatusInternalServerError, map[string]string{
				"error": fmt.Sprintf("delete session %s: %v", sid, err),
			})
			return
		}
	}

	if err := m.teamstore.DeleteProject(r.Context(), p.ID); err != nil {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	m.writeJSON(w, http.StatusOK, map[string]any{"deleted": p.ID, "sessions_deleted": len(sessionIDs)})
}

// directoryKeys returns the comparable forms of a directory path: the cleaned
// absolute path and, while the directory exists, the symlink-resolved path
// that L2 sessions store (see L2SessionStore.Create).
func directoryKeys(path string) map[string]bool {
	keys := map[string]bool{}
	if strings.TrimSpace(path) == "" {
		return keys
	}
	if abs, err := filepath.Abs(expandTilde(path)); err == nil {
		keys[filepath.Clean(abs)] = true
	}
	if resolved, err := workdirutil.NormalizeExistingDir(path); err == nil && resolved != "" {
		keys[resolved] = true
	}
	return keys
}

func dirMatches(path string, keys map[string]bool) bool {
	for k := range directoryKeys(path) {
		if keys[k] {
			return true
		}
	}
	return false
}

func (m *Mux) otherProjectSharesDir(r *http.Request, projectID string, keys map[string]bool) bool {
	projects, err := m.teamstore.ListProjects(r.Context())
	if err != nil {
		// Unknown: keeping sessions is the safe side of a failed lookup.
		return true
	}
	for _, other := range projects {
		if other.ID != projectID && dirMatches(other.Path, keys) {
			return true
		}
	}
	return false
}

// l2SessionsInDir lists the L2 sessions, live or only on disk, whose work
// directory is the given directory.
func (m *Mux) l2SessionsInDir(keys map[string]bool) []string {
	seen := map[string]bool{}
	var ids []string
	add := func(id, workDir string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		if workDir != "" && dirMatches(workDir, keys) {
			ids = append(ids, id)
		}
	}
	if m.l2Store != nil {
		for _, info := range m.l2Store.List() {
			add(info.ID, info.WorkDir)
		}
	}
	entries, err := os.ReadDir(filepath.Join(m.workDir, "logs", "timelines"))
	if err != nil {
		return ids
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "l2-") {
			continue
		}
		id := strings.TrimPrefix(entry.Name(), "l2-")
		if seen[id] {
			continue
		}
		meta, err := session.LoadMeta(m.workDir, id)
		if err != nil {
			continue
		}
		add(id, meta.WorkDir)
	}
	return ids
}

func (m *Mux) handleGetProjectBranches(w http.ResponseWriter, r *http.Request) {
	if m.teamstore == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "team store not available"})
		return
	}
	id := chi.URLParam(r, "id")
	p, err := m.teamstore.GetProject(r.Context(), id)
	if err != nil {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}

	// Get current active branch
	activeCmd := exec.Command("git", "-C", p.Path, "rev-parse", "--abbrev-ref", "HEAD")
	activeBranchBytes, err := activeCmd.Output()
	activeBranch := "main"
	if err == nil {
		activeBranch = strings.TrimSpace(string(activeBranchBytes))
	}

	cmd := exec.Command("git", "-C", p.Path, "branch", "--format=%(refname:short)")
	output, err := cmd.Output()
	if err != nil {
		m.writeJSON(w, http.StatusOK, map[string]any{"branches": []string{activeBranch}})
		return
	}

	lines := strings.Split(string(output), "\n")
	var branches []string
	branches = append(branches, activeBranch)

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" && line != activeBranch {
			branches = append(branches, line)
		}
	}

	m.writeJSON(w, http.StatusOK, map[string]any{"branches": branches})
}
