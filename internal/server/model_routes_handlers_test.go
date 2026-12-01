package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/config"
)

func newRoutesMux(t *testing.T) (*Mux, *config.GlobalService, *int) {
	t.Helper()
	workDir := t.TempDir()
	cfg, err := config.New(workDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Set(func(st *config.Settings) {
		st.Providers = []config.LLMProvider{{ID: "p", Enabled: true}}
		st.Models = []config.LLMModel{
			{ID: "big", ProviderID: "p", Enabled: true, Thinking: config.ThinkingConfig{ReasoningEfforts: []string{"off", "low", "high"}}},
			{ID: "small", ProviderID: "p", Enabled: true},
		}
	}); err != nil {
		t.Fatal(err)
	}
	reloads := 0
	m := NewMux(workDir, nil, WithConfigService(cfg), WithOnConfigChange(func(config.Settings) error { reloads++; return nil }))
	t.Cleanup(func() { _ = m.Close() })
	return m, cfg, &reloads
}

func putRoutes(t *testing.T, m *Mux, body any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := newLocalhostRequest(http.MethodPut, "/api/config/model-routes/", bytes.NewReader(raw))
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestModelRoutesAPIStoresDefaultAndBackgroundEfforts(t *testing.T) {
	m, cfg, reloads := newRoutesMux(t)

	code, out := putRoutes(t, m, map[string]any{"default": "p:big", "defaultEffort": " HIGH ", "background": "p:small", "backgroundEffort": ""})
	if code != http.StatusOK {
		t.Fatalf("status=%d body=%v", code, out)
	}
	if out["defaultEffort"] != "high" || out["background"] != "p:small" {
		t.Fatalf("the response must show what was stored, normalized: %v", out)
	}
	if got := cfg.Get().ModelRoutes; got.DefaultEffort != "high" || got.Background != "p:small" {
		t.Fatalf("stored = %+v", got)
	}
	if *reloads != 1 {
		t.Errorf("a successful save must reload the runtime once, got %d", *reloads)
	}

	// The GET returns the same shape, which the settings page binds to.
	req := newLocalhostRequest(http.MethodGet, "/api/config/model-routes/", nil)
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	var got map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	for _, key := range []string{"default", "defaultEffort", "background", "backgroundEffort"} {
		if _, ok := got[key]; !ok {
			t.Errorf("GET model-routes must include %q: %v", key, got)
		}
	}
}

func TestModelRoutesAPIRejectsAnEffortTheModelDoesNotSupport(t *testing.T) {
	m, cfg, reloads := newRoutesMux(t)
	if code, _ := putRoutes(t, m, map[string]any{"default": "p:big", "defaultEffort": "low"}); code != http.StatusOK {
		t.Fatalf("seed status=%d", code)
	}
	*reloads = 0

	for name, body := range map[string]map[string]any{
		"effort the model lacks":             {"default": "p:big", "defaultEffort": "max"},
		"effort on a model that can't think": {"default": "p:small", "defaultEffort": "high"},
		"background effort unsupported":      {"default": "p:big", "background": "p:small", "backgroundEffort": "off"},
		"unknown background model":           {"default": "p:big", "background": "p:gone"},
	} {
		code, out := putRoutes(t, m, body)
		if code != http.StatusBadRequest {
			t.Errorf("%s: status=%d, want 400 (%v)", name, code, out)
		}
		if msg, _ := out["error"].(string); msg == "" {
			t.Errorf("%s: the error must say why", name)
		}
	}
	if got := cfg.Get().ModelRoutes; got.DefaultEffort != "low" || got.Background != "" {
		t.Fatalf("rejected updates must leave the stored routes untouched: %+v", got)
	}
	if *reloads != 0 {
		t.Errorf("a rejected update must not reload the runtime, got %d", *reloads)
	}
}
