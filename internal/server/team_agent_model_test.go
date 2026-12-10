package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

const testLeaderModel = "deepseek:deepseek-v4-flash-thinking"

// A leader must configure a model; a member may inherit its leader's. An effort
// needs a model that declares it. The saved model then drives L2 auto mode.
func TestAgentModelConfiguration(t *testing.T) {
	m, _ := newL2ModelTestMux(t)
	ctx := context.Background()
	if err := m.teamstore.CreateTeam(ctx, &store.Team{Name: "engineering"}); err != nil {
		t.Fatal(err)
	}
	send := func(method, path, body string, want int) {
		t.Helper()
		rec := httpRecord(t, m, method, path, strings.NewReader(body))
		if rec.Code != want {
			t.Fatalf("%s %s %s: status=%d want=%d body=%s", method, path, body, rec.Code, want, rec.Body.String())
		}
	}

	send(http.MethodPost, "/api/agents", `{"name":"lead","team_name":"engineering","is_leader":true}`, http.StatusBadRequest)
	send(http.MethodPost, "/api/agents", `{"name":"lead","team_name":"engineering","is_leader":true,"model":"`+testLeaderModel+`","reasoning_effort":"turbo"}`, http.StatusBadRequest)
	send(http.MethodPost, "/api/agents", `{"name":"lead","team_name":"engineering","is_leader":true,"model":"`+testLeaderModel+`","reasoning_effort":"max"}`, http.StatusCreated)
	send(http.MethodPost, "/api/agents", `{"name":"worker","team_name":"engineering","reasoning_effort":"high"}`, http.StatusBadRequest)
	send(http.MethodPost, "/api/agents", `{"name":"worker","team_name":"engineering"}`, http.StatusCreated)

	lead, err := m.teamstore.GetAgentByName(ctx, "lead")
	if err != nil {
		t.Fatal(err)
	}
	if lead.Model != testLeaderModel || lead.ReasoningEffort != "max" {
		t.Fatalf("saved leader model = %q effort = %q", lead.Model, lead.ReasoningEffort)
	}

	// Clearing a leader's model is rejected; promoting a member without one too.
	send(http.MethodPut, "/api/agents/lead", `{"model":""}`, http.StatusBadRequest)
	send(http.MethodPut, "/api/agents/worker", `{"is_leader":true}`, http.StatusBadRequest)
	// An update that leaves the model alone is not blocked.
	send(http.MethodPut, "/api/agents/worker", `{"description":"does the work"}`, http.StatusOK)

	rec := httpRecord(t, m, http.MethodGet, "/api/session/l2/abc/model", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET model status = %d body = %s", rec.Code, rec.Body.String())
	}
	var resp sessionModelResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Source != "leader" || resp.Effective == nil ||
		resp.Effective.ProviderID+":"+resp.Effective.ModelID != testLeaderModel || resp.Effective.ReasoningEffort != "max" {
		t.Fatalf("L2 auto model = %+v effective=%+v, want the leader's", resp, resp.Effective)
	}
}

// A leader saved before models were configurable keeps working on the default
// model, and partial updates such as channel bindings are not blocked.
func TestLegacyLeaderWithoutModel(t *testing.T) {
	m, _ := newL2ModelTestMux(t)
	ctx := context.Background()
	if err := m.teamstore.CreateTeam(ctx, &store.Team{Name: "engineering"}); err != nil {
		t.Fatal(err)
	}
	if err := m.teamstore.CreateAgent(ctx, &store.Agent{Name: "lead", TeamName: "engineering", IsLeader: true}); err != nil {
		t.Fatal(err)
	}
	if rec := httpRecord(t, m, http.MethodPut, "/api/agents/lead", strings.NewReader(`{"description":"updated"}`)); rec.Code != http.StatusOK {
		t.Fatalf("partial update status = %d body = %s", rec.Code, rec.Body.String())
	}

	rec := httpRecord(t, m, http.MethodGet, "/api/session/l2/abc/model", nil)
	var resp sessionModelResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Source != "default" || resp.Effective == nil {
		t.Fatalf("legacy leader auto model = %+v, want the default", resp)
	}
}
