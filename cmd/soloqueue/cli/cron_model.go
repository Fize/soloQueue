package cli

import (
	"errors"
	"fmt"

	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/cron"
	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/session"
)

// cronModelResolver resolves a scheduled task's model against the live
// configuration on every run, so a changed default reaches existing tasks.
func cronModelResolver(cfg *config.GlobalService) cron.ModelResolver {
	return func(sel cron.ModelSelection) (cron.ResolvedModel, error) {
		settings := cfg.Get()
		var route config.ModelRoute
		if sel.IsDefault() {
			route = config.ResolveDefaultRoute(settings)
			if route.Model == nil {
				return cron.ResolvedModel{}, errors.New("no enabled default model configured")
			}
			// The task's own effort overrides default_effort while the current
			// default model declares it; otherwise default_effort still applies.
			if sel.ReasoningEffort != "" {
				if own, ok := config.ResolveSelectedRoute(settings, route.Model.ProviderID, route.Model.ID, sel.ReasoningEffort); ok && own.Effort != "" {
					route = own
				}
			}
		} else {
			var ok bool
			route, ok = config.ResolveSelectedRoute(settings, sel.ProviderID, sel.ModelID, sel.ReasoningEffort)
			if !ok {
				return cron.ResolvedModel{}, fmt.Errorf("%w: model %s:%s is not enabled", cron.ErrModelUnavailable, sel.ProviderID, sel.ModelID)
			}
		}
		model := route.Model
		modelID := model.APIModel
		if modelID == "" {
			modelID = model.ID
		}
		thinkingEnabled, thinkingType, reasoningEffort := route.ThinkingParams()
		return cron.ResolvedModel{
			Params: iface.ModelOverrideParams{
				ProviderID:      model.ProviderID,
				ModelID:         modelID,
				ThinkingEnabled: thinkingEnabled,
				ThinkingType:    thinkingType,
				ReasoningEffort: reasoningEffort,
				ContextWindow:   model.ContextWindow,
				Vision:          model.Vision,
			},
		}, nil
	}
}

// cronModelValidator checks a selection when a task is saved: an explicit model
// must be enabled, and an effort must be declared by the model the task uses
// now (the current default model when the task follows the default).
func cronModelValidator(cfg *config.GlobalService) cron.ModelValidator {
	modelLookup := session.ModelLookupForConfig(cfg)
	defaultLookup := session.DefaultModelLookupForConfig(cfg)
	return func(sel cron.ModelSelection) (cron.ModelSelection, error) {
		lookup := modelLookup
		providerID, modelID := sel.ProviderID, sel.ModelID
		if sel.IsDefault() {
			spec, ok := defaultLookup()
			if !ok {
				return cron.ModelSelection{}, errors.New("no enabled default model configured")
			}
			providerID, modelID = spec.ProviderID, spec.APIModel
			lookup = func(string, string) (session.ModelSpec, bool) { return spec, true }
		}
		normalized, err := session.NormalizeModelSelection(session.ModelSelection{
			ProviderID: providerID, ModelID: modelID, ReasoningEffort: sel.ReasoningEffort,
		}, lookup)
		if err != nil {
			return cron.ModelSelection{}, err
		}
		if sel.IsDefault() {
			return cron.ModelSelection{ReasoningEffort: normalized.ReasoningEffort}, nil
		}
		return cron.ModelSelection{
			ProviderID:      normalized.ProviderID,
			ModelID:         normalized.ModelID,
			ReasoningEffort: normalized.ReasoningEffort,
		}, nil
	}
}
