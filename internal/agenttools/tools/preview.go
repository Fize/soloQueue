package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetryctx"
	"github.com/xiaobaitu/soloqueue/internal/preview"
)

// PreviewService is the part of *preview.Manager the Preview tool uses.
type PreviewService interface {
	Start(ctx context.Context, req preview.StartRequest) (preview.Preview, error)
	Stop(ctx context.Context, id string) error
	List() []preview.Preview
	Get(id string) (preview.Preview, bool)
	Logs(id string, tailBytes int) (string, error)
}

const previewLogTail = 4 << 10

type previewTool struct{ cfg Config }

func newPreviewTool(cfg Config) *previewTool { return &previewTool{cfg: cfg} }

func (previewTool) Name() string { return "Preview" }

func (previewTool) Description() string {
	return "Run a local dev server so the user can open it in a browser, including from their phone through the console's domain. " +
		"Actions: start (run `command` in its own process group and wait until its port accepts connections), stop, list, logs. " +
		"A free port is exported as $PORT: the server must listen on it, e.g. `pnpm dev --port $PORT --strictPort` (Vite), " +
		"`pnpm next dev -p $PORT`, `python3 -m http.server $PORT`. If the command uses a fixed port, pass it as `port` instead. " +
		"Do not background the command yourself (no `&`/nohup); start returns once the server is up and the process keeps running after this call. " +
		"The preview is served at the console's hostname with its leftmost label replaced by host_label (p-<id>). " +
		"Vite HMR behind HTTPS needs `server.hmr.clientPort: 443`. Previews are not stopped automatically: stop the ones you no longer need."
}

func (previewTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
  "type":"object",
  "properties":{
    "action":{"type":"string","enum":["start","stop","list","logs"]},
    "command":{"type":"string","description":"start: shell command that runs the dev server in the foreground and listens on $PORT"},
    "working_directory":{"type":"string","description":"start: directory to run in; defaults to the session working directory, relative paths resolve against it"},
    "name":{"type":"string","description":"start: short label shown in the console; defaults to the directory name"},
    "port":{"type":"integer","description":"start: the port the command listens on when it cannot use $PORT"},
    "id":{"type":"string","description":"stop / logs: preview id, with or without the p- prefix"}
  },
  "required":["action"]
}`)
}

type previewArgs struct {
	Action           string `json:"action"`
	Command          string `json:"command"`
	WorkingDirectory string `json:"working_directory"`
	Name             string `json:"name"`
	Port             int    `json:"port"`
	ID               string `json:"id"`
}

type previewView struct {
	ID        string `json:"id"`
	HostLabel string `json:"host_label"`
	LocalURL  string `json:"local_url,omitempty"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Port      int    `json:"port"`
	WorkDir   string `json:"work_dir,omitempty"`
	Command   string `json:"command,omitempty"`
	ExitCode  *int   `json:"exit_code,omitempty"`
	Mine      bool   `json:"started_by_this_session,omitempty"`
}

func (t *previewTool) view(ctx context.Context, p preview.Preview) previewView {
	v := previewView{
		ID: p.ID, HostLabel: preview.HostLabel(p.ID), Name: p.Name, Status: string(p.Status),
		Port: p.Port, WorkDir: p.WorkDir, Command: p.Command, ExitCode: p.ExitCode,
	}
	if t.cfg.PreviewConsolePort > 0 {
		v.LocalURL = "http://" + preview.HostLabel(p.ID) + ".localhost:" + strconv.Itoa(t.cfg.PreviewConsolePort) + "/"
	}
	if owner := telemetryctx.FromContext(ctx).SessionID; owner != "" && owner == p.OwnerID {
		v.Mine = true
	}
	return v
}

func (t *previewTool) Execute(ctx context.Context, raw string) (string, error) {
	if err := ctxErrOrNil(ctx); err != nil {
		return "", err
	}
	if t.cfg.Previews == nil {
		return "", fmt.Errorf("previews are not available")
	}
	var a previewArgs
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidArgs, err)
	}
	id := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(a.ID)), preview.HostPrefix)

	switch a.Action {
	case "start":
		// A scheduled run has nobody to look at the page or stop the server.
		if iface.IsCronExecution(ctx) {
			return "", fmt.Errorf("Preview is not available in scheduled task runs")
		}
		wd := t.cfg.WorkDir
		if dir := strings.TrimSpace(a.WorkingDirectory); dir != "" {
			abs, err := absPath(dir, t.cfg.WorkDir)
			if err != nil {
				return "", err
			}
			wd = abs
		}
		p, err := t.cfg.Previews.Start(ctx, preview.StartRequest{
			Name: a.Name, Command: a.Command, WorkDir: wd, Port: a.Port,
			OwnerID: telemetryctx.FromContext(ctx).SessionID,
		})
		if err != nil && p.ID == "" {
			if errors.Is(err, preview.ErrInvalid) {
				return "", fmt.Errorf("%w: %v", ErrInvalidArgs, err)
			}
			return "", err
		}
		out := map[string]any{"preview": t.view(ctx, p)}
		if err != nil || p.Status != preview.StatusRunning {
			logs, _ := t.cfg.Previews.Logs(p.ID, previewLogTail)
			out["log_tail"] = logs
		}
		switch {
		case err != nil:
			out["error"] = err.Error()
		case p.Status == preview.StatusStarting:
			out["note"] = "the port is not accepting connections yet; check again with action=list or logs"
		}
		return marshalPreview(out)

	case "stop":
		if id == "" {
			return "", fmt.Errorf("%w: id is required", ErrInvalidArgs)
		}
		if err := t.cfg.Previews.Stop(ctx, id); err != nil {
			return "", err
		}
		return marshalPreview(map[string]any{"stopped": preview.HostLabel(id)})

	case "list":
		views := []previewView{}
		for _, p := range t.cfg.Previews.List() {
			views = append(views, t.view(ctx, p))
		}
		return marshalPreview(map[string]any{"previews": views})

	case "logs":
		if id == "" {
			return "", fmt.Errorf("%w: id is required", ErrInvalidArgs)
		}
		p, ok := t.cfg.Previews.Get(id)
		if !ok {
			return "", preview.ErrNotFound
		}
		logs, err := t.cfg.Previews.Logs(id, previewLogTail)
		if err != nil {
			return "", err
		}
		return marshalPreview(map[string]any{"preview": t.view(ctx, p), "log_tail": logs})
	}
	return "", fmt.Errorf("%w: unknown action %q", ErrInvalidArgs, a.Action)
}

func marshalPreview(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
