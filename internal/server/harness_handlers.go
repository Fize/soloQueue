package server

import (
	"context"
	"encoding/json"
	"maps"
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
	configured harness.Program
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
	// Experimental marks the generic ACP driver.
	Experimental bool `json:"experimental,omitempty"`
	// Command starts a harness the user added in settings.yaml, which is also
	// the only place to change it.
	Command []string `json:"command,omitempty"`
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

func (m *Mux) harnessProgram(id string) harness.Program {
	if m.configSvc == nil {
		return harness.Program{}
	}
	return m.configSvc.Get().HarnessProgram(id)
}

// harnessIDs lists the built-in harnesses and those added in settings.yaml.
func (m *Mux) harnessIDs() []string {
	ids := slices.Clone(drivers.IDs)
	if m.configSvc == nil {
		return ids
	}
	settings := m.configSvc.Get()
	for _, id := range drivers.Added(slices.Collect(maps.Keys(settings.Harnesses))) {
		if len(settings.HarnessProgram(id).Command) > 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

// GET /api/harnesses
func (m *Mux) handleListHarnesses(w http.ResponseWriter, _ *http.Request) {
	ids := m.harnessIDs()
	list := make([]harnessInfo, 0, len(ids))
	for _, id := range ids {
		info := harnessInfo{ID: id, Name: harness.DisplayName(id), ConfiguredPath: m.harnessProgram(id).Path, BillingEnv: []string{},
			Experimental: drivers.Experimental(id)}
		if !slices.Contains(drivers.IDs, id) {
			info.Command = m.harnessProgram(id).Command
		}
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
	if !slices.Contains(m.harnessIDs(), id) {
		m.writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown harness"})
		return
	}
	if m.harnesses.procs == nil {
		m.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "harnesses are not available"})
		return
	}
	dir := m.harnesses.procs.Dir()
	model := r.URL.Query().Get("model")
	refresh := r.URL.Query().Get("refresh") != ""
	program := m.harnessProgram(id)
	if sid := strings.TrimPrefix(r.URL.Query().Get("session"), "l2:"); sid != "" && m.l2Store != nil {
		if s := m.activatedL2Session(sid); s != nil && !refresh && len(program.Command) == 0 {
			if models := s.HarnessOptions(id, program.Path, harnessCheckTTL); len(models) > 0 && hasOptions(models, model) {
				m.writeJSON(w, 200, drivers.Status{State: drivers.Ready, Path: program.Path, Models: models})
				return
			}
		}
		if e := m.l2Store.GetEntry(sid); e != nil && e.WorkDir != "" {
			dir = e.WorkDir
		}
	}
	status, err := m.harnesses.check(r.Context(), id, dir, model, program, refresh)
	if err != nil {
		m.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.writeJSON(w, http.StatusOK, status)
}

func (h *harnessChecks) check(ctx context.Context, id, dir, model string, configured harness.Program, refresh bool) (drivers.Status, error) {
	asked := time.Now()
	h.mu.Lock()
	key := id + "\x00" + dir
	c := h.byID[key]
	if c == nil {
		if h.byID == nil {
			h.byID = make(map[string]*harnessCheck)
		}
		c = &harnessCheck{}
		h.byID[key] = c
	}
	h.mu.Unlock()

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.configured.Path == configured.Path && slices.Equal(c.configured.Command, configured.Command) {
		fresh := c.status.State == drivers.Ready && time.Since(c.at) < harnessCheckTTL
		// A check that ended while this one waited answers it as well.
		if (c.at.After(asked) || (fresh && !refresh)) && hasOptions(c.status.Models, model) {
			return c.status, nil
		}
	}
	// The result is kept for others, so a closed page does not stop the check.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), harnessCheckTimeout)
	defer cancel()
	status, err := drivers.CheckModel(ctx, id, configured, h.procs, dir, model)
	if err != nil {
		return status, err
	}
	if !refresh && c.configured.Path == configured.Path && slices.Equal(c.configured.Command, configured.Command) && time.Since(c.at) < harnessCheckTTL && status.State == drivers.Ready {
		for i, m := range status.Models {
			if m.Efforts != nil {
				continue
			}
			for _, old := range c.status.Models {
				if m.ID == old.ID {
					status.Models[i].Efforts = old.Efforts
					break
				}
			}
		}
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

func hasOptions(models []harness.Model, model string) bool {
	if model == "" {
		return true
	}
	for _, m := range models {
		if m.ID == model {
			return m.Efforts != nil
		}
	}
	return false
}
