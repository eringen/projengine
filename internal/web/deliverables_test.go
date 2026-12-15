package web

import (
	"strings"
	"testing"

	"github.com/eringen/projengine/internal/workspace"
)

func TestDeliverables(t *testing.T) {
	task := workspace.Task{ID: "report", Sections: map[string]string{"Evidence": "[Review](https://example.invalid/pull/17) abcdef1 history/log.md ../private.md javascript:alert(1)", "Handoff": "abcdef1"}}
	items := artifacts(task, map[string]string{"history/log.md": "/admin/"})
	if len(items) != 4 || items[0].Kind != "pr" || items[1].Kind != "commit" || items[2].URL != "/admin/" || items[3].URL != "" {
		t.Fatal(items)
	}
	base, _, s, _, stop := startTeamFixture(t)
	defer stop()
	reader, _, _ := alphaUser(t, base, s)
	status, body := reader.get("/?view=deliverables")
	if status != 200 || strings.Contains(body, "history/log.md") || strings.Contains(body, "secret-one") {
		t.Fatal("restricted shelf", status)
	}
	admin := newTestSession(t, base)
	admin.login("admin", "admin-password-long-enough-123")
	status, body = admin.get("/?view=deliverables&kind=record")
	if status != 200 || !strings.Contains(body, "history/log.md") {
		t.Fatal("missing record", status)
	}
}
