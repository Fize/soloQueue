package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ─── Errands ─────────────────────────────────────────────────────────────

// ErrandsConfig controls autonomous errand work (docs/errands.md). Durations
// are Go duration strings so the YAML and JSON forms stay readable. Empty
// fields fall back to the defaults applied by Normalized.
type ErrandsConfig struct {
	// Enabled turns on the Runner and the Dispatcher. The errand list itself
	// is always available.
	Enabled bool `json:"enabled" yaml:"enabled,omitempty"`
	// WorkHours lists "HH:MM-HH:MM" windows in local time. Empty means all
	// day. A window whose end is not after its start runs past midnight and
	// belongs to the day it starts on.
	WorkHours []string `json:"workHours" yaml:"work_hours,omitempty"`
	// WorkDays lists the days (mon..sun) on which windows start. Empty means
	// every day.
	WorkDays             []string `json:"workDays" yaml:"work_days,omitempty"`
	DispatchInterval     string   `json:"dispatchInterval" yaml:"dispatch_interval,omitempty"`
	MaxParallel          int      `json:"maxParallel" yaml:"max_parallel,omitempty"`
	StallRounds          int      `json:"stallRounds" yaml:"stall_rounds,omitempty"`
	CancelledWorktreeTTL string   `json:"cancelledWorktreeTtl" yaml:"cancelled_worktree_ttl,omitempty"`
}

const (
	defaultErrandDispatchInterval = "10m"
	defaultErrandMaxParallel      = 2
	defaultErrandStallRounds      = 5
	defaultErrandWorktreeTTL      = "168h"
	maxErrandParallel             = 16
	maxErrandStallRounds          = 100
	minErrandDispatchInterval     = time.Minute
)

var weekdayNames = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// Normalized returns the configuration with defaults applied and list
// entries trimmed and lower-cased. It does not validate.
func (c ErrandsConfig) Normalized() ErrandsConfig {
	out := c
	out.WorkHours = trimNonEmpty(c.WorkHours, false)
	out.WorkDays = trimNonEmpty(c.WorkDays, true)
	if strings.TrimSpace(out.DispatchInterval) == "" {
		out.DispatchInterval = defaultErrandDispatchInterval
	}
	if out.MaxParallel <= 0 {
		out.MaxParallel = defaultErrandMaxParallel
	}
	if out.StallRounds <= 0 {
		out.StallRounds = defaultErrandStallRounds
	}
	if strings.TrimSpace(out.CancelledWorktreeTTL) == "" {
		out.CancelledWorktreeTTL = defaultErrandWorktreeTTL
	}
	return out
}

func trimNonEmpty(values []string, lower bool) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if lower {
			v = strings.ToLower(v)
		}
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// Validate reports the first invalid field of the normalized configuration.
func (c ErrandsConfig) Validate() error {
	n := c.Normalized()
	if _, err := n.Schedule(); err != nil {
		return err
	}
	interval, err := time.ParseDuration(n.DispatchInterval)
	if err != nil {
		return fmt.Errorf("dispatch_interval: %w", err)
	}
	if interval < minErrandDispatchInterval {
		return fmt.Errorf("dispatch_interval must be at least %s", minErrandDispatchInterval)
	}
	if n.MaxParallel > maxErrandParallel {
		return fmt.Errorf("max_parallel must be between 1 and %d", maxErrandParallel)
	}
	if n.StallRounds > maxErrandStallRounds {
		return fmt.Errorf("stall_rounds must be between 1 and %d", maxErrandStallRounds)
	}
	ttl, err := time.ParseDuration(n.CancelledWorktreeTTL)
	if err != nil {
		return fmt.Errorf("cancelled_worktree_ttl: %w", err)
	}
	if ttl < 0 {
		return fmt.Errorf("cancelled_worktree_ttl must not be negative")
	}
	return nil
}

// WorkWindow is one daily window in minutes after local midnight.
type WorkWindow struct {
	Start int
	End   int
}

