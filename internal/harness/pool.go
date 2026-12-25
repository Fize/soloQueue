package harness

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultIdle    = 15 * time.Minute
	defaultMaxIdle = 8
)

// Pool keeps the process of an idle conversation for a while, so a follow-up
// message does not pay for another start. A conversation it closes continues
// later through its external session id.
type Pool struct {
	Procs   *Processes
	idle    time.Duration
	maxIdle int

	mu       sync.Mutex
	sequence uint64 // release order, even when clock readings coincide
	parked   map[string]*parked
	inUse    map[Conversation]string // its working directory
	closed   bool
	wg       sync.WaitGroup // conversations being closed
}

type parked struct {
	conv  Conversation
	spec  SessionSpec
	order uint64
	timer *time.Timer
}

// NewPool returns a pool that starts programs through procs.
func NewPool(procs *Processes) *Pool {
	return &Pool{Procs: procs, idle: defaultIdle, maxIdle: defaultMaxIdle,
		parked: make(map[string]*parked), inUse: make(map[Conversation]string)}
}

// Acquire returns the parked conversation of key when it still matches spec,
// and otherwise opens one. The caller ends its use with Release.
func (p *Pool) Acquire(ctx context.Context, key string, driver Driver, spec SessionSpec) (Conversation, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, context.Canceled
	}
	if e := p.parked[key]; e != nil {
		e.timer.Stop()
		delete(p.parked, key)
		// The parked process holds the session spec.ResumeID names; a
		// different id means the conversation was reset meanwhile.
		if e.conv.Alive() && e.spec.compatible(spec) && e.spec.ResumeID == spec.ResumeID {
			p.inUse[e.conv] = spec.WorkDir
			p.mu.Unlock()
			return e.conv, nil
		}
		p.mu.Unlock()
		// Two processes must not write one external session.
		p.close(e.conv)
	} else {
		p.mu.Unlock()
	}
	conv, err := driver.Open(ctx, spec, p.Procs)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		conv.Close()
		return nil, context.Canceled
	}
	p.inUse[conv] = spec.WorkDir
	p.mu.Unlock()
	return conv, nil
}

// Release ends the use of conv. A live conversation is kept for key under the
// external id it now has (spec.ResumeID); any other one is closed.
func (p *Pool) Release(key string, conv Conversation, spec SessionSpec) {
	p.mu.Lock()
	delete(p.inUse, conv)
	if p.closed || spec.ResumeID == "" || !conv.Alive() {
		p.mu.Unlock()
		p.close(conv)
		return
	}
	p.sequence++
	e := &parked{conv: conv, spec: spec, order: p.sequence}
	e.timer = time.AfterFunc(p.idle, func() { p.evict(key, e) })
	p.parked[key] = e
	var oldestKey string
	var oldest *parked
	if len(p.parked) > p.maxIdle {
		for k, candidate := range p.parked {
			if oldest == nil || candidate.order < oldest.order {
				oldestKey, oldest = k, candidate
			}
		}
	}
	p.mu.Unlock()
	if oldest != nil {
		p.evict(oldestKey, oldest)
	}
}

// Drop closes the parked conversation of key, if any.
func (p *Pool) Drop(key string) {
	p.mu.Lock()
	e := p.parked[key]
	p.mu.Unlock()
	if e != nil {
		p.evict(key, e)
	}
}

// StopUnder closes every conversation working in dir or below it, before the
// directory is removed.
func (p *Pool) StopUnder(dir string) {
	under := func(workDir string) bool {
		rel, err := filepath.Rel(dir, workDir)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	p.mu.Lock()
	var all []Conversation
	for key, e := range p.parked {
		if under(e.spec.WorkDir) {
			e.timer.Stop()
			delete(p.parked, key)
			all = append(all, e.conv)
		}
	}
	for conv, workDir := range p.inUse {
		if under(workDir) {
			all = append(all, conv)
		}
	}
	p.mu.Unlock()
	p.closeAll(all)
}

func (p *Pool) evict(key string, e *parked) {
	p.mu.Lock()
	if p.parked[key] != e {
		p.mu.Unlock()
		return
	}
	delete(p.parked, key)
	e.timer.Stop()
	p.mu.Unlock()
	p.close(e.conv)
}

func (p *Pool) close(conv Conversation) {
	p.wg.Add(1)
	defer p.wg.Done()
	conv.Close()
}

// Close ends every conversation and refuses new ones.
func (p *Pool) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	var all []Conversation
	for key, e := range p.parked {
		e.timer.Stop()
		all = append(all, e.conv)
		delete(p.parked, key)
	}
	for conv := range p.inUse {
		all = append(all, conv)
	}
	p.mu.Unlock()
	p.closeAll(all)
	p.wg.Wait()
}

func (p *Pool) closeAll(all []Conversation) {
	var wg sync.WaitGroup
	for _, conv := range all {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conv.Close()
		}()
	}
	wg.Wait()
}
