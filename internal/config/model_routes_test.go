package config

import (
	"errors"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func routesSettings() Settings {
	return Settings{
		Providers: []LLMProvider{{ID: "p", Enabled: true}},
		Models: []LLMModel{
			{ID: "big", ProviderID: "p", Enabled: true, APIModel: "big-1", Thinking: ThinkingConfig{
				ReasoningEfforts: []string{"off", "low", "high"}, ThinkingType: "enabled"}},
			{ID: "small", ProviderID: "p", Enabled: true, APIModel: "small-1"},                                             // never thinks
			{ID: "always", ProviderID: "p", Enabled: true, Thinking: ThinkingConfig{ReasoningEfforts: []string{"medium"}}}, // cannot be silenced
			{ID: "off-model", ProviderID: "p", Enabled: false},
		},
	}
}

func TestResolveDefaultRouteCarriesAValidEffort(t *testing.T) {
	st := routesSettings()
	st.ModelRoutes = ModelRoutesConfig{Default: "p:big", DefaultEffort: "high"}
	if r := ResolveDefaultRoute(st); r.Model == nil || r.Model.ID != "big" || r.Effort != "high" {
		t.Fatalf("route = %+v", r)
	}

	// An effort the model does not (or no longer) declare is ignored, never sent.
	st.ModelRoutes = ModelRoutesConfig{Default: "p:big", DefaultEffort: "max"}
	if r := ResolveDefaultRoute(st); r.Effort != "" {
		t.Errorf("an undeclared effort must resolve to none, got %q", r.Effort)
	}
	st.ModelRoutes = ModelRoutesConfig{Default: "p:small", DefaultEffort: "high"}
	if r := ResolveDefaultRoute(st); r.Effort != "" {
		t.Errorf("a model that never thinks must not carry an effort, got %q", r.Effort)
	}

	// Case is not significant in a hand-edited file.
	st.ModelRoutes = ModelRoutesConfig{Default: "p:big", DefaultEffort: " HIGH "}
	if r := ResolveDefaultRoute(st); r.Effort != "high" {
		t.Errorf("effort must be canonicalized, got %q", r.Effort)
	}
	if r := ResolveDefaultRoute(Settings{}); r.Model != nil {
		t.Error("no models means no route")
	}
}

func TestResolveBackgroundRouteFallsBackToTheDefaultModel(t *testing.T) {
	st := routesSettings()
	st.ModelRoutes = ModelRoutesConfig{Default: "p:big", DefaultEffort: "high"}
	r := ResolveBackgroundRoute(st)
	if r.Model == nil || r.Model.ID != "big" || r.Effort != "" {
		t.Fatalf("an unset background model uses the default model and must not inherit its effort: %+v", r)
	}

	st.ModelRoutes = ModelRoutesConfig{Default: "p:big", Background: "p:small", BackgroundEffort: "off"}
	if r := ResolveBackgroundRoute(st); r.Model.ID != "small" || r.Effort != "" {
		t.Errorf("a model that cannot be asked for 'off' must not carry it: %+v", r)
	}
	st.ModelRoutes = ModelRoutesConfig{Default: "p:small", Background: "p:big", BackgroundEffort: "off"}
	if r := ResolveBackgroundRoute(st); r.Model.ID != "big" || r.Effort != "off" {
		t.Errorf("explicit background model and effort: %+v", r)
	}

	// A disabled or missing background model must not leave background work without a model.
	for _, ref := range []string{"p:off-model", "p:gone", "garbage"} {
		st.ModelRoutes = ModelRoutesConfig{Default: "p:small", Background: ref}
		if r := ResolveBackgroundRoute(st); r.Model == nil || r.Model.ID != "small" {
			t.Errorf("background %q must fall back to the default model, got %+v", ref, r)
		}
	}
}

func TestThinkingParams(t *testing.T) {
	st := routesSettings()
	big, small := &st.Models[0], &st.Models[1]

	cases := []struct {
		name        string
		model       *LLMModel
		effort      string
		wantEnabled bool
		wantType    string
		wantEffort  string
	}{
		{"no effort chosen: thinking on, provider decides", big, "", true, "enabled", ""},
		{"a declared effort is sent", big, "high", true, "enabled", "high"},
		{"off disables thinking", big, "off", false, "", ""},
		{"an undeclared effort is dropped, thinking stays on", big, "max", true, "enabled", ""},
		{"a model that never thinks", small, "high", false, "", ""},
		{"no model", nil, "high", false, "", ""},
	}
	for _, tc := range cases {
		enabled, typ, effort := ThinkingParams(tc.model, tc.effort)
		if enabled != tc.wantEnabled || typ != tc.wantType || effort != tc.wantEffort {
			t.Errorf("%s: got (%v, %q, %q), want (%v, %q, %q)", tc.name, enabled, typ, effort, tc.wantEnabled, tc.wantType, tc.wantEffort)
		}
	}

	// Background work keeps thinking off unless an effort was chosen.
	if enabled, _, _ := (ModelRoute{Model: big}).BackgroundThinkingParams(); enabled {
		t.Error("background work without an effort must not think (the previous behaviour)")
	}
	if enabled, _, effort := (ModelRoute{Model: big, Effort: "low"}).BackgroundThinkingParams(); !enabled || effort != "low" {
		t.Errorf("a chosen background effort must be sent, got (%v, %q)", enabled, effort)
	}
}

func TestValidateModelRoutes(t *testing.T) {
	st := routesSettings()
	st.ModelRoutes = ModelRoutesConfig{Default: "p:big"}

	ok := []ModelRoutesConfig{
		{},
		{Default: "p:big", DefaultEffort: "high"},
		{Default: "p:big", DefaultEffort: "off", Background: "p:small"},
		{Default: "p:big", Background: "p:big", BackgroundEffort: "off"},
		{Default: "p:big", DefaultEffort: " High "},
		{DefaultEffort: "low"}, // empty default resolves to the first enabled model, which is "big"
	}
	for _, r := range ok {
		if err := ValidateModelRoutes(st, r); err != nil {
			t.Errorf("%+v must be valid: %v", r, err)
		}
	}

	bad := map[string]ModelRoutesConfig{
		"effort the model lacks":             {Default: "p:big", DefaultEffort: "max"},
		"effort outside the vocabulary":      {Default: "p:big", DefaultEffort: "turbo"},
		"effort on a model that can't think": {Default: "p:small", DefaultEffort: "high"},
		"newly chosen disabled model":        {Default: "p:off-model"},
		"newly chosen unknown background":    {Default: "p:big", Background: "p:gone"},
		"background effort the model lacks":  {Default: "p:big", Background: "p:small", BackgroundEffort: "off"},
	}
	for name, r := range bad {
		if err := ValidateModelRoutes(st, r); err == nil {
			t.Errorf("%s must be rejected: %+v", name, r)
		}
	}

	// A reference that was already stored is not re-checked, so a model disabled
	// later does not block saving an unrelated field.
	st.ModelRoutes = ModelRoutesConfig{Default: "p:off-model"}
	if err := ValidateModelRoutes(st, ModelRoutesConfig{Default: "p:off-model", BackgroundEffort: ""}); err != nil {
		t.Errorf("an unchanged stale reference must not block saving: %v", err)
	}
}

func TestUpdateModelRoutesValidatesAndPersists(t *testing.T) {
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st := routesSettings()
	if _, err := svc.Set(func(s *Settings) { s.Providers, s.Models = st.Providers, st.Models }); err != nil {
		t.Fatal(err)
	}

	err = svc.UpdateModelRoutes(ModelRoutesConfig{Default: "p:big", DefaultEffort: "max"})
	if !errors.Is(err, ErrInvalidModelRoutes) || !strings.Contains(err.Error(), "does not support default reasoning effort") {
		t.Fatalf("an undeclared effort must be rejected with a clear error, got %v", err)
	}
	if got := svc.Get().ModelRoutes; got.DefaultEffort != "" {
		t.Fatalf("a rejected update must not be stored: %+v", got)
	}

	if err := svc.UpdateModelRoutes(ModelRoutesConfig{Default: " p:big ", DefaultEffort: "HIGH", Background: "p:small", BackgroundEffort: ""}); err != nil {
		t.Fatal(err)
	}
	got := svc.Get().ModelRoutes
	if got.Default != "p:big" || got.DefaultEffort != "high" || got.Background != "p:small" {
		t.Fatalf("stored routes = %+v", got)
	}
}

func TestModelRoutesYAMLKeys(t *testing.T) {
	var st Settings
	doc := "model_routes:\n  default: p:big\n  default_effort: high\n  background: p:small\n  background_effort: off\n"
	if err := yaml.Unmarshal([]byte(doc), &st); err != nil {
		t.Fatal(err)
	}
	if st.ModelRoutes != (ModelRoutesConfig{Default: "p:big", DefaultEffort: "high", Background: "p:small", BackgroundEffort: "off"}) {
		t.Fatalf("parsed = %+v", st.ModelRoutes)
	}
	out, err := yaml.Marshal(ModelRoutesConfig{Default: "p:big"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "effort") || strings.Contains(string(out), "background") {
		t.Errorf("unset fields must not clutter the file: %s", out)
	}

	// The pre-rename key still resolves.
	legacy := ModelRoutesConfig{Fallback: "p:big"}
	if legacy.Ref() != "p:big" {
		t.Error("legacy fallback key must still resolve")
	}
}

func TestNormalizationCanonicalizesHandEditedRoutes(t *testing.T) {
	st := Settings{ModelRoutes: ModelRoutesConfig{Default: " p:big ", DefaultEffort: " HIGH ", BackgroundEffort: "Off"}}
	normalizeThinkingConfigs(&st)
	if st.ModelRoutes.Default != "p:big" || st.ModelRoutes.DefaultEffort != "high" || st.ModelRoutes.BackgroundEffort != "off" {
		t.Fatalf("normalized = %+v", st.ModelRoutes)
	}
}

func TestResolveSelectedRoute(t *testing.T) {
	st := routesSettings()
	r, ok := ResolveSelectedRoute(st, "p", "big", "high")
	if !ok || r.Model == nil || r.Model.ID != "big" || r.Effort != "high" {
		t.Fatalf("selected route = %+v, ok=%v", r, ok)
	}
	if enabled, _, effort := r.ThinkingParams(); !enabled || effort != "high" {
		t.Errorf("thinking params = %v %q", enabled, effort)
	}

	// An effort the model no longer declares is dropped; the provider decides.
	if r, ok := ResolveSelectedRoute(st, "p", "big", "max"); !ok || r.Effort != "" {
		t.Errorf("undeclared effort must resolve to none: %+v", r)
	}

	// A missing or disabled model is never replaced by another one.
	for _, ref := range [][2]string{{"p", "off-model"}, {"p", "gone"}, {"", "big"}, {"p", ""}} {
		if _, ok := ResolveSelectedRoute(st, ref[0], ref[1], ""); ok {
			t.Errorf("%s:%s must not resolve", ref[0], ref[1])
		}
	}
}

func TestOldClassifierSettingIsIgnoredOnSave(t *testing.T) {
	var st Settings
	if err := yaml.Unmarshal([]byte("classifier:\n  engine: laya\nembedding:\n  provider: onnx\n"), &st); err != nil {
		t.Fatal(err)
	}
	out, err := st.MarshalYAMLWithComments()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "classifier:") || !strings.Contains(string(out), "provider: onnx") {
		t.Fatal("expected only the embedding provider to survive the settings round trip")
	}
}
