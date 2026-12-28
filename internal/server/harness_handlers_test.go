package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/drivers"
	"github.com/xiaobaitu/soloqueue/internal/harness/harnesstest"
	"github.com/xiaobaitu/soloqueue/internal/session"
	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

func requestJSON[T any](t *testing.T, m *Mux, method, path, body string, want int) T {
	t.Helper()
	rec := httpRecord(t, m, method, path, strings.NewReader(body))
	if rec.Code != want {
		t.Fatalf("%s %s %s: status=%d want=%d body=%s", method, path, body, rec.Code, want, rec.Body.String())
	}
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s: %v in %s", method, path, err, rec.Body.String())
	}
	return out
}

type anyJSON = map[string]any

func TestHarnessPathAndCheck(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "value-that-must-not-leak")
	f := harnesstest.New(t, harness.Codex)
	m, _ := newL2ModelTestMux(t)

	rec := httpRecord(t, m, http.MethodGet, "/api/harnesses", nil)
	if body := rec.Body.String(); strings.Contains(body, "must-not-leak") || !strings.Contains(body, `"billing_env":["ANTHROPIC_API_KEY"]`) {
		t.Errorf("list = %s", body)
	}
	requestJSON[anyJSON](t, m, http.MethodPost, "/api/harnesses/codex/check", "", http.StatusServiceUnavailable)
	m.harnesses.procs = harness.NewProcesses(t.TempDir())
	requestJSON[anyJSON](t, m, http.MethodPost, "/api/harnesses/other/check", "", http.StatusNotFound)

	requestJSON[anyJSON](t, m, http.MethodPut, "/api/harnesses/codex", `{"path":"/nowhere/codex"}`, http.StatusBadRequest)
	requestJSON[anyJSON](t, m, http.MethodPut, "/api/harnesses/codex", `{"path":" `+filepath.ToSlash(f.Path)+` "}`, http.StatusOK)
	if got := m.configSvc.Get().Harnesses["codex"].Path; got != filepath.ToSlash(f.Path) {
		t.Fatalf("saved path = %q", got)
	}

	check := func(query string) drivers.Status {
		t.Helper()
		return requestJSON[drivers.Status](t, m, http.MethodPost, "/api/harnesses/codex/check"+query, "", http.StatusOK)
	}
	if s := check(""); s.State != drivers.Ready || len(s.Models) != 1 {
		t.Fatalf("check = %+v", s)
	}
	// A good result is reused until a refresh; a problem never is.
	f.Pretend(t, "loggedout")
	if s := check(""); s.State != drivers.Ready {
		t.Errorf("the cached result was dropped: %+v", s)
	}
	if s := check("?refresh=1"); s.State != drivers.NotSignedIn || s.Command != "codex login" {
		t.Errorf("refresh = %+v", s)
	}
	if err := os.Remove(filepath.Join(f.State, "loggedout")); err != nil {
		t.Fatal(err)
	}
	if s := check(""); s.State != drivers.Ready {
		t.Errorf("after signing in: %+v", s)
	}

	requestJSON[anyJSON](t, m, http.MethodPut, "/api/harnesses/codex", `{"path":""}`, http.StatusOK)
	if _, ok := m.configSvc.Get().Harnesses["codex"]; ok {
		t.Error("the path was not removed")
	}
}

func TestHarnessAddedInSettings(t *testing.T) {
	f := harnesstest.New(t, "agent")
	m, _ := newL2ModelTestMux(t)
	m.harnesses.procs = harness.NewProcesses(t.TempDir())
	if _, err := m.configSvc.Set(func(s *config.Settings) {
		s.Harnesses = map[string]config.HarnessConfig{
			"agent":      {Type: "acp", Command: []string{f.Path, "--acp"}},
			"no-command": {Type: "acp"},
			"no-type":    {Command: []string{f.Path}},
		}
	}); err != nil {
		t.Fatal(err)
	}
	list := requestJSON[struct{ Harnesses []harnessInfo }](t, m, http.MethodGet, "/api/harnesses", "", http.StatusOK).Harnesses
	if n := len(drivers.IDs); len(list) != n+1 || list[n].ID != "agent" || !list[n].Experimental || len(list[n].Command) != 2 || !list[n-1].Experimental || list[0].Experimental {
		t.Fatalf("list = %+v", list)
	}
	if s := requestJSON[drivers.Status](t, m, http.MethodPost, "/api/harnesses/agent/check", "", http.StatusOK); s.State != drivers.Ready {
		t.Fatalf("check = %+v", s)
	}
	requestJSON[anyJSON](t, m, http.MethodPut, "/api/harnesses/agent", `{"path":"/x"}`, http.StatusNotFound)
	for id, ok := range map[string]bool{"agent": true, "opencode": true, "no-command": false, "no-type": false} {
		if err := m.validateAgentHarness(true, &harness.Ref{ID: id}); (err == nil) != ok {
			t.Errorf("select %s: %v", id, err)
		}
	}
}

