package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/xiaobaitu/soloqueue/internal/harness"
)

// session is what a CLI says about an open session.
type session struct {
	ID      string   `json:"sessionId"`
	Options []option `json:"configOptions"`
	// Models is the older way to offer models.
	Models struct {
		Available []struct {
			ID          string `json:"modelId"`
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"availableModels"`
		Current string `json:"currentModelId"`
	} `json:"models"`
}

// option is a setting of a session.
type option struct {
	ID       string          `json:"id"`
	Category string          `json:"category"`
	Current  json.RawMessage `json:"currentValue"`
	Raw      json.RawMessage `json:"options"`
}

type choice struct {
	Value       string   `json:"value"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Options     []choice `json:"options"` // of a group
}

// choices are the values of a selection, without its groups.
func (o *option) choices() []choice {
	var list, out []choice
	if o == nil || json.Unmarshal(o.Raw, &list) != nil {
		return nil
	}
	for _, c := range list {
		if len(c.Options) > 0 {
			out = append(out, c.Options...)
		} else if c.Value != "" {
			out = append(out, c)
		}
	}
	return out
}

func (s *session) option(category string) *option {
	for i := range s.Options {
		if s.Options[i].Category == category || (s.Options[i].Category == "" && s.Options[i].ID == category) {
			return &s.Options[i]
		}
	}
	return nil
}

func (s *session) model() *option  { return s.option("model") }
func (s *session) effort() *option { return s.option("thought_level") }

// efforts are the levels of the current model. "default" is what SoloQueue
// calls no choice.
func (s *session) efforts() []string {
	var out []string
	for _, c := range s.effort().choices() {
		if c.Value != "default" {
			out = append(out, c.Value)
		}
	}
	return out
}

func (s *session) models() []harness.Model {
	var out []harness.Model
	for _, c := range s.model().choices() {
		out = append(out, harness.Model{ID: c.Value, Name: c.Name, Description: c.Description})
	}
	if out == nil {
		for _, m := range s.Models.Available {
			out = append(out, harness.Model{ID: m.ID, Name: m.Name, Description: m.Description})
		}
	}
	return out
}

func (c *conversation) set(ctx context.Context, s *session, o *option, value string) error {
	var next struct {
		Options []option `json:"configOptions"`
	}
	if err := c.call(ctx, "session/set_config_option", obj{"sessionId": s.ID, "configId": o.ID, "value": value}, &next); err != nil {
		return err
	}
	if next.Options != nil {
		s.Options = next.Options // the efforts depend on the model
	}
	return nil
}

func (c *conversation) setModel(ctx context.Context, s *session, model string) error {
	if o := s.model(); o != nil {
		return c.set(ctx, s, o, model)
	}
	if len(s.Models.Available) > 0 {
		return c.call(ctx, "session/set_model", obj{"sessionId": s.ID, "modelId": model}, nil)
	}
	return errors.New(c.name() + " does not let SoloQueue choose a model; use its default model")
}

func (c *conversation) setEffort(ctx context.Context, s *session, effort string) error {
	if o := s.effort(); o != nil {
		return c.set(ctx, s, o, effort)
	}
	return errors.New(c.name() + " offers no effort for this model; use the default effort")
}

// Check implements harness.Driver. A CLI that offers no choice of models has
// none to report, which is no error.
func (d Driver) Check(ctx context.Context, path string, procs *harness.Processes) ([]harness.Model, error) {
	return d.CheckModel(ctx, path, procs, procs.Dir(), "")
}

func (d Driver) CheckModel(ctx context.Context, path string, procs *harness.Processes, dir, model string) ([]harness.Model, error) {

	c, err := d.start(harness.SessionSpec{Path: path, WorkDir: dir, Ephemeral: true}, procs)
	if err != nil {
		return nil, err
	}
	var first *session
	if err := c.Handshake(ctx, func(ctx context.Context) error {
		if err := c.initialize(ctx); err != nil {
			return err
		}
		if c.features.Session.Options != nil {
			first = &session{}
			if err := c.call(ctx, "session/options", obj{"cwd": dir}, first); err != nil {
				return err
			}
			if model == "" || first.currentModel() == model || first.model() == nil {
				return nil
			}
		}
		first, err = c.newSession(ctx, dir)
		return c.explain(err)
	}); err != nil {
		return nil, err
	}
	defer c.Close()
	if model != "" && first.model() != nil && model != first.currentModel() {
		if err := c.setModel(ctx, first, model); err != nil {
			return nil, fmt.Errorf("select model: %w", err)
		}
	}
	return first.catalog(model), nil
}

func (s *session) currentModel() string {
	current := s.Models.Current
	if o := s.model(); o != nil {
		_ = json.Unmarshal(o.Current, &current)
	}
	return current
}

func (s *session) catalog(model string) []harness.Model {
	if model == "" {
		model = s.currentModel()
	}
	models := s.models()
	for i := range models {
		if models[i].ID == model {
			models[i].Current = model == s.currentModel()
			models[i].Efforts = append([]string{}, s.efforts()...)
		} else if s.model() == nil {
			models[i].Efforts = []string{}
		}
	}
	return models
}
