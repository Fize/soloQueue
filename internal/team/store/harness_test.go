package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/prompt"
)

// The Web Console saves an agent by reading, changing and writing it back, so
// a harness written by hand must survive that round trip.
func TestSavingAnAgentKeepsItsHarness(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(filepath.Join(dir, "groups"), filepath.Join(dir, "agents"), nil)
	ctx := context.Background()
	off := false
	want := harness.Ref{ID: "claude", Model: "opus", Effort: "high", DelegateToTeams: &off}
	if err := s.CreateAgent(ctx, &Agent{Name: "lead", TeamName: "dev", IsLeader: true, SystemPrompt: "body", Harness: &want}); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.GetAgentByName(ctx, "lead")
	if err != nil {
		t.Fatal(err)
	}
	loaded.Description = "edited"
	if err := s.UpdateAgent(ctx, "lead", loaded); err != nil {
		t.Fatal(err)
	}
	file, err := prompt.ParseAgentFile(filepath.Join(dir, "agents", "lead.md"))
	if err != nil {
		t.Fatal(err)
	}
	if got := file.Frontmatter.Harness; !reflect.DeepEqual(got, &want) {
		t.Fatalf("harness after saving = %+v, want %+v", got, want)
	}
	if got := loaded.ToAgentTemplate().Harness; !reflect.DeepEqual(got, &want) {
		t.Fatalf("template harness = %+v", got)
	}
}
