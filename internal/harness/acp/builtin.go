package acp

import "github.com/xiaobaitu/soloqueue/internal/harness"

// Agy returns the driver of Antigravity CLI (agy).
func Agy() Driver {
	return Driver{id: harness.Agy, command: []string{"agy", "acp"}, quirks: quirks{
		login: "agy acp --login", minMajor: 1, update: "agy update",
	}}
}

// CodeBuddy returns the driver of CodeBuddy Code.
func CodeBuddy() Driver {
	return Driver{id: harness.CodeBuddy, command: []string{"codebuddy", "--acp"}, quirks: quirks{
		login: "codebuddy", minMajor: 1, update: "codebuddy update",
	}}
}
