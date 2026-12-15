package web

import (
	"context"
	"strings"

	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
)

type Wait struct {
	Pending     []workspace.Task
	Message     string
	Manual, Age string
	Mine        bool
}

func taskWaits(ctx context.Context, store *auth.Store, tasks []workspace.Task, viewer string) map[string]*Wait {
	index := workspace.IndexTasks(tasks)
	accounts := map[string]auth.Permissions{}
	waits := map[string]*Wait{}
	for _, t := range tasks {
		if t.State == "done" {
			continue
		}
		pending, err := index.Unfinished(t)
		w := &Wait{Pending: pending}
		if err != nil {
			w.Message = "Check prerequisite links"
		} else if len(pending) > 0 {
			ids := make([]string, len(pending))
			for i, target := range pending {
				ids[i] = target.ID
			}
			w.Message = "Waiting for " + strings.Join(ids, ", ")
		}
		if name := t.UnblockOwner; name != "" {
			perms, ok := accounts[name]
			if !ok {
				if user, err := store.GetUserByUsername(ctx, name); err == nil && !user.Disabled {
					perms, _ = store.PermissionsForUser(ctx, user)
				}
				accounts[name] = perms
			}
			if perms.CanViewProject(t.System) {
				w.Mine = name == viewer
				w.Manual = "@" + name
			} else {
				w.Manual = "Unblock owner unavailable"
			}
			w.Age = stoppedSince(t.BlockedSince)
			w.Manual += " · " + t.UnblockAction
		}
		if w.Message != "" || w.Manual != "" {
			waits[t.ID] = w
		}
	}
	return waits
}
