package harness

import (
	"errors"
	"os/exec"
)

// Every descendant belongs to the harness's job object, which process.Kill
// ends as a whole and the system ends when SoloQueue exits. No table is needed.

func interruptProcess(*exec.Cmd) {}

func terminate([]procID) {}

func listProcesses() (map[int]procInfo, error) {
	return nil, errors.New("not needed on windows")
}
