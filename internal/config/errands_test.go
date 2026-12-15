package config

import (
	"testing"
	"time"
)

func TestErrandsNormalizedDefaults(t *testing.T) {
	n := ErrandsConfig{WorkDays: []string{" Mon ", ""}}.Normalized()
	if n.DispatchInterval != "10m" || n.MaxParallel != 2 || n.StallRounds != 5 || n.CancelledWorktreeTTL != "168h" {
		t.Fatalf("defaults = %+v", n)
	}
	if len(n.WorkDays) != 1 || n.WorkDays[0] != "mon" {
		t.Fatalf("work days = %v", n.WorkDays)
	}
}

func TestErrandsValidate(t *testing.T) {
	valid := []ErrandsConfig{
		{},
		{WorkHours: []string{"09:00-12:00", "22:00-02:00"}, WorkDays: []string{"mon", "fri"}},
		{WorkHours: []string{"00:00-24:00"}},
	}
	for _, c := range valid {
		if err := c.Validate(); err != nil {
			t.Errorf("Validate(%+v) = %v", c, err)
		}
	}
	invalid := []ErrandsConfig{
		{WorkHours: []string{"9-12"}},
		{WorkHours: []string{"09:00-09:00"}},
		{WorkHours: []string{"25:00-26:00"}},
		{WorkDays: []string{"funday"}},
		{DispatchInterval: "10s"},
		{DispatchInterval: "soon"},
		{MaxParallel: 99},
		{StallRounds: 1000},
		{CancelledWorktreeTTL: "-1h"},
	}
	for _, c := range invalid {
		if err := c.Validate(); err == nil {
			t.Errorf("Validate(%+v) = nil, want error", c)
		}
	}
}

func TestWorkScheduleContains(t *testing.T) {
	cfg := ErrandsConfig{WorkHours: []string{"09:00-12:00", "22:00-02:00"}, WorkDays: []string{"fri"}}
	s, err := cfg.Schedule()
	if err != nil {
		t.Fatal(err)
	}
	at := func(day, hh, mm int) time.Time {
		// 2026-12-11 is a Friday.
		return time.Date(2026, 12, day, hh, mm, 0, 0, time.Local)
	}
	cases := []struct {
		t    time.Time
		want bool
	}{
		{at(11, 9, 0), true},
		{at(11, 11, 59), true},
		{at(11, 12, 0), false},
		{at(11, 23, 0), true},
		{at(12, 1, 30), true},  // Saturday early morning, Friday's window
		{at(12, 9, 30), false}, // Saturday is not a work day
		{at(10, 23, 0), false}, // Thursday night
		{at(11, 1, 30), false}, // Friday early morning belongs to Thursday
	}
	for _, tc := range cases {
		if got := s.Contains(tc.t); got != tc.want {
			t.Errorf("Contains(%s) = %v, want %v", tc.t.Format(time.DateTime+" Mon"), got, tc.want)
		}
	}

	allDay, _ := ErrandsConfig{}.Schedule()
	if !allDay.Contains(at(13, 3, 0)) {
		t.Fatal("empty schedule should always contain")
	}
}
