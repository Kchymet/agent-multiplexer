package workload

import (
	"encoding/json"
	"errors"

	"amux/internal/amuxcfg"
)

// WindowPolicy is evaluated at report time with the historical owner of
// each deployment. WhatIfDays is a read-only CLI override.
type WindowPolicy struct {
	DefaultDays int           `json:"defaultDays"`
	Services    map[int64]int `json:"services"`
	Owners      map[int64]int `json:"owners"`
	WhatIfDays  int           `json:"-"`
}

func ReadWindowPolicy() (WindowPolicy, error) {
	top, err := amuxcfg.Read()
	if err != nil {
		return WindowPolicy{}, errors.New("metrics configuration unavailable")
	}
	var cfg struct {
		Window WindowPolicy `json:"failureWindow"`
	}
	cfg.Window.DefaultDays = 7
	invalid := errors.New("invalid metrics.failureWindow: expected nonzero IDs and days from 1 to 365")
	if raw, ok := top["metrics"]; ok && json.Unmarshal(raw, &cfg) != nil {
		return WindowPolicy{}, invalid
	}
	p := cfg.Window
	if p.DefaultDays < 1 || p.DefaultDays > 365 {
		return WindowPolicy{}, invalid
	}
	for _, m := range []map[int64]int{p.Services, p.Owners} {
		for id, n := range m {
			if id == 0 || n < 1 || n > 365 {
				return WindowPolicy{}, invalid
			}
		}
	}
	return p, nil
}

func (p WindowPolicy) resolve(service int64, owner *int64) (int, string) {
	if p.WhatIfDays != 0 {
		return p.WhatIfDays, "cli"
	}
	if n := p.Services[service]; n != 0 {
		return n, "service"
	}
	if owner != nil {
		if n := p.Owners[*owner]; n != 0 {
			return n, "owner"
		}
	}
	return p.DefaultDays, "global"
}

// A mature cohort spans (now-2W,now-W]. Each deployment has its own
// [exposure,exposure+W) incident follow-up. This keeps the youngest W
// separate without discarding the entire denominator.
type FailureCohort struct {
	AfterMS, ThroughMS, ReleaseCoverageMS        int64
	Eligible, Failed, Immature, Uncovered, Older int
}

func (r *ServiceReport) cohort(days int, now int64, releases []interval) *FailureCohort {
	if c := r.Cohorts[days]; c != nil {
		return c
	}
	w := int64(days) * DayMS
	c := &FailureCohort{AfterMS: now - 2*w, ThroughMS: now - w}
	for _, x := range releases {
		c.ReleaseCoverageMS += max(int64(0), min(x.end, c.ThroughMS+1)-max(x.start, c.AfterMS+1))
	}
	r.Cohorts[days] = c
	return c
}
