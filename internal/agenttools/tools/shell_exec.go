package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/infra/shell"
)

var useRTK = false

func init() {
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if _, err := exec.LookPath("rtk"); err == nil {
			useRTK = true
		}
	}
}

// IsRTKEnabled returns whether RTK is enabled (supported platform and rtk binary found).
func IsRTKEnabled() bool {
	return useRTK
}

// shellExecTool executes shell commands with blocklist checks.
//
// Schema:
//
//	{"command":"ls -la", "stdin":"optional stdin text"}
//
// Security:
//   - Commands matching ShellBlockRegexes are rejected immediately.
//   - Uses the platform shell.
//   - Timeout is controlled by the parent context (DefaultToolTimeout).
//   - stdout/stderr each have a ShellMaxOutput byte cap; overflow truncates and sets truncated=true.
//   - An optional Stdin string may be written to the subprocess stdin.
//
// Returns: {"exit_code":0,"stdout":"...","stderr":"...","truncated":false}
type shellExecTool struct {
	cfg          Config
	logger       *logger.Logger
	blockRegexes []*regexp.Regexp
	regErr       error // compilation error returned during Execute
}

func newShellExecTool(cfg Config) *shellExecTool {
	ensureExecutor(&cfg)
	t := &shellExecTool{cfg: cfg, logger: cfg.Logger}
	for _, r := range cfg.ShellBlockRegexes {
		re, err := regexp.Compile(r)
		if err != nil {
			t.regErr = fmt.Errorf("invalid ShellBlockRegex %q: %w", r, err)
			return t
		}
		t.blockRegexes = append(t.blockRegexes, re)
	}
	return t
}

func (shellExecTool) Name() string { return "Bash" }

func (shellExecTool) Description() string {
	return "Run a shell command. Commands matching the configured blocklist are rejected. " +
		"Uses " + shell.Description() + ". " +
		"Returns {exit_code,stdout,stderr,truncated}. " +
		"Supports optional working_directory parameter."
}

func (shellExecTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
  "type":"object",
  "properties":{
    "command":{"type":"string","description":"Shell command to execute"},
    "stdin":{"type":"string","description":"Optional stdin for the subprocess"},
    "working_directory":{"type":"string","description":"Optional working directory for the command. If set, the command runs from this directory; a relative path is resolved against the session working directory."}
  },
  "required":["command"]
}`)
}

type shellExecArgs struct {
	Command          string `json:"command"`
	Stdin            string `json:"stdin,omitempty"`
	WorkingDirectory string `json:"working_directory,omitempty"`
}

// ShellExitError accompanies a structured result when the command exits unsuccessfully.
type ShellExitError struct {
	ExitCode int
}

func (e *ShellExitError) Error() string {
	return fmt.Sprintf("command exited with code %d", e.ExitCode)
}

type shellExecResult struct {
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
}

func (t *shellExecTool) Execute(ctx context.Context, raw string) (string, error) {
	if err := ctxErrOrNil(ctx); err != nil {
		return "", err
	}
	if t.regErr != nil {
		return "", t.regErr
	}

	var a shellExecArgs
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidArgs, err)
	}
	if err := validateNotZeroLen("command", a.Command); err != nil {
		return "", err
	}

	// Blocklist check
	if matchesAny(a.Command, t.blockRegexes) {
		if t.logger != nil {
			t.logger.WarnContext(ctx, logger.CatTool, "shell: command blocked",
				"command", a.Command)
		}
		return "", fmt.Errorf("%w: %s", ErrCommandBlocked, a.Command)
	}

	cmdToRun := a.Command
	if useRTK {
		rewritten := rewriteCommand(ctx, t.cfg.Executor, cmdToRun)
		if rewritten != cmdToRun {
			if t.logger != nil {
				t.logger.InfoContext(ctx, logger.CatTool, "shell: rewritten by rtk",
					"original", cmdToRun, "rewritten", rewritten)
			}
			cmdToRun = rewritten
		}
	}

	if t.logger != nil {
		t.logger.InfoContext(ctx, logger.CatTool, "shell: executing",
			"command", cmdToRun)
	}
	start := time.Now()

	maxOut := t.cfg.ShellMaxOutput
	if maxOut <= 0 {
		maxOut = 256 << 10
	}

	// A relative working_directory is relative to the session's work dir,
	// like every other tool path, never to the server's own directory. An
	// errand agent passing "." must stay inside its worktree.
	wd := t.cfg.WorkDir
	if a.WorkingDirectory != "" {
		abs, err := absPath(a.WorkingDirectory, t.cfg.WorkDir)
		if err != nil {
			return "", err
		}
		wd = abs
	}
	res, err := t.cfg.Executor.RunCommand(ctx, cmdToRun, RunCommandOptions{
		Stdin:            a.Stdin,
		MaxOutput:        maxOut,
		WorkingDirectory: wd,
	})

	shellRes := shellExecResult{
		Stdout:    string(res.Stdout),
		Stderr:    string(res.Stderr),
		Truncated: res.Truncated,
	}

	if err != nil {
		return "", err
	}

	shellRes.ExitCode = res.ExitCode
	if t.logger != nil {
		if res.ExitCode != 0 {
			t.logger.DebugContext(ctx, logger.CatTool, "shell: non-zero exit",
				"command", cmdToRun,
				"exit_code", res.ExitCode,
				"duration_ms", time.Since(start).Milliseconds())
		} else {
			t.logger.InfoContext(ctx, logger.CatTool, "shell: completed",
				"command", cmdToRun,
				"exit_code", res.ExitCode,
				"duration_ms", time.Since(start).Milliseconds())
		}
	}
	b, _ := json.Marshal(shellRes)
	if res.ExitCode != 0 {
		return string(b), &ShellExitError{ExitCode: res.ExitCode}
	}
	return string(b), nil
}

func rewriteCommand(ctx context.Context, executor *Executor, cmd string) string {
	if executor == nil || !useRTK {
		return cmd
	}

	// Set a strict timeout of 500ms for rtk rewrite to avoid hanging.
	rewriteCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()

	process, err := executor.StartProcess(rewriteCtx, ProcessSpec{
		Command: "rtk",
		Args:    []string{"rewrite", cmd},
	})
	if err != nil {
		return cmd
	}
	type readResult struct {
		data []byte
		err  error
	}
	stdoutCh := make(chan readResult, 1)
	stderrCh := make(chan readResult, 1)
	go func() {
		data, readErr := io.ReadAll(io.LimitReader(process.Stdout(), 1<<20))
		stdoutCh <- readResult{data: data, err: readErr}
	}()
	go func() {
		data, readErr := io.ReadAll(io.LimitReader(process.Stderr(), 1<<20))
		stderrCh <- readResult{data: data, err: readErr}
	}()
	waitErr := process.Wait()
	stdout := <-stdoutCh
	<-stderrCh
	if waitErr != nil {
		exitErr, ok := waitErr.(interface{ ExitCode() int })
		if !ok || (exitErr.ExitCode() != 0 && exitErr.ExitCode() != 3) {
			return cmd
		}
	}
	if stdout.err != nil {
		return cmd
	}

	rewritten := strings.TrimSpace(string(stdout.data))
	if rewritten != "" {
		return rewritten
	}
	return cmd
}

// Compile-time checks
var _ Tool = (*shellExecTool)(nil)
