package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/xiaobaitu/soloqueue/internal/preview"
)

func (m *Mux) registerPreviewRoutes(r chi.Router) {
	r.Route("/api/previews", func(r chi.Router) {
		r.Get("/", m.handleListPreviews)
		r.Post("/", m.handleRegisterPreview)
		r.Delete("/{id}", m.handleStopPreview)
		r.Get("/{id}/logs", m.handlePreviewLogs)
	})
}

func (m *Mux) previewsAvailable(w http.ResponseWriter) bool {
	if m.previews == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "previews are not available"})
		return false
	}
	return true
}

func (m *Mux) writePreviewError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, preview.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, preview.ErrInvalid), errors.Is(err, preview.ErrPortReserved):
		status = http.StatusBadRequest
	case errors.Is(err, preview.ErrPortInUse):
		status = http.StatusConflict
	case errors.Is(err, preview.ErrClosed):
		status = http.StatusServiceUnavailable
	}
	m.writeJSON(w, status, map[string]string{"error": err.Error()})
}

func (m *Mux) handleListPreviews(w http.ResponseWriter, r *http.Request) {
	if !m.previewsAvailable(w) {
		return
	}
	m.writeJSON(w, http.StatusOK, map[string]any{"previews": m.previews.List()})
}

// handleRegisterPreview maps a port that is already listening. Starting a
// command is left to agents: the Web Console has no process to own.
func (m *Mux) handleRegisterPreview(w http.ResponseWriter, r *http.Request) {
	if !m.previewsAvailable(w) {
		return
	}
	var req struct {
		Name string `json:"name"`
		Port int    `json:"port"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	p, err := m.previews.Register(r.Context(), req.Name, req.Port)
	if err != nil {
		m.writePreviewError(w, err)
		return
	}
	m.writeJSON(w, http.StatusCreated, map[string]any{"preview": p})
}

func (m *Mux) handleStopPreview(w http.ResponseWriter, r *http.Request) {
	if !m.previewsAvailable(w) {
		return
	}
	if err := m.previews.Stop(r.Context(), chi.URLParam(r, "id")); err != nil {
		m.writePreviewError(w, err)
		return
	}
	m.writeJSON(w, http.StatusOK, map[string]string{"status": "stopped"})
}

func (m *Mux) handlePreviewLogs(w http.ResponseWriter, r *http.Request) {
	if !m.previewsAvailable(w) {
		return
	}
	tail := 16 << 10
	if v, err := strconv.Atoi(r.URL.Query().Get("tail")); err == nil && v > 0 && v <= 1<<20 {
		tail = v
	}
	logs, err := m.previews.Logs(chi.URLParam(r, "id"), tail)
	if err != nil {
		m.writePreviewError(w, err)
		return
	}
	m.writeJSON(w, http.StatusOK, map[string]string{"logs": logs})
}
