package runtime

import (
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/config"
)

func backgroundSettings(routes config.ModelRoutesConfig) config.Settings {
	return config.Settings{
		Providers: []config.LLMProvider{{ID: "tencent", Enabled: true}},
		Models: []config.LLMModel{
			// The config ID differs from the name the provider knows.
			{ID: "deepseek-flash", ProviderID: "tencent", APIModel: "deepseek-v4.1-flash-1017", Enabled: true,
				Thinking: config.ThinkingConfig{ReasoningEfforts: []string{"off", "low", "high"}, ThinkingType: "enabled"}},
			{ID: "hy4-flash", ProviderID: "tencent", APIModel: "hy4-flash", Enabled: true},
			{ID: "custom", ProviderID: "tencent", Enabled: true}, // no API name configured
		},
		ModelRoutes: routes,
	}
}

// The provider only knows the API model name. The config ID is our own label,
// and sending it failed every background call whenever the two differed
// ("The model or service ID deepseek-flash does not exist").
func TestBackgroundModelRefSendsTheAPIModelName(t *testing.T) {
	cases := map[string]struct {
		routes config.ModelRoutesConfig
		want   string
	}{
		"id differs from the api name":                {config.ModelRoutesConfig{Default: "tencent:deepseek-flash"}, "deepseek-v4.1-flash-1017"},
		"id equals the api name":                      {config.ModelRoutesConfig{Default: "tencent:hy4-flash"}, "hy4-flash"},
		"no api name configured falls back to the id": {config.ModelRoutesConfig{Default: "tencent:custom"}, "custom"},
		"a separate background model":                 {config.ModelRoutesConfig{Default: "tencent:hy4-flash", Background: "tencent:deepseek-flash"}, "deepseek-v4.1-flash-1017"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ref := backgroundModelRef(backgroundSettings(tc.routes))
			if ref.ProviderID != "tencent" || ref.Model != tc.want {
				t.Fatalf("got (%q, %q), want (tencent, %q)", ref.ProviderID, ref.Model, tc.want)
			}
		})
	}
}

func TestBackgroundModelFollowsItsOwnRouteAndEffort(t *testing.T) {
	// The background model is independent of the default one.
	ref := backgroundModelRef(backgroundSettings(config.ModelRoutesConfig{
		Default: "tencent:deepseek-flash", DefaultEffort: "high",
		Background: "tencent:hy4-flash",
	}))
	if ref.Model != "hy4-flash" || ref.ThinkingEnabled {
		t.Fatalf("a small background model must not think: %+v", ref)
	}

	// Without a background setting thinking stays off even if the default thinks hard:
	// background work must not inherit a conversation-grade effort.
	ref = backgroundModelRef(backgroundSettings(config.ModelRoutesConfig{Default: "tencent:deepseek-flash", DefaultEffort: "high"}))
	if ref.Model != "deepseek-v4.1-flash-1017" || ref.ThinkingEnabled || ref.ReasoningEffort != "" {
		t.Fatalf("the default effort must not leak into background work: %+v", ref)
	}

	// An explicit effort is sent with the model's thinking type.
	ref = backgroundModelRef(backgroundSettings(config.ModelRoutesConfig{Default: "tencent:deepseek-flash", BackgroundEffort: "low"}))
	if !ref.ThinkingEnabled || ref.ReasoningEffort != "low" || ref.ThinkingType != "enabled" {
		t.Fatalf("a chosen effort must be applied: %+v", ref)
	}

	// 'off' is explicit disabling.
	ref = backgroundModelRef(backgroundSettings(config.ModelRoutesConfig{Default: "tencent:deepseek-flash", BackgroundEffort: "off"}))
	if ref.ThinkingEnabled || ref.ReasoningEffort != "" {
		t.Fatalf("off must disable thinking: %+v", ref)
	}

	if !backgroundModelRef(config.Settings{}).IsZero() {
		t.Error("no models means no background model")
	}
}

// The Stack reads the background model live: a settings change reaches work that
// was configured before it, with no restart.
func TestStackBackgroundModelRefreshesOnSettingsChange(t *testing.T) {
	s := &Stack{}
	s.CfgMu.Lock()
	s.background = backgroundModelRef(backgroundSettings(config.ModelRoutesConfig{Default: "tencent:hy4-flash"}))
	s.CfgMu.Unlock()
	if got := s.BackgroundModel(); got.Model != "hy4-flash" {
		t.Fatalf("initial = %+v", got)
	}

	s.CfgMu.Lock()
	s.background = backgroundModelRef(backgroundSettings(config.ModelRoutesConfig{Default: "tencent:hy4-flash", Background: "tencent:deepseek-flash", BackgroundEffort: "high"}))
	s.CfgMu.Unlock()
	got := s.BackgroundModel()
	if got.Model != "deepseek-v4.1-flash-1017" || got.ReasoningEffort != "high" {
		t.Fatalf("after change = %+v", got)
	}
	var _ agent.ModelRef = got
}

// Agents run on the default model, so the effort chosen for it applies to them,
// and only to that model.
func TestModelResolverAppliesTheDefaultEffortOnlyToTheDefaultModel(t *testing.T) {
	svc, err := config.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Set(func(st *config.Settings) {
		st.Providers = []config.LLMProvider{{ID: "p", Enabled: true}}
		st.Models = []config.LLMModel{
			{ID: "main", ProviderID: "p", APIModel: "main-1", Enabled: true, Thinking: config.ThinkingConfig{
				ReasoningEfforts: []string{"off", "low", "high"}, ThinkingType: "enabled"}},
			{ID: "other", ProviderID: "p", APIModel: "other-1", Enabled: true, Thinking: config.ThinkingConfig{
				ReasoningEfforts: []string{"off", "low", "high"}, ThinkingType: "enabled"}},
		}
	}); err != nil {
		t.Fatal(err)
	}
	resolve := BuildModelResolver(svc)

	if err := svc.UpdateModelRoutes(config.ModelRoutesConfig{Default: "p:main", DefaultEffort: "high"}); err != nil {
		t.Fatal(err)
	}
	def, err := resolve("p:main")
	if err != nil {
		t.Fatal(err)
	}
	if !def.ThinkingEnabled || def.ReasoningEffort != "high" || def.ThinkingType != "enabled" {
		t.Errorf("the default model must carry the chosen effort: %+v", def)
	}
	other, err := resolve("p:other")
	if err != nil {
		t.Fatal(err)
	}
	if !other.ThinkingEnabled || other.ReasoningEffort != "" {
		t.Errorf("another model must not inherit the default's effort: %+v", other)
	}

	if err := svc.UpdateModelRoutes(config.ModelRoutesConfig{Default: "p:main", DefaultEffort: "off"}); err != nil {
		t.Fatal(err)
	}
	if def, _ = resolve("p:main"); def.ThinkingEnabled || def.ReasoningEffort != "" {
		t.Errorf("off must disable thinking for the default model: %+v", def)
	}

	// No effort chosen keeps the previous behaviour: thinking on, the provider decides.
	if err := svc.UpdateModelRoutes(config.ModelRoutesConfig{Default: "p:main"}); err != nil {
		t.Fatal(err)
	}
	if def, _ = resolve("p:main"); !def.ThinkingEnabled || def.ReasoningEffort != "" {
		t.Errorf("an unset effort must not change behaviour: %+v", def)
	}
}
