package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"amux/internal/agent"
	"amux/internal/core"
	"amux/internal/store"
	"amux/internal/wsops"
)

// LifecycleAction, like session.recreate, exists only on the authenticated
// host stream. Neither provider/direct verbs nor restricted actions map to it.
const LifecycleAction = "lifecycle.manage"

func decodeLifecycle(raw string, out any) error {
	if len(raw) > 64<<10 || !json.Valid([]byte(raw)) {
		return errors.New("expected one JSON value up to 64 KiB")
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(out)
}

func (d *Daemon) lifecycleAction(ctx context.Context, a core.Action) core.Result {
	v, err := d.manageLifecycle(ctx, a)
	if err != nil {
		return fail("%v", err)
	}
	if err := revalidateDeferred(ctx); err != nil {
		return fail("host authorization changed")
	}
	res := ok()
	if v != nil {
		res.Lifecycle, err = json.Marshal(v)
		if err != nil {
			return fail("encode lifecycle result")
		}
	}
	return res
}

func (d *Daemon) manageLifecycle(ctx context.Context, a core.Action) (any, error) {
	f := a.Fields
	if f["op"] == "enroll" || f["op"] == "override" {
		release := d.admitArchive(a.ID)
		defer release()
	}
	db, err := store.Open()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if err := revalidateDeferred(ctx); err != nil {
		return nil, err
	}
	switch f["op"] {
	case "enroll":
		if f["type"] == store.Project {
			if f["retain"] != "yes" {
				return nil, errors.New("project enrollment requires explicit decision retention consent")
			}
			s, found, err := db.GetSession(a.ID)
			if err != nil || !found || !agent.GoalMode(s) {
				return nil, errors.New("goal-capable coordinator required")
			}
		}
		err = db.Enroll(a.ID, f["type"])
	case "match":
		return db.MatchService(a.ID, f["path"])
	case "withdraw":
		err = db.Withdraw(a.ID, f["revision"])
	case "registry":
		if f["json"] == "" {
			return db.Registry()
		}
		var rules []store.Rule
		if err := decodeLifecycle(f["json"], &rules); err != nil {
			return nil, err
		}
		return nil, db.ReplaceRegistry(rules)
	case "publish":
		var e store.Evidence
		if err := decodeLifecycle(f["json"], &e); err != nil {
			return nil, err
		}
		err = db.Publish(a.ID, f["revision"], e)
	case "show":
		return db.Lifecycle(a.ID)
	case "export":
		cursor, err := strconv.ParseInt(f["after"], 10, 64)
		if err != nil || cursor < 0 {
			return nil, fmt.Errorf("invalid decision cursor")
		}
		return db.ExportDecision(a.ID, cursor)
	case "override":
		// A dedicated one-shot host operation. The ordinary open PR rule still applies.
		if err := wsops.GuardOpenPRs(ctx, core.Action{Action: core.ActionSetArchived, ID: a.ID, Fields: map[string]string{"archived": "true"}}); err != nil {
			return nil, err
		}
		if err := revalidateDeferred(ctx); err != nil {
			return nil, err
		}
		err = db.OverrideRetirement(a.ID, store.RetirementOverride{Revision: f["revision"], Reason: f["reason"]})
		if err == nil {
			d.killEngineFor(a.ID)
			d.triggerPoll()
		}
	default:
		return nil, errors.New("unknown lifecycle operation")
	}
	if err != nil {
		return nil, err
	}
	return db.Lifecycle(a.ID)
}
