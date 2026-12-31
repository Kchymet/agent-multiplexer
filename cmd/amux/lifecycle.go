package main

import (
	"fmt"
	"io"
	"os"

	"amux/internal/core"
	"amux/internal/daemon"
	"amux/internal/store"
)

const lifecycleHelp = `enroll <id> <git-event-reviewer|owner-operator|living-project> [--retain-decisions]
show <id>
match <repo> <path>       last matching service rule
withdraw <project> <revision>   invalidate before changing evidence
registry [--replace]       read or replace from JSON on stdin
publish <project> <revision>    read immutable evidence from JSON on stdin
export <log-id> [after]    one private decision per page, advance with next
override <project> <revision> <reason>    retire without owner signoff

Project enrollment permanently retains scoped inbox decision answers on
this host, including after delivery and session deletion. Review privacy
before opting in. See docs/lifecycle.md for schemas and permissions.`

func cmdLifecycle(args []string) error {
	if sessionContextRestricted() {
		return fmt.Errorf("lifecycle management requires authenticated host access")
	}
	if len(args) == 0 {
		return fmt.Errorf("%s", lifecycleHelp)
	}
	f := map[string]string{"op": args[0]}
	a := core.Action{Action: daemon.LifecycleAction, Fields: f}
	if len(args) > 1 {
		a.ID = args[1]
	}
	switch {
	case args[0] == "enroll" && (len(args) == 3 || len(args) == 4 && args[3] == "--retain-decisions"):
		f["type"] = args[2]
		if args[2] == store.Project && len(args) != 4 {
			return fmt.Errorf("%s", lifecycleHelp)
		}
		if len(args) == 4 {
			f["retain"] = "yes"
		}
	case args[0] == "match" && len(args) == 3:
		f["path"] = args[2]
	case args[0] == "withdraw" && len(args) == 3:
		f["revision"] = args[2]
	case args[0] == "show" && len(args) == 2:
	case args[0] == "registry" && len(args) == 1:
	case args[0] == "registry" && len(args) == 2 && args[1] == "--replace", args[0] == "publish" && len(args) == 3:
		if args[0] == "registry" {
			a.ID = ""
		} else {
			f["revision"] = args[2]
		}
		b, err := io.ReadAll(io.LimitReader(os.Stdin, (64<<10)+1))
		if err != nil {
			return err
		}
		if len(b) == 0 || len(b) > 64<<10 {
			return fmt.Errorf("expected JSON on stdin up to 64 KiB")
		}
		f["json"] = string(b)
	case args[0] == "export" && (len(args) == 2 || len(args) == 3):
		f["after"] = "0"
		if len(args) == 3 {
			f["after"] = args[2]
		}
	case args[0] == "override" && len(args) == 4:
		f["revision"], f["reason"] = args[2], args[3]
	default:
		return fmt.Errorf("%s", lifecycleHelp)
	}
	c, err := dial()
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Send(a); err != nil {
		return err
	}
	for {
		frame, err := c.Next()
		if err != nil {
			return err
		}
		if r := frame.Result; r != nil {
			if !r.OK {
				return fmt.Errorf("%s", r.Error)
			}
			if len(r.Lifecycle) > 0 {
				fmt.Println(string(r.Lifecycle))
			}
			return nil
		}
	}
}
