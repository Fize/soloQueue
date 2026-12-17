package slashcmd

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	listingTTL     = 2 * time.Minute
	minIDPrefixLen = 4
	shortIDLen     = 6
)

type listing struct {
	ids []string // index i holds the item numbered i+1
	at  time.Time
}

type listingCache struct {
	mu  sync.Mutex
	ttl time.Duration
	now func() time.Time
	m   map[string]listing
}

func newListingCache(ttl time.Duration) *listingCache {
	return &listingCache{ttl: ttl, now: time.Now, m: make(map[string]listing)}
}

func (c *listingCache) put(scope string, ids []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for k, l := range c.m {
		if now.Sub(l.at) > c.ttl {
			delete(c.m, k)
		}
	}
	c.m[scope] = listing{ids: ids, at: now}
}

func (c *listingCache) get(scope string) (listing, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	l, ok := c.m[scope]
	if !ok || c.now().Sub(l.at) > c.ttl {
		return listing{}, false
	}
	return l, true
}

func runCancel(ctx context.Context, d *Dispatcher, req Request, args []string) Result {
	t := req.Target
	if t.Work == nil || t.Cancel == nil {
		if len(args) > 0 && !(len(args) == 1 && strings.EqualFold(args[0], "all")) {
			return reply("Targeted cancellation is not available for this session. Use /cancel all.")
		}
		if t.CancelCurrent == nil {
			return reply("Cancellation is not available for this session.")
		}
		if err := t.CancelCurrent(); err != nil {
			return reply("Cancellation failed: " + err.Error())
		}
		return reply("Current task cancelled.")
	}
	work := t.Work()
	if len(args) == 0 {
		return reply(d.list(req.Scope, work))
	}
	if len(args) == 1 && strings.EqualFold(args[0], "all") {
		return reply(cancelAll(ctx, t, work))
	}
	return reply(d.cancelTargets(ctx, req.Scope, t, work, args))
}

func (d *Dispatcher) list(scope string, work Work) string {
	if len(work.Items) == 0 {
		text := "No running tasks that you can cancel."
		if work.Others > 0 {
			text += fmt.Sprintf("\n%d task(s) started elsewhere are running (not listed).", work.Others)
		}
		return text
	}
	ids := make([]string, len(work.Items))
	var b strings.Builder
	b.WriteString("Running tasks (numbers stay valid for 2 minutes; cancel with /cancel <number>):")
	now := time.Now()
	for i, item := range work.Items {
		ids[i] = item.ID
		b.WriteString("\n")
		b.WriteString(strings.Repeat("   ", item.Depth))
		fmt.Fprintf(&b, "%d. [%s] %s", i+1, shortRef(item), describe(item, now))
	}
	if work.Others > 0 {
		fmt.Fprintf(&b, "\n%d task(s) started elsewhere are running (not listed).", work.Others)
	}
	b.WriteString("\nUse /cancel all to cancel everything you started.")
	d.listings.put(scope, ids)
	return b.String()
}

func describe(item WorkItem, now time.Time) string {
	state := "running " + elapsed(now, item.StartedAt)
	if item.Cancelling {
		state = "cancelling"
	}
	switch item.Kind {
	case WorkRun:
		text := "Chat · " + state
		if p := strings.TrimSpace(item.Preview); p != "" {
			text += " · \"" + p + "\""
		}
		return text
	case WorkPeerHelp:
		return "Help → " + item.Executor + " · " + item.TaskName + " · " + state
	default:
		return "Delegate → " + item.Executor + " · " + item.TaskName + " · " + state
	}
}

func elapsed(now, start time.Time) string {
	if start.IsZero() {
		return ""
	}
	d := now.Sub(start).Round(time.Second)
	if d < 0 {
		d = 0
	}
	return d.String()
}

