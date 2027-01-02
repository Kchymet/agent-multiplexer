// Package workload defines local v1 project measurements. No dynamic labels.
package workload

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"amux/internal/amuxcfg"
)

type Family uint8

const (
	Project Family = iota + 1
	Owner
	Reviewer
)
const Version = 1

// Append only. Numeric IDs are durable within v1.
type Kind uint8

const (
	Running Kind = iota + 1
	Idle
	Goal
	GoalTokens
	Tokens
	Opened
	Merged
	Abandoned
	Fail
	Pass
	Head
	Raised
	Resolved
	Ask
	Accepted
	Withdrawn
	Interrupted
	Attempt
	Resumed
	Exhausted
	Stall
	Cumulative
	GoalComplete
	RecoveryEnabled
	PRSeen
	Push
	CostUSDMicros
	MergedRevision
	PRLiveOpen
	PRLiveClosed
	PRLiveMerged
	PRLiveUnknown
	PRLiveOpenFor // non-default freshness window in milliseconds
)

type Definition struct {
	Family Family
	Unit   string
}

func (k Kind) Definition() Definition {
	switch k {
	case PRLiveOpen, PRLiveClosed, PRLiveMerged, PRLiveUnknown:
		return Definition{Project, "event"}
	case Running, Idle, Resolved, PRLiveOpenFor:
		return Definition{Project, "ms"}
	case Tokens, GoalTokens, Cumulative:
		return Definition{Project, "tokens"}
	case CostUSDMicros:
		return Definition{Project, "microUSD"}
	case MergedRevision, Push, Goal, GoalComplete, RecoveryEnabled, PRSeen, Opened, Merged, Abandoned, Fail, Pass, Head, Raised, Ask, Accepted, Withdrawn, Interrupted, Attempt, Resumed, Exhausted, Stall:
		return Definition{Project, "event"}
	}
	return Definition{}
}

func Key(parts ...any) int64 {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%T:%q/", p, fmt.Sprint(p))
	}
	return int64(binary.BigEndian.Uint64(h.Sum(nil)))
}

type Fact struct {
	Kind              Kind
	At, Entity, Value int64
}

type Row struct {
	Agent, Group string
	Fact
}

func Cutoff(now time.Time) (int64, error) {
	top, err := amuxcfg.Read()
	if err != nil {
		return 0, errors.New("metrics configuration unavailable")
	}
	days := 30
	if raw, ok := top["metrics"]; ok {
		var cfg struct {
			Retention int `json:"retentionDays"`
		}
		if json.Unmarshal(raw, &cfg) != nil || cfg.Retention < 1 || cfg.Retention > 365 {
			return 0, errors.New("metrics.retentionDays must be 1–365")
		}
		days = cfg.Retention
	}
	return now.Add(-time.Duration(days) * 24 * time.Hour).UnixMilli(), nil
}
