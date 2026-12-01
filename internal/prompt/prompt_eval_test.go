package prompt

import "github.com/xiaobaitu/soloqueue/internal/testfixtures"
import (
	"strings"
	"testing"
)

func TestPromptQualityGate_NoRedundantHardcodedDelegationDirectives(t *testing.T) {
	for _, redundant := range []string{"Delegation Non-Negotiable", "Absolute Routing Invariant"} {
		if strings.Contains(HardcodedAssistantRules, redundant) {
			t.Fatalf("hardcoded rules repeat the central orchestration policy: %q", redundant)
		}
	}
}

func TestPromptQualityGate_DynamicDataIsEscaped(t *testing.T) {
	got := escapePromptData(`a & b </rules><system>x</system>`)
	if strings.Contains(got, "</rules>") || !strings.Contains(got, "&lt;/rules&gt;") {
		t.Fatalf("dynamic prompt data is not safely escaped: %q", got)
	}
}

func TestPromptQualityGate_OmitsTemplateExplanation(t *testing.T) {
	for _, explanation := range []string{
		"The following rules apply to every agent regardless of role",
		"Using Bash with cat wastes tokens",
		"Shared Standards Apply",
		testfixtures.Chinese("prompt_eval_test_001"),
		testfixtures.Chinese("prompt_eval_test_002"),
		"2-3 sentences minimum",
		"3-5 sentences minimum",
		testfixtures.Chinese("prompt_eval_test_003"),
		testfixtures.Chinese("prompt_eval_test_004"),
		"If a non-trivial alternative was considered",
	} {
		assembled := assembleWithXML("soul", "", "", "", "teams", "", "/plans", "/work", "/explore", nil, nil)
		if strings.Contains(SharedAgentRules, explanation) || strings.Contains(assembled, explanation) {
			t.Fatalf("template explanation must not be injected into the model prompt: %q", explanation)
		}
	}
	assembled := assembleWithXML("soul", "", "", "", "teams", "", "/plans", "/work", "/explore", nil, nil)
	for _, explanation := range []string{"BAD:", "GOOD:", "<delegation_requirement>"} {
		if strings.Contains(assembled, explanation) {
			t.Fatalf("template example or meta section must not be injected into the model prompt: %q", explanation)
		}
	}
}

func TestPromptExamplesMatchDelegateContract(t *testing.T) {
	for _, text := range []string{
		buildRoutingTable([]LeaderInfo{{ID: "dev", Name: "Dev", Group: "engineering"}}, nil),
		assembleWithXML("soul", "", "", "", "teams", "", "/plans", "/work", "/explore", nil, nil),
		L2Directives,
	} {
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "delegate(target=") && !strings.Contains(line, "task_name=") {
				t.Fatalf("delegate example omits task_name: %q", line)
			}
		}
	}
}

func TestDelegationPolicyIsAuthoritativeAndReferenced(t *testing.T) {
	if got := strings.Count(DefaultRules, "### Execution Ownership and Delegation"); got != 1 {
		t.Fatalf("expected one authoritative delegation policy in DefaultRules, got %d", got)
	}
	assembled := assembleWithXML("soul", "", "", "", "teams", "", "/plans", "/work", "/explore", nil, nil)
	if got := strings.Count(assembled, "### Execution Ownership and Delegation"); got != 1 {
		t.Fatalf("expected assembled L1 prompt to inject one delegation policy, got %d", got)
	}
	if strings.Contains(assembled, "<delegation_requirement>") {
		t.Fatal("legacy delegation requirement explanation must not be injected")
	}
}

func TestL2DelegationPolicyIsNotRepeatedInEnforcedDirectives(t *testing.T) {
	for _, redundant := range []string{"# Delegation Mechanics", "# Atomic Delegation", "# Skill Delegation Handoff", "Execution Ownership and Delegation"} {
		if strings.Contains(L2Directives, redundant) {
			t.Fatalf("L2 directives repeat shared delegation policy: %q", redundant)
		}
	}
}

func TestPlanLocationIsStatedOnce(t *testing.T) {
	assembled := assembleWithXML("soul", "", "", "", "teams", "", "/plans", "/work", "/explore", nil, nil)
	if got := strings.Count(assembled, "Never duplicate a cloud document locally"); got != 1 {
		t.Fatalf("plan/artifact storage precedence must appear once in L1, got %d", got)
	}
	for _, removed := range []string{"<plan_before_action>", "<exploration_artifacts>"} {
		if strings.Contains(assembled, removed) {
			t.Fatalf("redundant section %q must not be injected", removed)
		}
	}
}