func shortRef(item WorkItem) string {
	prefix := "d-"
	if item.Kind == WorkRun {
		prefix = "r-"
	}
	id := item.ID
	if len(id) > shortIDLen {
		id = id[:shortIDLen]
	}
	return prefix + id
}

func cancelAll(ctx context.Context, t Target, work Work) string {
	cancelled, failed := 0, []string{}
	for _, item := range work.Items {
		if item.Kind != WorkRun {
			continue // delegations end with their run
		}
		if err := t.Cancel(ctx, item); err != nil {
			failed = append(failed, fmt.Sprintf("[%s] %v", shortRef(item), err))
			continue
		}
		cancelled++
	}
	if cancelled == 0 && len(failed) == 0 {
		return "No running tasks that you can cancel."
	}
	text := fmt.Sprintf("Cancelled %d task(s).", cancelled)
	if len(failed) > 0 {
		text += "\nFailed: " + strings.Join(failed, "; ")
	}
	return text
}

func (d *Dispatcher) cancelTargets(ctx context.Context, scope string, t Target, work Work, args []string) string {
	byID := make(map[string]WorkItem, len(work.Items))
	for _, item := range work.Items {
		byID[item.ID] = item
	}
	var lines []string
	seen := map[string]bool{}
	for _, arg := range args {
		item, err := d.resolve(scope, work, byID, arg)
		if err != nil {
			lines = append(lines, err.Error())
			continue
		}
		if seen[item.ID] {
			continue
		}
		seen[item.ID] = true
		if item.Cancelling {
			lines = append(lines, fmt.Sprintf("[%s] is already cancelling.", shortRef(item)))
			continue
		}
		if err := t.Cancel(ctx, item); err != nil {
			lines = append(lines, fmt.Sprintf("[%s] could not be cancelled: %v", shortRef(item), err))
			continue
		}
		lines = append(lines, fmt.Sprintf("[%s] cancellation requested: %s", shortRef(item), describe(item, time.Now())))
	}
	return strings.Join(lines, "\n")
}

// resolve maps a number from the caller's latest listing or an ID prefix to a
// live item. Only items in the fresh Work snapshot are returned, so a task
// that has finished or changed hands is never targeted.
func (d *Dispatcher) resolve(scope string, work Work, byID map[string]WorkItem, arg string) (WorkItem, error) {
	if n, err := strconv.Atoi(arg); err == nil {
		l, ok := d.listings.get(scope)
		if !ok {
			return WorkItem{}, fmt.Errorf("#%d: the task list has expired; run /cancel to list again", n)
		}
		if n < 1 || n > len(l.ids) {
			return WorkItem{}, fmt.Errorf("#%d: no such number in the last list", n)
		}
		item, live := byID[l.ids[n-1]]
		if !live {
			return WorkItem{}, fmt.Errorf("#%d: that task has already finished", n)
		}
		return item, nil
	}
	ref := strings.ToLower(arg)
	onlyRuns, onlyDispatches := false, false
	switch {
	case strings.HasPrefix(ref, "r-"):
		onlyRuns, ref = true, ref[2:]
	case strings.HasPrefix(ref, "d-"):
		onlyDispatches, ref = true, ref[2:]
	}
	if len(ref) < minIDPrefixLen {
		return WorkItem{}, fmt.Errorf("%s: use a list number or at least %d ID characters", arg, minIDPrefixLen)
	}
	var match *WorkItem
	for i := range work.Items {
		item := work.Items[i]
		if onlyRuns && item.Kind != WorkRun || onlyDispatches && item.Kind == WorkRun {
			continue
		}
		if strings.HasPrefix(strings.ToLower(item.ID), ref) {
			if match != nil {
				return WorkItem{}, fmt.Errorf("%s: matches more than one task; use more characters", arg)
			}
			match = &work.Items[i]
		}
	}
	if match == nil {
		return WorkItem{}, fmt.Errorf("%s: no running task you can cancel has this ID", arg)
	}
	return *match, nil
}
