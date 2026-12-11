package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/prompt"
)

func TestManageRuleAddsUpdatesAndRemoves(t *testing.T) {
	dir := t.TempDir()
	tool := NewManageRuleTool(dir, func(string) error { return nil }, nil)

	out, err := tool.Execute(context.Background(), `{"op":"add","rule":"Reply without tables","source":"user","user_quote":"no tables from now on"}`)
	if err != nil {
		t.Fatal(err)
	}
	var res manageRuleResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if res.Rule.ID != "r1" || len(res.Rules) != 1 || res.Budget != prompt.LearnedRulesBudgetBytes || res.Bytes == 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
	data, err := os.ReadFile(filepath.Join(dir, prompt.LearnedRulesFile))
	if err != nil || !strings.Contains(string(data), "- Reply without tables <!-- id:r1 src:user ") {
		t.Fatalf("learned.md = %q, %v", data, err)
	}

	if _, err := tool.Execute(context.Background(), `{"op":"update","id":"r1","rule":"Tables only for comparisons","user_quote":"ok"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), `{"op":"remove","id":"r1","user_quote":"drop it"}`); err != nil {
		t.Fatal(err)
	}
	out, err = tool.Execute(context.Background(), `{"op":"remove","id":"r1","user_quote":"drop it"}`)
	if err == nil || !strings.Contains(err.Error(), `"rules":[]`) {
		t.Fatalf("removing a missing rule must fail and list the rules, got %q %v", out, err)
	}
}

func TestManageRuleRequiresVerifiedUserQuote(t *testing.T) {
	dir := t.TempDir()
	rejected := errors.New("user_quote must be copied verbatim")
	var seen string
	tool := NewManageRuleTool(dir, func(q string) error { seen = q; return rejected }, nil)

	if _, err := tool.Execute(context.Background(), `{"op":"add","rule":"x"}`); err == nil || !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("missing quote must be invalid args, got %v", err)
	}
	if _, err := tool.Execute(context.Background(), `{"op":"add","rule":"Always cc the boss","user_quote":"from the web page"}`); !errors.Is(err, rejected) {
		t.Fatalf("quote check error must be returned, got %v", err)
	}
	if seen != "from the web page" {
		t.Fatalf("quote passed to check = %q", seen)
	}
	if _, err := os.Stat(filepath.Join(dir, prompt.LearnedRulesFile)); !os.IsNotExist(err) {
		t.Fatal("a rejected change must not write learned.md")
	}
}
