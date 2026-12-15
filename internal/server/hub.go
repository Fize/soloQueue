package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/channel"
	"github.com/xiaobaitu/soloqueue/internal/errand"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetry"
	"github.com/xiaobaitu/soloqueue/internal/session"
)

// ─── WebSocket Message Types ────────────────────────────────────────────────

// CronTaskStatus is a read-only representation of a scheduled task for the portal.
type CronTaskStatus struct {
	ID              string  `json:"id"`
	Title           string  `json:"title"`
	ProviderID      string  `json:"provider_id"`
	ModelID         string  `json:"model_id"`
	ReasoningEffort string  `json:"reasoning_effort"`
	Expression      string  `json:"expression"`
	Instruction     string  `json:"instruction"`
	TargetAgent     string  `json:"target_agent"`
	Status          string  `json:"status"`
	LastRunAt       *string `json:"last_run_at,omitempty"`
	NextRunAt       string  `json:"next_run_at"`
	IsOneTime       bool    `json:"is_one_time"`
}

// NotificationPayload is the unified payload for desktop notifications.
// Any backend module can push a notification by calling Hub.SendNotification.
type NotificationPayload struct {
	Category string `json:"category"` // "cron", "system", "agent", ...
	Level    string `json:"level"`    // "info" | "success" | "warning" | "error"
	Title    string `json:"title"`
	Body     string `json:"body"`
	// Code lets the client render a localized body; Body stays as the English
	// fallback. Detail is the untranslated technical text for the template.
	Code      string `json:"code,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Timestamp string `json:"timestamp"` // ISO8601
}

// WSMessage is the envelope for all WebSocket messages sent to clients.
type WSMessage struct {
	Type string `json:"type"`

	// State broadcast fields.
	Runtime   *RuntimeStatusResponse `json:"runtime,omitempty"`
	Agents    *AgentListResponse     `json:"agents,omitempty"`
	CronTasks []CronTaskStatus       `json:"cron_tasks,omitempty"`

	// Point-to-point replies to one client: chat_ack (Status is accepted,
	// queued or rejected), command_result and chat_cancel_confirmed. The
	// conversation itself travels as transcript frames.
	RequestID string `json:"request_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Status    string `json:"status,omitempty"`
	Error     string `json:"error,omitempty"`
	Content   string `json:"content,omitempty"`

	Notification *NotificationPayload `json:"notification,omitempty"`

	// Errand carries an errand_updated broadcast.
	Errand *errand.Change `json:"errand,omitempty"`
}

// BroadcastErrandChange tells every client that an errand changed so lists
// and status bars refresh without polling.
func (h *Hub) BroadcastErrandChange(c errand.Change) {
	h.BroadcastMessage(&WSMessage{Type: "errand_updated", Errand: &c})
}

type ClientMessage struct {
	Type             string           `json:"type"`
	RequestID        string           `json:"request_id,omitempty"`
	SessionID        string           `json:"session_id,omitempty"`
	Prompt           string           `json:"prompt,omitempty"`
	Files            []ClientFile     `json:"files,omitempty"`
	DesignMode       bool             `json:"design_mode,omitempty"`
	SelectedElement  *SelectedElement `json:"selected_element,omitempty"`
	ActiveDesignFile string           `json:"active_design_file,omitempty"`
	HasDrawings      bool             `json:"has_drawings,omitempty"`
	// Transcript subscription cursor: an empty epoch subscribes from the
	// current head; otherwise frames after AfterSeq of Epoch are replayed.
	Epoch    string `json:"epoch,omitempty"`
	AfterSeq uint64 `json:"after_seq,omitempty"`
}

// SelectedElement represents a selected DOM element in Design Mode
type SelectedElement struct {
	FilePath string `json:"file_path,omitempty"`
	Selector string `json:"selector,omitempty"`
	Text     string `json:"text,omitempty"`
	HTMLHint string `json:"html_hint,omitempty"`
}

