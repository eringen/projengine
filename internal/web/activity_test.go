package web

import (
	"net/url"
	"strings"
	"testing"

	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
)

func alphaUser(t *testing.T, base string, store *auth.Store) (*testSession, auth.User, auth.Team) {
	t.Helper()
	ctx := t.Context()
	user, err := store.CreateUser(ctx, "reader", "Reader", "example-password-long-enough", false, false)
	if err != nil {
		t.Fatal(err)
	}
	team, err := store.CreateTeam(ctx, "Readers", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.AddTeamMember(ctx, team.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	if err = store.SetTeamProjectGrant(ctx, team.ID, "alpha", true, true, false); err != nil {
		t.Fatal(err)
	}
	session := newTestSession(t, base)
	session.login("reader", "example-password-long-enough")
	session.get("/")
	return session, user, team
}

func TestScopedActivity(t *testing.T) {
	base, _, s, _, stop := startTeamFixture(t)
	defer stop()
	reader, _, _ := alphaUser(t, base, s)
	for _, e := range []auth.Event{
		{Actor: "=cmd", Action: "edit", Project: "alpha", Task: "alpha-one"},
		{Actor: "classified", Action: "edit", Project: "secret", Task: "secret-one"},
		{Actor: "admin", Action: "admin", Detail: "private-team"},
	} {
		if err := s.Record(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	check := func(status int, body, expected string) {
		t.Helper()
		if status != 200 || !strings.Contains(body, expected) || strings.Contains(body, "secret-one") || strings.Contains(body, "private-team") || strings.Contains(body, "Secret project commit") || strings.Contains(body, "classified") {
			t.Fatalf("unexpected status or visibility, expected %s, got %d %.160s", expected, status, body)
		}
	}
	status, body := reader.get("/?view=activity")
	check(status, body, "git-create")
	status, body = reader.get("/?view=activity&tab=timeline&lane=project")
	check(status, body, "alpha-bob")
	if !strings.Contains(body, "<svg") {
		t.Fatal("missing chart")
	}
	status, body = reader.postJSON("/api/activity.csv/?actor=cmd&action=edit", url.Values{})
	check(status, body, "'=cmd")
	if strings.Contains(body, "git-create") {
		t.Fatal("filter ignored")
	}
	events, err := s.Events(t.Context(), auth.Permissions{User: auth.User{IsAdmin: true}})
	if err != nil || events[0].Action != "export" || events[0].Actor != "reader" {
		t.Fatal(err, events)
	}
}

func TestRestrictedSnapshotMetadata(t *testing.T) {
	s := workspace.Snapshot{PublishedCommit: "private", Warnings: []string{"private/task.md"}}
	p := filterSnapshot(s, auth.Permissions{})
	if p.PublishedCommit != "" || strings.Contains(strings.Join(p.Warnings, " "), "private") {
		t.Fatal("unscoped source details")
	}
}
