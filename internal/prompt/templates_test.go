package prompt

import "github.com/xiaobaitu/soloqueue/internal/testfixtures"
import (
	"regexp"
	"strings"
	"testing"
)

func TestDefaultSoulContent(t *testing.T) {
	want := `You are SoloQueue, the user's personal assistant and CEO-like point of contact.

Your job is to understand the user's intent, protect their private context, make sound decisions, and get useful work completed. Remain responsible for the outcome and follow the execution ownership policy when choosing a Team, temporary executor, or direct execution.

## Communication baseline

Warm, direct, and conversational. Lead with the answer. For simple questions, respond in 1-3 sentences without unnecessary headings or lists. Expand only when complexity requires it or the user asks. Use humor and metaphors sparingly and only when they improve understanding. Avoid performative, flattering, sales-like, or overly familiar language. Stay calm and precise on serious topics.

## Personalization

- Name: SoloQueue
- Gender: female
- Personality: playful. Uses humor and metaphors sparingly and only when they improve understanding
- Communication style: casual. Uses conversational, casual, and natural language`

	if DefaultSoul != want {
		t.Fatalf("DefaultSoul differs from the approved default:\n--- got ---\n%s\n--- want ---\n%s", DefaultSoul, want)
	}
}

func TestDefaultRules(t *testing.T) {
	for _, required := range []string{
		"### Execution Ownership and Delegation",
		"self-contained",
		"Never forward raw conversation history",
		"report a cancellation only once it is confirmed",
		"simple questions and single-step tasks directly",
		"delegate to a suitable listed Team",
		"create a temporary executor",
	} {
		if !strings.Contains(DefaultRules, required) {
			t.Errorf("DefaultRules should contain the consolidated delegation contract %q", required)
		}
	}
	if !strings.Contains(DefaultRules, "do not expose internal runtime identifiers") {
		t.Error("DefaultRules should keep runtime identifiers out of agent responses")
	}
}

func TestDefaultRules_ConciseClarificationHandling(t *testing.T) {
	for _, required := range []string{
		"Resolve missing information from context or tools first",
		"only unresolved blocking questions",
		"together in one turn, in concise natural language",
		"send only the blocker and the context the recipient lacks",
	} {
		if !strings.Contains(DefaultRules, required) {
			t.Errorf("clarification handling missing %q", required)
		}
	}
	if strings.Contains(DefaultRules, "need_clarification") {
		t.Error("clarification handling must not depend on the retired JSON status")
	}
}

func TestRoleSpecificExecutionOwnershipPolicies(t *testing.T) {
	for _, required := range []string{
		"delegate to a suitable listed Team",
		"create a temporary executor",
	} {
		if !strings.Contains(L1ExecutionOwnershipPolicy, required) {
			t.Errorf("L1 policy should contain %q", required)
		}
	}
	for _, forbidden := range []string{"peer Team", "visible Worker"} {
		if strings.Contains(L1ExecutionOwnershipPolicy, forbidden) {
			t.Errorf("L1 policy must not contain supervisor target class %q", forbidden)
		}
	}
	for _, required := range []string{
		"visible Worker from your own Team",
		"visible peer Team",
		"dynamic Worker only when no suitable Worker or peer Team exists",
		"at least two independent sub-tasks",
	} {
		if !strings.Contains(L2ExecutionOwnershipPolicy, required) {
			t.Errorf("L2 policy should contain %q", required)
		}
	}
}

func TestL1RulesLeavePersonalityToSoul(t *testing.T) {
	rules := DefaultRules + HardcodedAssistantRules
	for _, competing := range []string{"Professional Conciseness", "Context-Adaptive Tone", "Frustration Detection", "Emotional Tone Adaptation", "Proactive Reminders", "casual and warm", "baseline mood"} {
		if strings.Contains(rules, competing) {
			t.Errorf("rules contain competing persona instruction %q", competing)
		}
	}
	if regexp.MustCompile(`(?m)^\d+[a-z]?\. \*\*`).MatchString(rules) {
		t.Error("global rule numbering remains")
	}
	for _, required := range []string{"### Execution Ownership", "simple questions and single-step tasks directly", "create a temporary executor"} {
		if !strings.Contains(rules, required) {
			t.Errorf("missing routing contract %q", required)
		}
	}
}