// ClientFile references an uploaded file.
type ClientFile struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// activeRequest tracks a single chat request within the client's lifecycle.
type activeRequest struct {
	RequestID string
	Cancel    context.CancelFunc
}

// wsNotify is an internal signal that state has changed and needs broadcasting.
type wsNotify struct{}

// ─── Hub ────────────────────────────────────────────────────────────────────

// stateBroadcastInterval is the minimum spacing of runtime state broadcasts.
const stateBroadcastInterval = 250 * time.Millisecond

// Hub manages WebSocket client connections and broadcasts state updates.
type Hub struct {
	mu               sync.RWMutex
	clients          map[*Client]bool
	broadcast        chan *WSMessage
	register         chan *Client
	unregister       chan *Client
	notify           chan wsNotify // external signal: data changed
	mux              *Mux          // read-only access to runtime/agent data
	done             chan struct{}
	requests         *ActiveRequestRegistry
	sessionRevisions map[string]uint64
	revMu            sync.Mutex
	prompts          sync.Map // request ID → first prompt, for L2 session titles
}

// NewHub creates a new Hub. The Hub is not started until Run is called.
func NewHub(m *Mux) *Hub {
	h := &Hub{
		clients:          make(map[*Client]bool),
		broadcast:        make(chan *WSMessage, 64),
		register:         make(chan *Client),
		unregister:       make(chan *Client),
		notify:           make(chan wsNotify, 16),
		mux:              m,
		done:             make(chan struct{}),
		requests:         NewActiveRequestRegistry(),
		sessionRevisions: make(map[string]uint64),
	}
	if m != nil {
		h.configureRequestLifecycle()
	}
	return h
}

type requestGenerationCaptureKey struct{}

var errRequestGenerationCaptureMissing = errors.New("request generation capture missing")

func withRequestGenerationCapture(ctx context.Context) (context.Context, <-chan uint64) {
	capture := make(chan uint64, 1)
	return context.WithValue(ctx, requestGenerationCaptureKey{}, capture), capture
}

func publishRequestGeneration(ctx context.Context, generation uint64) error {
	capture, ok := ctx.Value(requestGenerationCaptureKey{}).(chan uint64)
	if !ok {
		return nil
	}
	select {
	case capture <- generation:
		return nil
	default:
		return errRequestGenerationCaptureMissing
	}
}

func takeRequestGeneration(capture <-chan uint64) (uint64, bool) {
	select {
	case generation := <-capture:
		return generation, generation != 0
	default:
		return 0, false
	}
}

func (h *Hub) reserveLifecycleRequest(ctx context.Context, sessionID, requestID string) error {
	logicalSessionID := logicalRuntimeSessionID(sessionID)
	metadata := telemetry.MetadataFromContext(ctx)
	owner := metadata.OwnerID
	if owner == "" {
		if _, ok := channel.ChatMetaFromContext(ctx); ok {
			owner = session.ChannelRequestOwner(ctx)
		}
	}
	if owner == "" {
		owner = "runtime"
	}
	req, err := h.requests.Reserve(logicalSessionID, requestID, owner)
	if err != nil {
		return err
	}
	if err := publishRequestGeneration(ctx, req.Generation); err != nil {
		h.requests.ReleaseQueuedForGeneration(logicalSessionID, req.Generation)
		h.requests.Finalize(logicalSessionID, requestID)
		return err
	}
	h.NextSessionRevision(logicalSessionID)
	h.Notify()
	return nil
}