// WorkSchedule answers whether errand work may run at a given moment.
type WorkSchedule struct {
	Windows []WorkWindow
	// Days is indexed by time.Weekday; all true when no days are configured.
	Days [7]bool
}

// Schedule parses the working hours and days.
func (c ErrandsConfig) Schedule() (WorkSchedule, error) {
	n := c.Normalized()
	var s WorkSchedule
	if len(n.WorkDays) == 0 {
		for i := range s.Days {
			s.Days[i] = true
		}
	}
	for _, day := range n.WorkDays {
		idx := -1
		for i, name := range weekdayNames {
			if name == day {
				idx = i
				break
			}
		}
		if idx < 0 {
			return WorkSchedule{}, fmt.Errorf("work_days: unknown day %q (use mon..sun)", day)
		}
		s.Days[idx] = true
	}
	for _, raw := range n.WorkHours {
		w, err := parseWorkWindow(raw)
		if err != nil {
			return WorkSchedule{}, err
		}
		s.Windows = append(s.Windows, w)
	}
	return s, nil
}

func parseWorkWindow(raw string) (WorkWindow, error) {
	startText, endText, ok := strings.Cut(raw, "-")
	if !ok {
		return WorkWindow{}, fmt.Errorf("work_hours: %q must look like HH:MM-HH:MM", raw)
	}
	start, err := parseClock(startText)
	if err != nil {
		return WorkWindow{}, fmt.Errorf("work_hours: %q: %w", raw, err)
	}
	end, err := parseClock(endText)
	if err != nil {
		return WorkWindow{}, fmt.Errorf("work_hours: %q: %w", raw, err)
	}
	if start == end {
		return WorkWindow{}, fmt.Errorf("work_hours: %q is empty", raw)
	}
	return WorkWindow{Start: start, End: end}, nil
}

func parseClock(text string) (int, error) {
	hText, mText, ok := strings.Cut(strings.TrimSpace(text), ":")
	if !ok {
		return 0, fmt.Errorf("time %q must be HH:MM", text)
	}
	h, err := strconv.Atoi(hText)
	if err != nil || h < 0 || h > 24 {
		return 0, fmt.Errorf("invalid hour in %q", text)
	}
	m, err := strconv.Atoi(mText)
	if err != nil || m < 0 || m > 59 || (h == 24 && m != 0) {
		return 0, fmt.Errorf("invalid minute in %q", text)
	}
	return h*60 + m, nil
}

// Contains reports whether t (in its own location) falls in working time.
func (s WorkSchedule) Contains(t time.Time) bool {
	minute := t.Hour()*60 + t.Minute()
	today := t.Weekday()
	yesterday := (today + 6) % 7
	if len(s.Windows) == 0 {
		return s.Days[today]
	}
	for _, w := range s.Windows {
		if w.Start < w.End {
			if s.Days[today] && minute >= w.Start && minute < w.End {
				return true
			}
			continue
		}
		// Overnight window: the part after midnight belongs to yesterday.
		if s.Days[today] && minute >= w.Start {
			return true
		}
		if s.Days[yesterday] && minute < w.End {
			return true
		}
	}
	return false
}

// UpdateErrands validates and stores the errand configuration.
func (s *GlobalService) UpdateErrands(c ErrandsConfig) error {
	if err := c.Validate(); err != nil {
		return err
	}
	c = c.Normalized()
	_, err := s.Set(func(st *Settings) {
		st.Errands = c
	})
	return err
}

// ErrandWorkHours reports the effective working hours (tools.ErrandSettings).
func (s *GlobalService) ErrandWorkHours() (enabled bool, hours, days []string) {
	c := s.Get().Errands.Normalized()
	return c.Enabled, c.WorkHours, c.WorkDays
}

// SetErrandWorkHours replaces the non-nil lists (tools.ErrandSettings).
func (s *GlobalService) SetErrandWorkHours(hours, days *[]string) error {
	c := s.Get().Errands
	if hours != nil {
		c.WorkHours = *hours
	}
	if days != nil {
		c.WorkDays = *days
	}
	return s.UpdateErrands(c)
}
