package web

import (
	"net/url"
	"strings"
	"testing"

	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
)

func TestFollowPreferences(t *testing.T) {
	base, _, store, w, stop := startTeamFixture(t)
	defer stop()
	s := newTestSession(t, base)
	s.login("admin", "admin-password-long-enough-123")
	s.get("/")
	form := url.Values{"subject": {"project:missing"}, "follow": {"1"}}
	if status, _ := s.postJSON("/api/follows/", form); status != 404 {
		t.Fatal(status)
	}
	form.Set("subject", "project:alpha")
	for i := 0; i < 2; i++ {
		if status, _ := s.postJSON("/api/follows/", form); status != 200 {
			t.Fatal(status)
		}
	}
	user, err := store.GetUserByUsername(t.Context(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	prefs, err := store.Follows(t.Context(), user.ID, "another-workspace")
	if err != nil || len(prefs) > 0 {
		t.Fatal(prefs, err)
	}
	if len(w.Snapshot().Tasks) == 0 {
		t.Fatal("empty fixture")
	}
	form.Set("follow", "0")
	if status, _ := s.postJSON("/api/follows/", form); status != 200 {
		t.Fatal(status)
	}
}
func TestFollowingVisibleSubjects(t *testing.T) {
	g := &workspace.ProjectGroup{ID: "fair", Name: "Book Fair", Systems: []string{"stalls", "payments"}}
	dir := &workspace.Directory{Systems: map[string]*workspace.ProjectGroup{"stalls": g, "payments": g}, Assignees: []workspace.AssigneeGroup{{ID: "press", Name: "Press office", Prefixes: []string{"press-"}}}}
	s := workspace.Snapshot{Directory: dir, Tasks: []workspace.Task{
		{ID: "a", System: "stalls", Owner: "press-1", State: "done", Revision: "1"},
		{ID: "b", System: "stalls", Owner: "press-human", State: "active"},
		{ID: "c", System: "payments", Owner: "secret", State: "ready"},
		{ID: "d", System: "other", Owner: "press-2", State: "active"},
		{ID: "e", System: "other", Owner: "sam", State: "done"},
	}}
	perms := auth.Permissions{Projects: map[string]auth.ProjectGrant{"stalls": {CanView: true, CanEditTasks: true}, "other": {CanView: true}}}
	visible := filterSnapshot(s, perms)
	d := discover(visible, []auth.User{{ID: 8, Username: "press-human", DisplayName: "Sam"}, {ID: 14, Username: "sam", DisplayName: "Sam"}}, map[string]bool{"collection:fair": true, "assignee:press": true})
	d.opened = map[string]string{"a": "done:1"}
	q := url.Values{"view": {"following"}}
	page := func() Page { return buildPage(visible, q, perms, workspace.PublishStatus{}, nil, d) }
	p := page()
	if p.Shown != 3 || p.FollowingUnread != 2 || len(p.Projects) != 2 || p.FollowCount() != 2 {
		t.Fatal(p.Shown, p.FollowingUnread, p.Projects)
	}
	if p.OwnerFor("press-human").Key != "user:8" || p.OwnerFor("press-human").Label == p.OwnerFor("sam").Label {
		t.Fatal("merged local accounts")
	}
	if _, ok := d.subjects["owner:secret"]; ok || strings.Contains(p.EditorChoices(), "payments") {
		t.Fatal("leaked restricted member")
	}
	q.Set("unread", "1")
	if page().Shown != 2 {
		t.Fatal("unread")
	}
	q.Del("unread")
	q.Set("collection", "fair")
	q.Set("assignee", "press")
	if p = page(); p.Shown != 1 || p.Tasks[0].ID != "a" || p.MatchingFollow(p.Tasks[0]) != "Project + assignee" {
		t.Fatal(p.Tasks)
	}
	q = url.Values{"view": {"board"}, "project": {"other"}, "owner": {"press-2"}}
	if p = page(); p.Shown != 1 || p.Tasks[0].ID != "d" {
		t.Fatal("exact links changed")
	}
}

func TestResolveProjectNames(t *testing.T) {
	g := workspace.ProjectGroup{ID: "book-fair", Name: "Book Fair", Aliases: []string{"Festival"}, Systems: []string{"stalls", "stage"}, Default: "stalls"}
	s := workspace.Snapshot{Directory: &workspace.Directory{Projects: []workspace.ProjectGroup{g}, Systems: map[string]*workspace.ProjectGroup{"stalls": &g, "stage": &g}}}
	admin := auth.Permissions{User: auth.User{IsAdmin: true}}
	for _, name := range []string{"Book Fair", "book-fair", "BOOK_FAIR", "festival", "stalls"} {
		if got, err := resolveSystem(s, admin, name, false); err != nil || got != "stalls" {
			t.Fatal(name, got, err)
		}
	}
	if got, err := resolveSystem(s, admin, "stage", false); err != nil || got != "stage" {
		t.Fatal(got, err)
	}
	if _, err := resolveSystem(s, admin, "festival-extra", false); err == nil {
		t.Fatal("silent project creation")
	}
	if got, err := resolveSystem(s, admin, "festival-extra", true); err != nil || got != "festival-extra" {
		t.Fatal(got, err)
	}
	restricted := auth.Permissions{Projects: map[string]auth.ProjectGrant{"stage": {CanView: true, CanEditTasks: true}}}
	if got, err := resolveSystem(s, restricted, "book fair", false); err != nil || got != "stage" {
		t.Fatal(got, err)
	}
	s.Directory.Projects[0].Default = ""
	if _, err := resolveSystem(s, admin, "festival", false); err == nil {
		t.Fatal("ambiguous alias")
	}
}