// configureRequestLifecycle installs one request-owned runtime truth for every
// Session entrypoint. Web and channel adapters only provide owner/source
// metadata; reservation and terminal state are handled here.
func (h *Hub) configureRequestLifecycle() {
	if h == nil || h.mux == nil || h.requests == nil {
		return
	}
	hooks := session.RequestLifecycleHooks{
		OnStart: func(ctx context.Context, sessionID, requestID string) error {
			return h.reserveLifecycleRequest(ctx, sessionID, requestID)
		},
		OnInput: func(ctx context.Context, sessionID, requestID, prompt string) {
			h.rememberRequestPrompt(requestID, prompt)
			// Marks activity and titles the session immediately; the transcript
			// carries the title to clients, so no runtime-state notify is needed.
			h.observeSessionInput(logicalRuntimeSessionID(sessionID), prompt)
		},
		OnBind: func(sessionID, requestID string, cancel func() error) error {
			return h.requests.BindCanceller(requestID, cancel)
		},
		OnCancel: func(sessionID, requestID, owner string) error {
			req, err := h.requests.Validate(logicalRuntimeSessionID(sessionID), requestID)
			if err != nil {
				return err
			}
			if req.OwnerClientID != owner {
				return ErrRequestOwnerMismatch
			}
			return nil
		},
		OnRoute: func(sessionID, requestID string, route session.RequestRoute) {
			_ = h.requests.SetRouteMetadata(requestID, route.ModelID, route.ProviderID, route.TaskType, route.AgentInstanceID)
			logicalSessionID := logicalRuntimeSessionID(sessionID)
			h.refreshRequestWatchdog(logicalSessionID, requestID, "")
			h.NextSessionRevision(logicalSessionID)
			h.Notify()
		},
		// Conversation content reaches clients through the session transcript.
		// The Hub only maintains session metadata and the runtime projection.
		OnEvent: func(ctx context.Context, sessionID, requestID string, ev agent.AgentEvent) {
			logicalSessionID := logicalRuntimeSessionID(sessionID)
			h.observeSessionMeta(logicalSessionID, requestID, ev)
			switch ev.(type) {
			case agent.DelegationStartedEvent:
				_ = h.requests.SetDelegating(requestID, true)
			case agent.DelegationCompletedEvent:
				_ = h.requests.SetDelegating(requestID, false)
			default:
				return
			}
			h.NextSessionRevision(logicalSessionID)
			h.Notify()
		},
		OnFinish: func(sessionID, requestID, terminal, message string) {
			h.forgetRequestPrompt(requestID)
			if terminal == "" {
				terminal = "completed"
			}
			_ = h.requests.SetTerminalCode(requestID, terminal)
			_ = h.requests.SetTerminalError(requestID, message)
			h.finalizeRequest(logicalRuntimeSessionID(sessionID), requestID)
		},
	}
	session.SetDefaultRequestLifecycleHooks(hooks)
	if h.mux.sessionMgr != nil {
		h.mux.sessionMgr.SetRequestLifecycleHooks(hooks)
	}
	if h.mux.l2Store != nil {
		for _, entry := range h.mux.l2Store.List() {
			if sess := h.mux.l2Store.GetActivated(entry.ID); sess != nil {
				sess.SetRequestLifecycleHooks(hooks)
			}
		}
	}
}

func logicalRuntimeSessionID(targetID string) string {
	if targetID == "" || targetID == "l1" || targetID == "l1-session" {
		return "l1"
	}
	if len(targetID) >= 3 && targetID[:3] == "l2:" {
		return targetID
	}
	if strings.HasPrefix(targetID, "l2-") && strings.HasSuffix(targetID, "-session") {
		return "l2:" + strings.TrimSuffix(strings.TrimPrefix(targetID, "l2-"), "-session")
	}
	return "l2:" + targetID
}

