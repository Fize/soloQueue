package agent

import (
	"strings"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/harness"
)

func TestResolveTargetPrefersCanonicalIDAndAcceptsDisplayName(t *testing.T) {
	refs := []TargetRef{{ID: "andrej_karpathy", DisplayName: "Andrej Karpathy", Kind: TargetLeader}}
	if got, ok := ResolveTarget("andrej_karpathy", refs); !ok || got.ID != "andrej_karpathy" {
		t.Fatalf("canonical target did not resolve: %#v %v", got, ok)
	}
	if got, ok := ResolveTarget("Andrej Karpathy", refs); !ok || got.ID != "andrej_karpathy" {
		t.Fatalf("display name did not resolve to canonical ID: %#v %v", got, ok)
	}
	if _, ok := ResolveTarget("unknown", refs); ok {
		t.Fatal("unknown target resolved unexpectedly")
	}
}

func TestVisibleTargetsSeparateWorkersAndPeerLeaders(t *testing.T) {
	self := AgentTemplate{ID: "engineering", Name: "Engineering", Group: "engineering", IsLeader: true}
	templates := map[string]AgentTemplate{
		"engineering":   self,
		"editor":        {ID: "editor", Name: "Editor", Group: "engineering"},
		"engineering-2": {ID: "engineering-2", Name: "Engineering 2", Group: "engineering", IsLeader: true},
		"design":        {ID: "design", Name: "Design", Group: "design", IsLeader: true},
	}
	workers := VisibleWorkerTargets(templates, self, nil)
	peers := VisibleLeaderTargets(templates, self)
	if len(workers) != 1 || workers[0].ID != "editor" || workers[0].Kind != TargetWorker {
		t.Fatalf("workers = %#v", workers)
	}
	if len(peers) != 1 || peers[0].ID != "design" || peers[0].Kind != TargetLeader {
		t.Fatalf("peers = %#v", peers)
	}
}

func TestCrossTeamVisibilityIsMutual(t *testing.T) {
	off := false
	local := func(on bool) *harness.Ref {
		ref := &harness.Ref{ID: harness.Claude}
		if !on {
			ref.WorksWithTeams = &off
		}
		return ref
	}
	for _, tc := range []struct {
		name string
		a, b *harness.Ref
		want bool
	}{
		{"native and local, on", nil, local(true), true},
		{"native and local, off", nil, local(false), false},
		{"local and local, on", local(true), local(true), true},
		{"local and local, one off", local(true), local(false), false},
		{"native and native", nil, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := AgentTemplate{ID: "a", Name: "Team A Lead", Group: "a", IsLeader: true, Harness: tc.a}
			b := AgentTemplate{ID: "b", Name: "Team B Lead", Group: "b", IsLeader: true, Harness: tc.b}
			templates := map[string]AgentTemplate{"a": a, "b": b}
			for _, pair := range [][2]AgentTemplate{{a, b}, {b, a}} {
				self, other := pair[0], pair[1]
				if got := len(VisibleLeaderTargets(templates, self)) == 1; got != tc.want {
					t.Errorf("%s sees %s = %v, want %v", self.ID, other.ID, got, tc.want)
				}
				prompt := buildL2SystemPrompt(self, templates, nil, "/plan", "/work", "/explore", nil, false)
				if got := strings.Contains(prompt, other.Name); got != tc.want {
					t.Errorf("the prompt of %s lists %s = %v, want %v", self.ID, other.ID, got, tc.want)
				}
			}
		})
	}
}
