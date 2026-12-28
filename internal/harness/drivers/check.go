package drivers

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/infra/process"
)

// State says whether a harness can be used.
type State string

const (
	Ready        State = "ready"
	NotInstalled State = "not_installed"
	NotSignedIn  State = "not_signed_in"
	Failed       State = "failed" // too old, or it did not start
)

// Status is the result of Check.
type Status struct {
	State   State  `json:"state"`
	Path    string `json:"path,omitempty"` // the program that was found
	Version string `json:"version,omitempty"`
	// Detail explains every state but Ready.
	Detail string `json:"detail,omitempty"`
	// Command signs in, when that is what is missing.
	Command string          `json:"command,omitempty"`
	Models  []harness.Model `json:"models"`
}

// Check finds out whether a harness is installed and signed in, and what it
// offers. It costs no usage: no model is called.
func Check(ctx context.Context, id string, program harness.Program, procs *harness.Processes) (Status, error) {
	return CheckModel(ctx, id, program, procs, procs.Dir(), "")
}
func CheckModel(ctx context.Context, id string, program harness.Program, procs *harness.Processes, dir, model string) (Status, error) {
	driver, err := Lookup(id, program.Command)
	if err != nil {
		return Status{}, err
	}
	builtin, name := slices.Contains(IDs, id), id // built-in ids are the program names
	if !builtin {
		name = program.Command[0]
	}
	path, err := harness.Lookup(id, program.Path, name)
	if err != nil {
		return Status{State: NotInstalled, Detail: err.Error(), Models: []harness.Model{}}, nil
	}
	version := make(chan string, 1)
	if builtin {
		go func() { version <- programVersion(ctx, path, procs.Dir()) }()
	} else {
		version <- "" // the program may be a launcher such as npx
	}
	var models []harness.Model
	if acp, ok := driver.(interface {
		CheckModel(context.Context, string, *harness.Processes, string, string) ([]harness.Model, error)
	}); ok {
		models, err = acp.CheckModel(ctx, path, procs, dir, model)
	} else {
		models, err = driver.Check(ctx, path, procs)
		// Native drivers return all known levels. Only ACP needs a lazy lookup.
		for i := range models {
			if models[i].Efforts == nil {
				models[i].Efforts = []string{}
			}
		}
	}
	status := Status{State: Ready, Path: path, Version: <-version, Models: models}
	if status.Models == nil {
		status.Models = []harness.Model{}
	}
	var login *harness.NotLoggedInError
	switch {
	case errors.As(err, &login):
		status.State, status.Command, status.Detail = NotSignedIn, login.Command, err.Error()
	case err != nil:
		status.State, status.Detail = Failed, err.Error()
	case len(models) == 0 && builtin:
		status.State, status.Detail = Failed, fmt.Sprintf("%s reports no models", harness.DisplayName(id))
	}
	return status, nil
}

var versionNumber = regexp.MustCompile(`\d+\.\d+[\w.+-]*`)

func programVersion(ctx context.Context, path, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd, err := process.Command(ctx, path, []string{"--version"}, dir)
	if err != nil {
		return ""
	}
	cmd.Dir, cmd.WaitDelay = dir, time.Second
	out, err := cmd.CombinedOutput()
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return ""
	}
	return versionNumber.FindString(string(out))
}