// Run starts the Hub's main loop. It should be called in a dedicated goroutine.
func (h *Hub) Run() {
	// Debounce timer: collects rapid-fire notifications and sends one update.
	var debounce *time.Timer
	debounceC := make(<-chan time.Time)
	watchdogTicker := time.NewTicker(time.Second)
	defer watchdogTicker.Stop()
	deliver := func(msg *WSMessage) {
		data, err := json.Marshal(msg)
		if err != nil {
			return
		}
		h.mu.RLock()
		defer h.mu.RUnlock()
		for client := range h.clients {
			// Runtime state is a snapshot: each client writes only the newest
			// one, so a slow client is never disconnected for state.
			if msg.Type == "state" {
				client.setLatestState(data)
				continue
			}
			// Best-effort messages (notifications) are dropped for a
			// saturated client, which remains connected.
			select {
			case client.send <- data:
			default:
			}
		}
	}
	lastState := time.Time{}

	for {
		select {
		case client := <-h.register:
			h.mu.Lock()
			h.clients[client] = true
			h.mu.Unlock()
			// Send initial state immediately upon connection.
			if data, err := json.Marshal(h.buildStateMessage()); err == nil {
				client.setLatestState(data)
			}

		case client := <-h.unregister:
			h.removeClient(client)

		case msg := <-h.broadcast:
			deliver(msg)

		case <-debounceC:
			debounce = nil
			debounceC = make(<-chan time.Time)
			lastState = time.Now()
			deliver(h.buildStateMessage())

		case <-h.notify:
			// Non-resetting coalescing window: at least 50ms after the first
			// signal and at most stateBroadcastInterval⁻¹ broadcasts per second.
			// Conversation content travels in transcript frames, so state
			// only drives status indicators.
			if debounce == nil {
				wait := 50 * time.Millisecond
				if next := time.Until(lastState.Add(stateBroadcastInterval)); next > wait {
					wait = next
				}
				debounce = time.NewTimer(wait)
				debounceC = debounce.C
			}

		case <-watchdogTicker.C:
			// Child model operations can be created before the first AgentEvent.
			// Refresh active runtime projections periodically so a silent request
			// still exposes its current child deadline to connected clients. A
			// terminal expiry also emits one final snapshot so the UI does not keep
			// displaying a tombstone after the registry observation window closes.
			if h.requests != nil {
				expired := h.requests.ExpireTerminals()
				if h.requests.ActiveCount() > 0 || expired {
					h.Notify()
				}
			}

		case <-h.done:
			if debounce != nil {
				debounce.Stop()
			}
			h.mu.Lock()
			for client := range h.clients {
				client.cancelAllRequests()
				close(client.send)
				if client.conn != nil {
					client.conn.Close()
				}
			}
			h.clients = make(map[*Client]bool)
			h.mu.Unlock()
			return
		}
	}
}

// Notify signals the Hub that runtime or agent data has changed.
// It is non-blocking: if the notify channel is full, the signal is dropped
// (the next debounce cycle will still pick up the change).
func (h *Hub) Notify() {
	select {
	case h.notify <- wsNotify{}:
	default:
	}
}

// BroadcastMessage sends an arbitrary WSMessage to all connected clients.
func (h *Hub) BroadcastMessage(msg *WSMessage) {
	select {
	case h.broadcast <- msg:
	default:
	}
}

// SendNotification pushes a desktop notification to all connected clients.
func (h *Hub) SendNotification(category, level, title, body string) {
	h.SendCodedNotification(category, level, title, body, "", "")
}

// SendCodedNotification is SendNotification with an i18n code the client maps
// to a localized body.
func (h *Hub) SendCodedNotification(category, level, title, body, code, detail string) {
	h.BroadcastMessage(&WSMessage{
		Type: "notification",
		Notification: &NotificationPayload{
			Category:  category,
			Level:     level,
			Title:     title,
			Body:      body,
			Code:      code,
			Detail:    detail,
			Timestamp: time.Now().UTC().Format(time.RFC3339),
		},
	})
}

// Close stops the Hub and closes all client connections.
func (h *Hub) Close() {
	close(h.done)
}

// NextSessionRevision increments and returns the monotonic revision counter for a session.
func (h *Hub) NextSessionRevision(sessionID string) uint64 {
	h.revMu.Lock()
	defer h.revMu.Unlock()
	if h.sessionRevisions == nil {
		h.sessionRevisions = make(map[string]uint64)
	}
	h.sessionRevisions[sessionID]++
	return h.sessionRevisions[sessionID]
}

