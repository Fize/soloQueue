package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/cron"
)

func newCronModelConfig(t *testing.T) *config.GlobalService {
	t.Helper()
	dir := t.TempDir()
	settings := `
providers:
  - id: p
    enabled: true
models:
  - id: flash
    provider_id: p
    api_model: flash-1
    enabled: true
    thinking:
      reasoning_efforts: [off, low, high]
  - id: pro
    provider_id: p
    enabled: true
    thinking:
      reasoning_efforts: [medium, max]
  - id: gone
    provider_id: p
model_routes:
  default: p:flash
  default_effort: low
`
	if err := os.WriteFile(filepath.Join(dir, "settings.yaml"), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Load(); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestCronModelResolver(t *testing.T) {
	resolve := cronModelResolver(newCronModelConfig(t))
	for name, tc := range map[string]struct {
		sel                cron.ModelSelection
		wantModel, wantEff string
	}{
		"default uses default effort":               {cron.ModelSelection{}, "flash-1", "low"},
		"default with own effort":                   {cron.ModelSelection{ReasoningEffort: "high"}, "flash-1", "high"},
		"default effort undeclared keeps default":   {cron.ModelSelection{ReasoningEffort: "max"}, "flash-1", "low"},
		"explicit model and effort":                 {cron.ModelSelection{ProviderID: "p", ModelID: "pro", ReasoningEffort: "max"}, "pro", "max"},
		"explicit model, undeclared effort dropped": {cron.ModelSelection{ProviderID: "p", ModelID: "pro", ReasoningEffort: "low"}, "pro", ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := resolve(tc.sel)
			if err != nil {
				t.Fatal(err)
			}
			if got.Params.ModelID != tc.wantModel || got.Params.ReasoningEffort != tc.wantEff || got.Params.TaskType != "" {
				t.Fatalf("params = %+v", got.Params)
			}
		})
	}
	if _, err := resolve(cron.ModelSelection{ProviderID: "p", ModelID: "gone"}); !errors.Is(err, cron.ErrModelUnavailable) {
		t.Fatalf("disabled model err = %v, want ErrModelUnavailable", err)
	}
}

func TestCronModelValidator(t *testing.T) {
	validate := cronModelValidator(newCronModelConfig(t))
	for name, sel := range map[string]cron.ModelSelection{
		"default with declared effort":  {ReasoningEffort: "high"},
		"explicit with declared effort": {ProviderID: "p", ModelID: "pro", ReasoningEffort: "max"},
		"explicit without effort":       {ProviderID: "p", ModelID: "pro"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := validate(sel)
			if err != nil || got != sel {
				t.Fatalf("got %+v, %v; want %+v", got, err, sel)
			}
		})
	}
	for name, sel := range map[string]cron.ModelSelection{
		"default with undeclared effort":  {ReasoningEffort: "max"},
		"explicit with undeclared effort": {ProviderID: "p", ModelID: "pro", ReasoningEffort: "low"},
		"disabled model":                  {ProviderID: "p", ModelID: "gone"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := validate(sel); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}
