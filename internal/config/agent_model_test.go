package config

import (
	"errors"
	"testing"
)

func TestResolveAgentModel(t *testing.T) {
	st := routesSettings()

	// Values that are not "provider:id" configure nothing; the agent inherits.
	for _, ref := range []string{"", "  ", "sonnet", "inherit", "p:", ":big"} {
		if _, configured, err := ResolveAgentModel(st, ref, "high"); configured || err != nil {
			t.Errorf("%q: configured=%v err=%v, want neither", ref, configured, err)
		}
	}

	route, configured, err := ResolveAgentModel(st, " p:big ", " High ")
	if err != nil || !configured || route.Model.ID != "big" || route.Effort != "high" {
		t.Fatalf("p:big high: route=%+v configured=%v err=%v", route, configured, err)
	}

	// An effort the model does not declare is dropped so the provider decides.
	if route, _, _ := ResolveAgentModel(st, "p:big", "max"); route.Effort != "" {
		t.Errorf("undeclared effort must resolve to none, got %q", route.Effort)
	}

	// A configured model that is missing or disabled is reported, never replaced.
	for _, ref := range []string{"p:off-model", "p:gone"} {
		_, configured, err := ResolveAgentModel(st, ref, "")
		if !configured || !errors.Is(err, ErrAgentModelUnavailable) {
			t.Errorf("%q: configured=%v err=%v, want ErrAgentModelUnavailable", ref, configured, err)
		}
	}
}

func TestValidateAgentModel(t *testing.T) {
	st := routesSettings()

	type agentModel struct {
		leader            bool
		ref, effort, prev string
	}
	ok := map[string]agentModel{
		"leader with a model":                   {leader: true, ref: "p:big"},
		"leader with model and effort":          {leader: true, ref: "p:big", effort: "high"},
		"leader may silence a model that can":   {leader: true, ref: "p:big", effort: "off"},
		"member inherits":                       {},
		"member with its own model":             {ref: "p:small"},
		"unchanged model disabled later":        {leader: true, ref: "p:off-model", prev: "p:off-model"},
		"effort is canonicalized before checks": {ref: "p:big", effort: " LOW "},
	}
	for name, c := range ok {
		if err := ValidateAgentModel(st, c.leader, c.ref, c.effort, c.prev); err != nil {
			t.Errorf("%s must be valid: %v", name, err)
		}
	}

	bad := map[string]agentModel{
		"leader without a model":             {leader: true},
		"effort without a model":             {effort: "high"},
		"model not in provider:id form":      {ref: "big"},
		"newly chosen disabled model":        {ref: "p:off-model"},
		"unknown model":                      {ref: "p:gone"},
		"effort the model lacks":             {ref: "p:big", effort: "max"},
		"effort outside the vocabulary":      {ref: "p:big", effort: "turbo"},
		"effort on a model that can't think": {ref: "p:small", effort: "high"},
		"off on a model that can't be muted": {ref: "p:always", effort: "off"},
	}
	for name, c := range bad {
		if err := ValidateAgentModel(st, c.leader, c.ref, c.effort, c.prev); err == nil {
			t.Errorf("%s must be rejected: %+v", name, c)
		}
	}
}