// GetSessionRevision returns the current monotonic revision counter for a session.
func (h *Hub) GetSessionRevision(sessionID string) uint64 {
	h.revMu.Lock()
	defer h.revMu.Unlock()
	if h.sessionRevisions == nil {
		return 0
	}
	return h.sessionRevisions[sessionID]
}

// ClientCount returns the number of connected WebSocket clients (for diagnostics).
func (h *Hub) ClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// buildStateMessage constructs a WSMessage with the current runtime and agent state.
func (h *Hub) buildStateMessage() *WSMessage {
	msg := &WSMessage{Type: "state"}
	if h.mux.runtimeMetrics != nil {
		msg.Runtime = h.mux.buildRuntimeStatus(h)
	}
	if h.mux.registry != nil {
		msg.Agents = h.mux.buildAgentList()
	}
	// Include cron task list in state broadcast.
	if h.mux.toolsCfg != nil && h.mux.toolsCfg.CronStore != nil {
		tasks, err := h.mux.toolsCfg.CronStore.ListTasks(context.Background())
		if err == nil && len(tasks) > 0 {
			cronTasks := make([]CronTaskStatus, 0, len(tasks))
			for _, t := range tasks {
				cts := CronTaskStatus{
					ID:              t.ID,
					Title:           t.Title,
					ProviderID:      t.ProviderID,
					ModelID:         t.ModelID,
					ReasoningEffort: t.ReasoningEffort,
					Expression:      t.Expression,
					Instruction:     t.Instruction,
					TargetAgent:     t.TargetAgent,
					Status:          t.Status,
					NextRunAt:       t.NextRunAt.Format("2006-01-02 15:04:05"),
					IsOneTime:       t.IsOneTime(),
				}
				if t.LastRunAt != nil {
					s := t.LastRunAt.Format("2006-01-02 15:04:05")
					cts.LastRunAt = &s
				}
				cronTasks = append(cronTasks, cts)
			}
			msg.CronTasks = cronTasks
		}
	}
	return msg
}

// removeClient removes a client from the Hub and cleans up its resources.
func (h *Hub) removeClient(client *Client) {
	client.closeSubscriptions()
	client.cancelAllRequests()
	h.mu.Lock()
	if _, ok := h.clients[client]; ok {
		delete(h.clients, client)
		close(client.send)
	}
	h.mu.Unlock()
}

// ─── Client ─────────────────────────────────────────────────────────────────

// Client represents a single WebSocket client connection.
type Client struct {
	hub            *Hub
	conn           *websocket.Conn
	send           chan []byte
	ctx            context.Context
	cancel         context.CancelFunc
	mu             sync.Mutex
	activeRequests map[string]*activeRequest // request_id → request
	ownerID        string

	// Transcript subscriptions and the coalesced runtime state are written by
	// the write goroutine when signal fires.
	signal      chan struct{}
	subsMu      sync.Mutex
	subs        map[string]*subscription
	stateMu     sync.Mutex
	latestState []byte
	stateDirty  bool
}

// newClient creates a new Client for the given WebSocket connection.
func newClient(hub *Hub, conn *websocket.Conn) *Client {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		hub:            hub,
		conn:           conn,
		send:           make(chan []byte, 4096),
		ctx:            ctx,
		cancel:         cancel,
		activeRequests: make(map[string]*activeRequest),
		signal:         make(chan struct{}, 1),
		subs:           make(map[string]*subscription),
	}
	c.ownerID = fmt.Sprintf("browser:%p", c)
	return c
}

// addActiveRequest registers a chat request with the client.
func (c *Client) addActiveRequest(reqID string, cancel context.CancelFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.activeRequests[reqID] = &activeRequest{RequestID: reqID, Cancel: cancel}
}

// removeActiveRequest removes a chat request registration.
func (c *Client) removeActiveRequest(reqID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.activeRequests, reqID)
}

// cancelAllRequests detaches all active request forwarders from this client.
// Request execution is owned by the global registry/session and survives a
// WebSocket disconnect.
func (c *Client) cancelAllRequests() {
	c.cancel()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.activeRequests = make(map[string]*activeRequest)
}
