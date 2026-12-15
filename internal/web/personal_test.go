package web

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestOpenedChecksVersionAndAccount(t *testing.T) {
	base, _, store, w, stop := startTeamFixture(t)
	defer stop()
	first := newTestSession(t, base)
	first.login("admin", "admin-password-long-enough-123")
	first.get("/")
	task := w.Snapshot().Tasks[0]
	vals := url.Values{"id": {task.ID}, "version": {"stale"}}
	if status, _ := first.postJSON("/api/opened/", vals); status != 409 {
		t.Fatal(status)
	}
	vals.Set("version", task.State+":"+task.Revision)
	if status, _ := first.postJSON("/api/opened/", vals); status != 200 {
		t.Fatal(status)
	}
	user, err := store.CreateUser(t.Context(), "reader", "Reader", "reader-password-long-enough", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if reads, err := store.Opened(t.Context(), user.ID); err != nil || len(reads) != 0 {
		t.Fatal(reads, err)
	}
	_, body := first.get("/?view=list&q=" + url.QueryEscape(task.Title))
	if strings.Contains(body, "class=\"unread\"") {
		t.Fatal("read task marked unread")
	}
}

func TestStructuredRefusal(t *testing.T) {
	base, _, _, _, stop := startTeamFixture(t)
	defer stop()
	session := newTestSession(t, base)
	session.login("admin", "admin-password-long-enough-123")
	session.get("/")
	status, body := session.postJSON("/api/tasks/", url.Values{})
	var fields map[string]string
	if status < 400 || json.Unmarshal([]byte(body), &fields) != nil {
		t.Fatal(status, body)
	}
	for _, k := range []string{"error", "code", "boundary", "whoCanAct", "nextStep"} {
		if fields[k] == "" {
			t.Fatal(k, body)
		}
	}
}