func TestTeamSelectsAHarness(t *testing.T) {
	m, workDir := newL2ModelTestMux(t)
	ctx := context.Background()
	if err := m.teamstore.CreateTeam(ctx, &store.Team{Name: "engineering"}); err != nil {
		t.Fatal(err)
	}
	agent := func(method, path, body string, want int) AgentResponse {
		t.Helper()
		return requestJSON[AgentResponse](t, m, method, path, body, want)
	}
	model := func(id string) sessionModelResponse {
		t.Helper()
		return requestJSON[sessionModelResponse](t, m, http.MethodGet, "/api/session/l2/"+id+"/model", "", http.StatusOK)
	}
	const selection = `{"provider_id":"deepseek","model_id":"deepseek-v4-flash-thinking"}`

	agent(http.MethodPost, "/api/agents", `{"name":"lead","team_name":"engineering","is_leader":true,"harness":{"id":"other"}}`, http.StatusBadRequest)
	agent(http.MethodPost, "/api/agents", `{"name":"worker","team_name":"engineering","harness":{"id":"pi"}}`, http.StatusBadRequest)
	// The built-in model is optional once a harness does the work.
	lead := agent(http.MethodPost, "/api/agents", `{"name":"lead","team_name":"engineering","is_leader":true,"harness":{"id":"claude","model":"opus","effort":"high"}}`, http.StatusCreated)
	if lead.Harness == nil || *lead.Harness != (harness.Ref{ID: "claude", Model: "opus", Effort: "high"}) {
		t.Fatalf("created harness = %+v", lead.Harness)
	}

	// A session without messages runs on what the team selects now.
	if got := model("abc"); got.Source != "harness" || got.Harness == nil || got.Harness.Name != "Claude Code" || got.Harness.Model != "opus" || got.Effective != nil {
		t.Errorf("unused session = %+v", got)
	}
	requestJSON[anyJSON](t, m, http.MethodPut, "/api/session/l2/abc/model", selection, http.StatusConflict)

	requestJSON[anyJSON](t, m, http.MethodPut, "/api/session/l2/abc/model", `{"harness":{"model":"big","effort":"high"}}`, http.StatusOK)
	if got := model("abc"); got.Harness == nil || got.Harness.Model != "big" || got.Harness.Effort != "high" {
		t.Fatalf("switch: %+v", got)
	}
	// An update of other fields keeps the harness.
	if got := agent(http.MethodPut, "/api/agents/lead", `{"description":"leads"}`, http.StatusOK); got.Harness == nil {
		t.Error("an unrelated update dropped the harness")
	}

	// Asking other teams is allowed unless it is turned off.
	if got := agent(http.MethodPut, "/api/agents/lead", `{"harness":{"id":"claude","cross_team":false}}`, http.StatusOK); got.Harness.CrossTeam() {
		t.Error("turning it off was not saved")
	}
	if got := agent(http.MethodPut, "/api/agents/lead", `{"harness":{"id":"claude","cross_team":true}}`, http.StatusOK); !got.Harness.CrossTeam() {
		t.Error("turning it on was not saved")
	}

	// A session with a harness keeps it.
	if err := session.MergeAndSave(workDir, "abc", func(meta *session.SessionMeta) {
		meta.Harness = &session.SessionHarness{ID: "claude", ExternalSessionID: "x"}
	}); err != nil {
		t.Fatal(err)
	}
	agent(http.MethodPut, "/api/agents/lead", `{"harness":{"id":"codex"}}`, http.StatusOK)
	if got := model("abc"); got.Harness == nil || got.Harness.ID != "claude" {
		t.Errorf("pinned session = %+v", got)
	}

	// So does one that started on the built-in engine.
	if err := session.MergeAndSave(workDir, "abc", func(meta *session.SessionMeta) { meta.Harness = nil }); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "logs", "timelines", "l2-abc", "timeline.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := model("abc"); got.Harness != nil || got.Effective == nil {
		t.Errorf("used session = %+v", got)
	}
	requestJSON[anyJSON](t, m, http.MethodPut, "/api/session/l2/abc/model", selection, http.StatusOK)

	// Back to the built-in engine, which needs a model again.
	agent(http.MethodPut, "/api/agents/lead", `{"harness":{"id":""}}`, http.StatusBadRequest)
	if got := agent(http.MethodPut, "/api/agents/lead", `{"harness":{"id":""},"model":"`+testLeaderModel+`"}`, http.StatusOK); got.Harness != nil {
		t.Errorf("harness was not cleared: %+v", got.Harness)
	}
	// Only a leader can have one.
	agent(http.MethodPut, "/api/agents/lead", `{"harness":{"id":"pi"}}`, http.StatusOK)
	if got := agent(http.MethodPut, "/api/agents/lead", `{"is_leader":false}`, http.StatusOK); got.Harness != nil {
		t.Errorf("a member kept the harness: %+v", got.Harness)
	}
}
