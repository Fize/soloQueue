package session

import (
	"fmt"
	"strings"

	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/runtime"
)

// ModelSelection is the model a user chose for one session. An empty ModelID
// means "use the configured default model". ReasoningEffort is optional and
// only applies when the chosen model thinks; "off" explicitly disables it.
type ModelSelection struct {
	ProviderID      string `json:"provider_id,omitempty"`
	ModelID         string `json:"model_id,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

// IsAuto reports that no explicit model was chosen.
func (m ModelSelection) IsAuto() bool { return m.ModelID == "" }

// ModelSpec is the resolved shape of a selectable model. It keeps the session
// layer free of the settings schema.
type ModelSpec struct {
	ProviderID string
	// BaseURL is the provider endpoint. It identifies who serves the model,
	// which decides how long that provider keeps a prompt prefix cached.
	BaseURL       string
	APIModel      string
	Name          string
	ContextWindow int
	Vision        bool
	// ThinkingEnabled reports that the model can reason, i.e. its capability set
	// declares an effort other than "off".
	ThinkingEnabled  bool
	ReasoningEfforts []string
	ThinkingType     string
	// DefaultEffort is the reasoning effort configured for the default model. It
	// is only set by the default lookup: an explicitly selected model carries the
	// effort of its session selection instead.
	DefaultEffort string
}

// ModelLookup resolves an enabled model. It reports false when the provider or
// model is missing or disabled.
type ModelLookup func(providerID, modelID string) (ModelSpec, bool)

// DefaultModelLookup resolves the configured default model. It is evaluated
// for every turn so a hot-reloaded provider/model change also reaches sessions
// whose agent was built before the change.
type DefaultModelLookup func() (ModelSpec, bool)

// ModelLookupForConfig resolves models from the live configuration.
func ModelLookupForConfig(cfg *config.GlobalService) ModelLookup {
	if cfg == nil {
		return nil
	}
	return func(providerID, modelID string) (ModelSpec, bool) {
		return modelSpecFromConfig(cfg, cfg.EnabledModel(providerID, modelID))
	}
}

// DefaultModelLookupForConfig resolves the current default from the live
// configuration, including the first-enabled-provider/model fallback.
func DefaultModelLookupForConfig(cfg *config.GlobalService) DefaultModelLookup {
	if cfg == nil {
		return nil
	}
	return func() (ModelSpec, bool) {
		route := config.ResolveDefaultRoute(cfg.Get())
		spec, ok := modelSpecFromConfig(cfg, route.Model)
		spec.DefaultEffort = route.Effort
		return spec, ok
	}
}

// LeaderModelLookup resolves the model a team's leader configures, for every
// turn of that team's L2 session. configured is false when the leader configures
// none; err reports a configured model that is missing or disabled.
type LeaderModelLookup func() (spec ModelSpec, configured bool, err error)

// LeaderModelLookupForStack resolves the current leader template of group, so
// an edit to the leader's model reaches a session built before the edit.
func LeaderModelLookupForStack(rt *runtime.Stack, group string) LeaderModelLookup {
	if rt == nil {
		return nil
	}
	return LeaderModelLookupFor(rt.Settings, group, func() (string, string) {
		rt.CfgMu.RLock()
		defer rt.CfgMu.RUnlock()
		for i := range rt.AllTemplates {
			if t := rt.AllTemplates[i]; t.IsLeader && strings.EqualFold(t.Group, group) {
				return t.ModelID, t.ReasoningEffort
			}
		}
		return "", ""
	})
}

// LeaderModelLookupFor resolves the model and effort leaderModel reports for
// the leader of group against the live settings.
func LeaderModelLookupFor(cfg *config.GlobalService, group string, leaderModel func() (ref, effort string)) LeaderModelLookup {
	if cfg == nil || leaderModel == nil {
		return nil
	}
	return func() (ModelSpec, bool, error) {
		ref, effort := leaderModel()
		route, configured, err := config.ResolveAgentModel(cfg.Get(), ref, effort)
		if err != nil {
			return ModelSpec{}, true, fmt.Errorf("team %q leader: %w", group, err)
		}
		if !configured {
			return ModelSpec{}, false, nil
		}
		spec, ok := modelSpecFromConfig(cfg, route.Model)
		spec.DefaultEffort = route.Effort
		return spec, ok, nil
	}
}

// LeaderOrDefault resolves auto mode of an L2 session: the leader's configured
// model, else the configured default. An unavailable leader model reports
// ok=false here; the turn itself fails through leaderModelLookup.
func LeaderOrDefault(leader LeaderModelLookup, def DefaultModelLookup) DefaultModelLookup {
	if leader == nil {
		return def
	}
	return func() (ModelSpec, bool) {
		spec, configured, err := leader()
		if err != nil {
			return ModelSpec{}, false
		}
		if configured {
			return spec, true
		}
		if def == nil {
			return ModelSpec{}, false
		}
		return def()
	}
}

// ModelLookupForStack resolves models from the runtime stack configuration.
func ModelLookupForStack(rt *runtime.Stack) ModelLookup {
	if rt == nil {
		return nil
	}
	return ModelLookupForConfig(rt.Settings)
}

// DefaultModelLookupForStack resolves the stack's current default model.
func DefaultModelLookupForStack(rt *runtime.Stack) DefaultModelLookup {
	if rt == nil || rt.Settings == nil {
		return nil
	}
	return DefaultModelLookupForConfig(rt.Settings)
}

func modelSpecFromConfig(cfg *config.GlobalService, model *config.LLMModel) (ModelSpec, bool) {
	if model == nil {
		return ModelSpec{}, false
	}
	baseURL := ""
	if provider := cfg.ProviderByID(model.ProviderID); provider != nil {
		baseURL = provider.BaseURL
	}
	apiModel := model.APIModel
	if apiModel == "" {
		apiModel = model.ID
	}
	return ModelSpec{
		ProviderID:       model.ProviderID,
		BaseURL:          baseURL,
		APIModel:         apiModel,
		Name:             model.Name,
		ContextWindow:    model.ContextWindow,
		Vision:           model.Vision,
		ThinkingEnabled:  config.ThinkingCapable(model.Thinking.ReasoningEfforts),
		ReasoningEfforts: append([]string(nil), model.Thinking.ReasoningEfforts...),
		ThinkingType:     model.Thinking.ThinkingType,
	}, true
}

// NormalizeModelSelection validates and canonicalizes a selection. A nil lookup
// skips the enabled-model check and the capability check. An empty ModelID
// clears the selection. A non-empty ReasoningEffort must be declared by the
// selected model; the error lists the efforts it does accept.
func NormalizeModelSelection(sel ModelSelection, lookup ModelLookup) (ModelSelection, error) {
	sel.ProviderID = strings.TrimSpace(sel.ProviderID)
	sel.ModelID = strings.TrimSpace(sel.ModelID)
	sel.ReasoningEffort = strings.ToLower(strings.TrimSpace(sel.ReasoningEffort))
	if sel.ModelID == "" {
		return ModelSelection{}, nil
	}
	var spec ModelSpec
	if lookup != nil {
		var ok bool
		spec, ok = lookup(sel.ProviderID, sel.ModelID)
		if !ok {
			return ModelSelection{}, fmt.Errorf("model %s:%s is not enabled", sel.ProviderID, sel.ModelID)
		}
	}
	if sel.ReasoningEffort == "" {
		return sel, nil
	}
	if lookup != nil && !supportsReasoningEffort(spec.ReasoningEfforts, sel.ReasoningEffort) {
		return ModelSelection{}, fmt.Errorf("unsupported reasoning effort %q for model %s:%s (available: %s)",
			sel.ReasoningEffort, sel.ProviderID, sel.ModelID, describeReasoningEfforts(spec.ReasoningEfforts))
	}
	return sel, nil
}

// supportsReasoningEffort reports whether the model declares effort.
func supportsReasoningEffort(available []string, effort string) bool {
	for _, candidate := range available {
		if candidate == effort {
			return true
		}
	}
	return false
}

// describeReasoningEfforts renders the declared efforts for error messages.
func describeReasoningEfforts(available []string) string {
	if len(available) == 0 {
		return "none"
	}
	return strings.Join(available, ", ")
}

// ModelSelection returns the session's chosen model override.
func (s *Session) ModelSelection() ModelSelection {
	s.modelSelMu.RLock()
	defer s.modelSelMu.RUnlock()
	return s.modelSelection
}

// SetModelSelection stores and persists the override. An empty ModelID resets
// the session to the configured default model.
func (s *Session) SetModelSelection(sel ModelSelection) error {
	if err := s.harnessRefusal("model selection"); err != nil {
		return err
	}
	s.modelSelMu.RLock()
	lookup := s.modelLookup
	s.modelSelMu.RUnlock()

	normalized, err := NormalizeModelSelection(sel, lookup)
	if err != nil {
		return err
	}

	s.modelSelMu.Lock()
	s.modelSelection = normalized
	s.modelSelMu.Unlock()

	return s.persistModelSelection(normalized)
}

// hydrateModelSelection restores the persisted selection. A persisted effort the
// model no longer declares degrades to "not specified" instead of making the
// session unusable; the provider then picks its own default.
func (s *Session) hydrateModelSelection(meta *SessionMeta) {
	if meta == nil {
		return
	}
	sel := meta.Model
	s.modelSelMu.RLock()
	lookup := s.modelLookup
	s.modelSelMu.RUnlock()
	if sel.ReasoningEffort != "" && lookup != nil {
		if spec, ok := lookup(sel.ProviderID, sel.ModelID); ok && !supportsReasoningEffort(spec.ReasoningEfforts, sel.ReasoningEffort) {
			if s.logger != nil {
				s.logger.Warn(logger.CatApp, "session reasoning effort no longer supported, dropping it",
					"target_id", s.TargetID,
					"provider_id", sel.ProviderID,
					"model_id", sel.ModelID,
					"reasoning_effort", sel.ReasoningEffort,
					"available", describeReasoningEfforts(spec.ReasoningEfforts),
				)
			}
			sel.ReasoningEffort = ""
		}
	}
	s.modelSelMu.Lock()
	s.modelSelection = sel
	s.modelSelMu.Unlock()
}

// persistModelSelection writes the selection to meta.json. Sessions without a
// metadata file keep the selection in memory only.
func (s *Session) persistModelSelection(sel ModelSelection) error {
	path := s.usageMetaPath
	if path == "" {
		return nil
	}
	return MergeAndSavePath(path, func(m *SessionMeta) {
		m.Model = sel
	})
}

// modelOverrideParams builds the model override for the next ask. A valid
// session selection wins; auto mode and stale selections resolve the current
// configured default so a running agent does not stay pinned to a deleted
// provider/model. ok=false preserves the agent definition when no live default
// is available.
func (s *Session) modelOverrideParams() (iface.ModelOverrideParams, bool, error) {
	if s.harness != nil {
		return s.harness.modelOverride(), true, nil
	}
	sel := s.ModelSelection()

	s.modelSelMu.RLock()
	lookup := s.modelLookup
	defaultLookup := s.defaultModelLookup
	leaderLookup := s.leaderModelLookup
	s.modelSelMu.RUnlock()

	if !sel.IsAuto() && lookup != nil {
		if spec, ok := lookup(sel.ProviderID, sel.ModelID); ok {
			return modelOverrideFromSpec(spec, sel.ReasoningEffort), true, nil
		}
		if s.logger != nil {
			s.logger.Warn(logger.CatApp, "session model selection unavailable, using default model",
				"target_id", s.TargetID,
				"provider_id", sel.ProviderID,
				"model_id", sel.ModelID,
			)
		}
	}

	// A team leader's configured model is never silently replaced: when it is
	// missing or disabled the turn fails and says so.
	if leaderLookup != nil {
		if _, _, err := leaderLookup(); err != nil {
			return iface.ModelOverrideParams{}, false, err
		}
	}

	if defaultLookup != nil {
		if spec, ok := defaultLookup(); ok {
			return modelOverrideFromSpec(spec, spec.DefaultEffort), true, nil
		}
	}

	return iface.ModelOverrideParams{}, false, nil
}

func modelOverrideFromSpec(spec ModelSpec, reasoningEffort string) iface.ModelOverrideParams {
	params := iface.ModelOverrideParams{
		ProviderID:    spec.ProviderID,
		ModelID:       spec.APIModel,
		ContextWindow: spec.ContextWindow,
		Vision:        spec.Vision,
	}
	if !spec.ThinkingEnabled || reasoningEffort == config.OffReasoningEffort {
		// The model cannot reason, or the session explicitly asked it not to.
		// Leaving ThinkingEnabled false makes the provider receive an explicit
		// "disabled" with no effort.
		return params
	}
	params.ThinkingEnabled = true
	params.ThinkingType = spec.ThinkingType
	// The effort comes from the session selection only. Without a selection
	// nothing is sent and the provider decides.
	if supportsReasoningEffort(spec.ReasoningEfforts, reasoningEffort) {
		params.ReasoningEffort = reasoningEffort
	}
	return params
}

// ModelCommand applies a /model argument and returns the reply text. It is
// shared by the Web Console and every channel bridge.
func (s *Session) ModelCommand(arg string) string {
	fields := strings.Fields(arg)
	confirm := false
	kept := fields[:0:0]
	for _, f := range fields {
		if f == "--yes" || f == "-y" {
			confirm = true
			continue
		}
		kept = append(kept, f)
	}
	fields = kept
	if s.harness != nil {
		if len(fields) == 1 && fields[0] == "list" {
			return s.harness.listModels()
		}
		if len(fields) > 0 && fields[0] != "show" {
			ref := s.harness.Ref()
			switch {
			case len(fields) == 1 && (fields[0] == "default" || fields[0] == "reset" || fields[0] == "auto"):
				ref.Model, ref.Effort = "", ""
			case len(fields) == 2 && fields[0] == "effort":
				ref.Effort = fields[1]
			case len(fields) <= 2 && fields[0] != "effort" && (ref.ID != "claude" || !strings.Contains(fields[0], ":")):
				ref.Model, ref.Effort = fields[0], ""
				if len(fields) == 2 {
					ref.Effort = fields[1]
				}
			default:
				return s.describeModelSelection()
			}
			if ref.Effort == "default" {
				ref.Effort = ""
			}
			if err := s.ChangeHarnessModel(ref); err != nil {
				return err.Error()
			}
		}
		return s.describeModelSelection()
	}
	if len(fields) == 0 || strings.EqualFold(fields[0], "show") {
		return s.describeModelSelection()
	}
	if strings.EqualFold(fields[0], "auto") || strings.EqualFold(fields[0], "reset") {
		if err := s.ChangeModelSelection(ModelSelection{}, confirm); err != nil {
			if loss, ok := IsCacheLoss(err); ok {
				return cacheLossReply(loss, "/model auto --yes")
			}
			return "Model was not reset: " + err.Error()
		}
		return s.describeModelSelection()
	}

	providerID, modelID, ok := strings.Cut(fields[0], ":")
	if !ok || providerID == "" || modelID == "" {
		return fmt.Sprintf("Usage: /model <provider:model> [%s] (model-declared) [--yes], /model auto. Unrecognized reference %q.",
			strings.Join(config.ReasoningEffortVocabulary, "|"), fields[0])
	}
	sel := ModelSelection{ProviderID: providerID, ModelID: modelID}
	if len(fields) > 1 {
		sel.ReasoningEffort = fields[1]
	}
	if err := s.ChangeModelSelection(sel, confirm); err != nil {
		if loss, ok := IsCacheLoss(err); ok {
			return cacheLossReply(loss, "/model "+sel.ProviderID+":"+sel.ModelID+effortSuffixPlain(sel.ReasoningEffort)+" --yes")
		}
		return "Model not changed: " + err.Error()
	}
	if !sel.IsAuto() {
		return "Model: " + sel.ProviderID + ":" + sel.ModelID + effortSuffix(sel.ReasoningEffort)
	}
	return s.describeModelSelection()
}

func (s *Session) describeModelSelection() string {
	if s.harness != nil {
		return "Model: " + s.harness.describe()
	}
	sel := s.ModelSelection()
	if sel.IsAuto() {
		return "Model: auto (" + s.autoModelSource() + ")"
	}
	return "Model: " + sel.ProviderID + ":" + sel.ModelID + effortSuffix(sel.ReasoningEffort)
}

// autoModelSource names what auto mode runs on: the team leader's configured
// model in an L2 session that has one, else the configured default.
func (s *Session) autoModelSource() string {
	s.modelSelMu.RLock()
	leader := s.leaderModelLookup
	s.modelSelMu.RUnlock()
	if leader != nil {
		spec, configured, err := leader()
		if err != nil {
			return "team leader's model unavailable: " + err.Error()
		}
		if configured {
			name := spec.Name
			if name == "" {
				name = spec.APIModel
			}
			return "team leader's model " + name + effortSuffixPlain(spec.DefaultEffort)
		}
	}
	return "configured default"
}

func cacheLossReply(loss *CacheLossError, repeat string) string {
	return fmt.Sprintf("Model not changed: this conversation's cache was built by %s, and switching model discards it. Repeat to confirm: %s",
		loss.Advice.Model, repeat)
}

func effortSuffixPlain(effort string) string {
	if effort == "" {
		return ""
	}
	return " " + effort
}

func effortSuffix(effort string) string {
	if effort == "" {
		return ""
	}
	return " (" + effort + ")"
}
