package workload

import (
	"encoding/json"
	"testing"

	"amux/internal/amuxcfg"
)

func TestRollingFailureWindow(t *testing.T) {
	const exposure = 10 * DayMS
	es := []Evidence{
		{Kind: VerifiedProd, Service: 1, Apply: 1, Deployment: 1, At: exposure},
		{Kind: VerifiedProd, Service: 1, Apply: 1, Deployment: 1, At: exposure + 1},
		{Kind: VerifiedProd, Service: 1, Apply: 2, Deployment: 2, At: exposure},
		{Kind: ReleaseCoverage, Service: 1, At: exposure - 7*DayMS, End: exposure + 1},
		{Kind: IncidentCoverage, Service: 1, At: exposure, End: exposure + DayMS},
		{Kind: IncidentCoverage, Service: 1, At: exposure + DayMS, End: exposure + 7*DayMS},
		{Kind: Remediation, Service: 1, Deployment: 1, Incident: 1, At: exposure},
		{Kind: Remediation, Service: 1, Deployment: 1, Incident: 2, At: exposure + 7*DayMS - 1},
		{Kind: Remediation, Service: 1, Deployment: 2, Incident: 3, At: exposure + 7*DayMS},
	}
	report := func(age int64) *ServiceReport {
		return BuildDelivery(append(es, es...), 1, exposure+age, 7).Services[1]
	}
	if r := report(7*DayMS - 1); r.Immature != 2 || r.FailureRate != nil {
		t.Fatal(r)
	}
	for _, age := range []int64{7 * DayMS, 14*DayMS - 1} {
		r := report(age)
		if r.Eligible != 2 || r.Failed != 1 || *r.FailureRate != 0.5 || r.Rollouts[0].CohortStatus != "eligible" || *r.Rollouts[1].Failed {
			t.Fatal(r)
		}
	}
	if c := report(7 * DayMS).Cohorts[7]; c.ReleaseCoverageMS != 7*DayMS || c.ThroughMS != exposure {
		t.Fatal(c)
	}
	if r := report(14 * DayMS); r.Older != 2 || r.FailureRate != nil || r.Rollouts[0].Failed != nil {
		t.Fatal(r)
	}
	es[5].At++
	if r := report(7 * DayMS); r.Uncovered != 2 || r.FailureRate != nil {
		t.Fatal(r)
	}
}

func TestWindowTransferAndOverrides(t *testing.T) {
	es := []Evidence{
		{Kind: Assignment, At: 1, End: 10 * DayMS, Service: 1, Group: 10, Revision: 1},
		{Kind: Assignment, At: 10 * DayMS, Service: 1, Group: 20, Revision: 2},
		{Kind: VerifiedProd, At: 10*DayMS - 1, Service: 1, Deployment: 1, Apply: 1},
		{Kind: VerifiedProd, At: 10 * DayMS, Service: 1, Deployment: 2, Apply: 2},
		{Kind: IncidentCoverage, At: 1, End: 16 * DayMS, Service: 1},
	}
	p := WindowPolicy{DefaultDays: 7, Owners: map[int64]int{10: 5, 20: 8}}
	report := func() *ServiceReport { return BuildDeliveryWithPolicy(es, 1, 16*DayMS, p).Services[1] }
	r := report()
	if r.Eligible != 1 || r.Immature != 1 || r.Rollouts[0].WindowDays != 5 || r.Rollouts[1].WindowDays != 8 || len(r.Cohorts) != 2 {
		t.Fatal(r)
	}
	delete(p.Owners, 20)
	if row := report().Rollouts[1]; row.WindowDays != 7 || row.WindowSource != "global" {
		t.Fatal(row)
	}
	p.Services = map[int64]int{1: 6}
	if r := report(); r.Eligible != 2 || r.Rollouts[0].WindowSource != "service" {
		t.Fatal(r)
	}
	p.WhatIfDays = 7
	if r := report(); r.Immature != 2 || r.Rollouts[0].WindowSource != "cli" {
		t.Fatal(r)
	}
}

func TestWindowConfig(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if p, err := ReadWindowPolicy(); err != nil || p.DefaultDays != 7 {
		t.Fatal(p, err)
	}
	write := func(raw string) {
		if err := amuxcfg.Write(map[string]json.RawMessage{"metrics": json.RawMessage(`{"retentionDays":30,"failureWindow":` + raw + "}")}); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"defaultDays":8,"services":{"-2":6},"owners":{"21":9}}`)
	if p, err := ReadWindowPolicy(); err != nil || p.DefaultDays != 8 || p.Services[-2] != 6 || p.Owners[21] != 9 {
		t.Fatal(p, err)
	}
	for _, raw := range []string{`{"defaultDays":0}`, `{"services":{"1":366}}`, `{"owners":{"0":1}}`, `{"owners":{"bad":2}}`} {
		write(raw)
		if _, err := ReadWindowPolicy(); err == nil {
			t.Fatal("accepted invalid window")
		}
	}
}
