package session

import (
	"strings"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/msgsource"
)

// PendingMessage retains temporal metadata while a busy session delays input.
type PendingMessage struct {
	Prompt          string
	RequestID       string
	ReceivedAt      time.Time
	ExposeTimestamp bool
	Source          *msgsource.Source
}

// PendingDrain is the single aggregate user turn produced by Drain.
type PendingDrain struct {
	Content    string
	Parts      []PendingMessage
	RequestIDs []string
}

// PendingQueue holds user messages that arrived while the session is busy.
// They are drained before the next LLM API call inside the agent's tool loop,
// so the LLM sees all queued messages batched together in a single turn.
type PendingQueue struct {
	mu   sync.Mutex
	msgs []PendingMessage
}

// Enqueue adds legacy or internal input without temporal exposure.
func (q *PendingQueue) Enqueue(prompt string) {
	q.EnqueueMessage(PendingMessage{Prompt: prompt})
}

// EnqueueMessage adds input while retaining its temporal metadata.
func (q *PendingQueue) EnqueueMessage(msg PendingMessage) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.msgs = append(q.msgs, msg)
}

// Drain returns all pending messages as the same single aggregate user turn
// used by the original queue behavior, and clears the queue.
func (q *PendingQueue) Drain() PendingDrain {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.msgs) == 0 {
		return PendingDrain{}
	}
	parts := append([]PendingMessage(nil), q.msgs...)
	contents := make([]string, len(parts))
	requestIDs := make([]string, 0, len(parts))
	for i, part := range parts {
		contents[i] = part.Prompt
		if part.RequestID != "" {
			requestIDs = append(requestIDs, part.RequestID)
		}
	}
	q.msgs = q.msgs[:0]
	return PendingDrain{Content: strings.Join(contents, "\n\n"), Parts: parts, RequestIDs: requestIDs}
}

// HasPending returns true if there are queued messages.
func (q *PendingQueue) HasPending() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.msgs) > 0
}

// hasContinuationInput drops the same stale control command that the model
// boundary would discard. Such a queue must not start an empty follow-up turn.
func (q *PendingQueue) hasContinuationInput() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	contents := make([]string, len(q.msgs))
	for i, msg := range q.msgs {
		contents[i] = msg.Prompt
	}
	content := strings.TrimSpace(strings.Join(contents, "\n\n"))
	if content == "" || isPendingControlCommand(content) {
		q.msgs = nil
	}
	return len(q.msgs) > 0
}

func isPendingControlCommand(content string) bool {
	switch strings.ToLower(strings.TrimSpace(content)) {
	case "/cancel", "/compact", "/help", "/?", "/clear", "/version":
		return true
	default:
		return false
	}
}

// Len returns the number of queued messages.
func (q *PendingQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.msgs)
}