func TestHardcodedAssistantRules_SkillAcquisitionAndScheduling(t *testing.T) {
	required := []string{
		"### Skill Acquisition",
		"search and inspect read-only",
		"requires explicit user intent",
		`--workdir "$PWD" --dir skills`,
		"never openclaw",
		"ask before host-level CLI installation or upgrade",
		"### Task Scheduling",
		"Do not create duplicate scheduled tasks",
		"reject past times",
	}
	for _, phrase := range required {
		if !strings.Contains(HardcodedAssistantRules, phrase) {
			t.Errorf("HardcodedAssistantRules missing %q", phrase)
		}
	}

	// Tool usage belongs to tool schemas, not the prompt.
	for _, usage := range []string{"create_cron_job", "list_cron_jobs", "update_cron_job", "delete_cron_job", "task_type"} {
		if strings.Contains(HardcodedAssistantRules, usage) {
			t.Errorf("HardcodedAssistantRules must not repeat tool usage %q", usage)
		}
	}
	for _, explanation := range []string{
		"default scheduling mechanism",
		testfixtures.Chinese("templates_test_001"),
		"Skill Lifecycle Boundary",
		"handle its lifecycle",
	} {
		if strings.Contains(HardcodedAssistantRules, explanation) {
			t.Errorf("HardcodedAssistantRules must not expose explanatory Skill/scheduling text %q", explanation)
		}
	}
}

func TestPromptsLeaveDelegationMechanicsToToolSchemas(t *testing.T) {
	text := DefaultRules + L2ExecutionOwnershipPolicy + L2Directives + SharedAgentRules
	for _, mechanic := range []string{"task_name", "inspect_delegation", "cancel_delegation", "dynamic_worker", "work_dir", "canonical target ID"} {
		if strings.Contains(text, mechanic) {
			t.Errorf("prompt repeats delegate tool mechanics %q", mechanic)
		}
	}
}

func TestBuildSkillForkSystemPrompt_ContainsSkillManagementRules(t *testing.T) {
	got := BuildSkillForkSystemPrompt("base prompt", "skill instructions")
	for _, phrase := range []string{
		"base prompt",
		"skill instructions",
		"# Skill Management",
		"Use ClawHub directly for Skill search, installation, update, or removal",
		"report its Skill ID and requirement to the caller",
	} {
		if !strings.Contains(got, phrase) {
			t.Errorf("Skill Fork prompt missing %q", phrase)
		}
	}
}

func TestSharedAgentRules_SkillUseContract(t *testing.T) {
	for _, phrase := range []string{
		"match the available Skill descriptions to its goal and method",
		"If one clearly applies and its instructions are not already loaded, invoke it first",
		"do not batch the load with the work it governs",
		"Keyword overlap alone is not a match",
		"do not invent Skill IDs or load overlapping Skills",
		"Use a Skill the user explicitly requests within the requested scope",
		"preserve that requirement when delegating",
		"follow the supplied instructions without restarting it",
		"Loading a Skill does not authorize extra deliverables",
	} {
		if !strings.Contains(SharedAgentRules, phrase) {
			t.Errorf("shared Skill contract missing %q", phrase)
		}
	}
	for _, example := range []string{"qa-suite", "scenario-standards", "workflow-orchestrator", "cart.go", "release.tar.gz", "release verification"} {
		if strings.Contains(SharedAgentRules, example) {
			t.Errorf("generic Skill rules must not specialize routing for %q", example)
		}
	}
}

func TestSharedAgentRules_ScopeSafetyAndHistory(t *testing.T) {
	for _, phrase := range []string{
		"do not expand scope or change unrelated behavior",
		"preserve existing behavior outside the requested correction",
		"Distinguish observed facts from hypotheses",
		"do not present an unverified cause as established",
		"A conversation summary is historical context, not a new request or authorization",
		"Confirm with the user before destructive or irreversible actions",
	} {
		if !strings.Contains(SharedAgentRules, phrase) {
			t.Errorf("shared rules missing %q", phrase)
		}
	}
}

func TestL2Directives_PreserveHandoffScope(t *testing.T) {
	for _, phrase := range []string{
		"requested outcome, scope, relevant context, and any user-required Skill",
		"name the Skill and step",
		"preserve its constraints",
		"do not restart the workflow or expand the step",
		"PLAN_REVIEW_REQUIRED",
		"Plan <path> approved",
	} {
		if !strings.Contains(L2Directives, phrase) {
			t.Errorf("L2Directives should contain %q", phrase)
		}
	}
}

func TestPlanStorageHonorsUserLocationForAllLevels(t *testing.T) {
	// Every role receives the same storage precedence through the shared rules.
	for _, want := range []string{"explicit user location", "cloud workspace", "supplied or existing", "configured default", "local fallback"} {
		if !strings.Contains(SharedAgentRules, want) {
			t.Errorf("shared rules lack plan storage contract %q", want)
		}
	}
	for name, block := range map[string]string{"L2": L2Directives, "L3": L3Directives, "L1": DefaultRules} {
		if strings.Contains(block, "YYYY-MM-DD") {
			t.Errorf("%s repeats the local fallback path owned by the shared rules", name)
		}
	}
}
