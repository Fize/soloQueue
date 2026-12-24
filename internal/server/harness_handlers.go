package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/drivers"
)

const (
	harnessCheckTimeout = 30 * time.Second
	// harnessCheckTTL is how long a good result is reused. Problems are always
	// checked again, because the user is probably fixing them in a terminal.
	harnessCheckTTL = 10 * time.Minute
)

// harnessChecks starts the local harness programs to see what they offer.
type harnessChecks struct {
	procs *harness.Processes // nil: not available
	mu    sync.Mutex
	byID  map[string]*harnessCheck
}

type harnessCheck struct {
	mu         sync.Mutex // held while checking, so callers share one check
	configured string
	at         time.Time
	status     drivers.Status
}

// WithHarnesses enables checking the local harnesses, started through procs.
func WithHarnesses(procs *harness.Processes) MuxOption {
	return func(m *Mux) { m.harnesses.procs = procs }
}

// harnessView names a harness together with the choice made for it.
type harnessView struct {
	harness.Ref
	Name string `json:"name"`
}

func newHarnessView(ref *harness.Ref) *harnessView {
	return &harnessView{Ref: *ref, Name: harness.DisplayName(ref.ID)}
}

// harnessInfo is what is known about a harness without starting it.
type harnessInfo struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	ConfiguredPath string `json:"configured_path"`
	// BillingEnv lists variables of the service that make the harness bill an
	// API account instead of the user's subscription. Names only.
	BillingEnv []string `json:"billing_env"`
}

var harnessBillingEnv = map[string][]string{
	harness.Claude: {"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"},
}

func (m *Mux) registerHarnessRoutes(r chi.Router) {
	r.Route("/api/harnesses", func(r chi.Router) {
		r.Get("/", m.handleListHarnesses)
		r.Put("/{id}", m.handleUpdateHarness)
		r.Post("/{id}/check", m.handleCheckHarness)
	})
}

func (m *Mux) harnessPath(id string) string {
	if m.configSvc == nil {
		return ""
	}
	return m.configSvc.Get().Harnesses[id].Path
}

// GET /api/harnesses
func (m *Mux) handleListHarnesses(w http.ResponseWriter, _ *http.Request) {
	list := make([]harnessInfo, 0, len(drivers.IDs))
	for _, id := range drivers.IDs {
		info := harnessInfo{ID: id, Name: harness.DisplayName(id), ConfiguredPath: m.harnessPath(id), BillingEnv: []string{}}
		for _, name := range harnessBillingEnv[id] {
			if os.Getenv(name) != "" {
				info.BillingEnv = append(info.BillingEnv, name)
			}
		}
		list = append(list, info)
	}
	m.writeJSON(w, http.StatusOK, map[string]any{"harnesses": list})
}

// POST /api/harnesses/{id}/check?refresh=1
//
// A POST, because it starts a program.
func (m *Mux) handleCheckHarness(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !slices.Contains(drivers.IDs, id) {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown harness"})
		return
	}
	if m.harnesses.procs == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "harnesses are not available"})
		return
	}
	status, err := m.harnesses.check(r.Context(), id, m.harnessPath(id), r.URL.Query().Get("refresh") != "")
	if err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.writeJSON(w, http.StatusOK, status)
}

func (h *harnessChecks) check(ctx context.Context, id, configured string, refresh bool) (drivers.Status, error) {
	asked := time.Now()
	h.mu.Lock()
	c := h.byID[id]
	if c == nil {
		if h.byID == nil {
			h.byID = make(map[string]*harnessCheck)
		}
		c = &harnessCheck{}
		h.byID[id] = c
	}
	h.mu.Unlock()

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.configured == configured {
		fresh := c.status.State == drivers.Ready && time.Since(c.at) < harnessCheckTTL
		// A check that ended while this one waited answers it as well.
		if c.at.After(asked) || (fresh && !refresh) {
			return c.status, nil
		}
	}
	// The result is kept for others, so a closed page does not stop the check.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), harnessCheckTimeout)
	defer cancel()
	status, err := drivers.Check(ctx, id, configured, h.procs)
	if err != nil {
		return status, err
	}
	c.configured, c.at, c.status = configured, time.Now(), status
	return status, nil
}

// PUT /api/harnesses/{id}
//
// The path is used by the next program that starts, also in existing sessions.
func (m *Mux) handleUpdateHarness(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !slices.Contains(drivers.IDs, id) {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown harness"})
		return
	}
	if m.configSvc == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "config service not available"})
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	path := strings.TrimSpace(req.Path)
	if path != "" {
		if _, err := harness.Lookup(id, path, id); err != nil {
			m.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	if err := m.configSvc.UpdateHarnessPath(id, path); err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.writeJSON(w, http.StatusOK, map[string]string{"configured_path": path})
}
