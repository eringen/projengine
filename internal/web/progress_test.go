package web

import (
	"testing"
	"time"

	"github.com/eringen/projengine/internal/workspace"
)

func TestTriageBoundaries(t *testing.T) {
	now, _ := time.Parse(time.DateOnly, "2026-04-15")
	var p Page
	p.Attention = "all"
	for _, task := range []workspace.Task{
		{State: "inbox", Updated: "2026-04-01"},
		{State: "active", Updated: "2026-04-08"},
		{State: "active", Updated: "2026-04-07"},
		{State: "inbox", Updated: "2026-03-31"},
	} {
		p.triage(task, now)
	}
	if len(p.Stale) != 2 || len(p.Unscoped) != 1 {
		t.Fatal("incorrect stale or intake count")
	}
	p.Attention = "mine"
	p.triage(workspace.Task{State: "active", Updated: "2026-03-01"}, now)
	if len(p.Stale) != 2 {
		t.Fatal("stale work in personal queue")
	}
}
