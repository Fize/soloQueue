package config

import (
	"errors"
	"fmt"
	"strings"
)

// ErrAgentModelUnavailable reports that an agent template names a model that is
// missing or disabled. The agent is not silently moved to another model.
var ErrAgentModelUnavailable = errors.New("agent model unavailable")

// IsAgentModelRef reports whether an agent template's model value names a
// configured model ("provider:id"). Other values — empty, or Claude Code names
// such as "sonnet" and "inherit" found in imported agent files — configure
// nothing, and the agent runs on the model it inherits.
func IsAgentModelRef(ref string) bool {
	_, _, ok := parseProviderModelID(strings.TrimSpace(ref))
	return ok
}

// NormalizeAgentModel trims an agent's model reference and canonicalizes its
// reasoning effort, the form both are stored in.
func NormalizeAgentModel(ref, effort string) (string, string) {
	return strings.TrimSpace(ref), strings.ToLower(strings.TrimSpace(effort))
}

// ResolveAgentModel resolves the model an agent template configures. configured
// is false when the template configures no model (see IsAgentModelRef). A
// configured model that is missing or disabled returns ErrAgentModelUnavailable.
// The effort is kept only when the model declares it; "" lets the provider decide.
func ResolveAgentModel(settings Settings, ref, effort string) (route ModelRoute, configured bool, err error) {
	ref, effort = NormalizeAgentModel(ref, effort)
	if !IsAgentModelRef(ref) {
		return ModelRoute{}, false, nil
	}
	model := enabledModelByRef(settings, ref)
	if model == nil {
		return ModelRoute{}, true, fmt.Errorf("%w: %q is not an enabled model", ErrAgentModelUnavailable, ref)
	}
	return ModelRoute{Model: model, Effort: declaredEffort(model, effort)}, true, nil
}

// ValidateAgentModel checks an agent's model and reasoning effort at save time.
// A team leader must configure a model; a member may leave it empty to inherit
// its leader's. An effort needs a model and must be one the model declares.
// A model reference unchanged from storedRef is not re-checked, so a model that
// was disabled later does not block saving an unrelated field.
func ValidateAgentModel(settings Settings, isLeader bool, ref, effort, storedRef string) error {
	ref, effort = NormalizeAgentModel(ref, effort)
	if ref == "" {
		if isLeader {
			return errors.New("a team leader must configure a model")
		}
		if effort != "" {
			return fmt.Errorf("reasoning effort %q needs a model", effort)
		}
		return nil
	}
	if !IsAgentModelRef(ref) {
		return fmt.Errorf("model %q must use the provider:id form", ref)
	}
	model := enabledModelByRef(settings, ref)
	if model == nil {
		if ref == strings.TrimSpace(storedRef) {
			return nil
		}
		return fmt.Errorf("model %q is not an enabled model", ref)
	}
	if effort == "" {
		return nil
	}
	if !IsKnownReasoningEffort(effort) {
		return fmt.Errorf("unsupported reasoning effort %q (use %s)", effort, strings.Join(ReasoningEffortVocabulary, ", "))
	}
	if declaredEffort(model, effort) == "" {
		return fmt.Errorf("model %s does not support reasoning effort %q (available: %s)",
			ref, effort, describeEfforts(model.Thinking.ReasoningEfforts))
	}
	return nil
}
