package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
)

func TestBearerGrantsAndAttribution(t *testing.T) {
	base, _, store, w, stop := startTeamFixture(t, true)
	defer stop()
	session, user, team := alphaUser(t, base, store)
	status, body := session.get("/?view=keys")
	if status != 200 || !strings.Contains(body, "Personal API tokens") {
		t.Fatal(status)
	}
	issue := url.Values{"action": {"create"}, "project": {"secret"}, "create": {"on"}, "handoff": {"on"}}
	if status, _ := session.postJSON("/api/keys/", issue); status != 403 {
		t.Fatal("created token outside project", status)
	}
	issue.Set("project", "alpha")
	status, body = session.postJSON("/api/keys/", issue)
	var issued struct {
		Token string
		ID    int64
	}
	if status != 201 || json.Unmarshal([]byte(body), &issued) != nil || issued.Token == "" {
		t.Fatal(status)
	}
	call := func(payload string, expected int) string {
		t.Helper()
		method := "GET"
		if payload != "" {
			method = "POST"
		}
		req, _ := http.NewRequest(method, base+"/api/agent/", strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+issued.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != expected || strings.Contains(string(b), "secret-one") || strings.Contains(string(b), "beta-one") {
			t.Fatalf("wanted %d, got %d: %.130s", expected, resp.StatusCode, b)
		}
		return string(b)
	}
	if body := call("", 200); !strings.Contains(body, "alpha-one") || !strings.Contains(body, "attention") {
		t.Fatal("missing project snapshot")
	}
	for _, key := range []string{"actor", "on_behalf_of", "system", "owner", "target_state"} {
		call(`{"action":"create","title":"Example","area":"code","`+key+`":"admin"}`, 400)
	}
	call(`{"action":"create","title":"Example","area":"code","outcome":"Test"}`, 201)
	rec := workspace.IndexTasks(w.Snapshot().Tasks)["alpha-one"]
	handoff := `{"action":"handoff","id":"alpha-one","expected_state":"ready","expected_revision":"` + rec.Revision + `","handoff":"Next step"}`
	call(strings.Replace(handoff, "alpha-one", "secret-one", 1), 404)
	call(strings.Replace(handoff, "Next step", "## Result", 1), 400)
	call(handoff, 200)
	call(handoff, 409)
	events, err := store.Events(t.Context(), auth.Permissions{User: auth.User{IsAdmin: true}})
	if err != nil || events[0].Actor != "token:"+strconv.FormatInt(issued.ID, 10) || events[0].OnBehalfOf != user.Username || events[0].Action != "handoff" {
		t.Fatal("bad actor")
	}
	if err := store.SetTeamProjectGrant(t.Context(), team.ID, "alpha", true, false, false); err != nil {
		t.Fatal(err)
	}
	call(`{"action":"create","title":"Example","area":"code"}`, 403)
	call("", 200)
	if err := store.RemoveTeamMember(t.Context(), team.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	call("", 401)
	if err := store.AddTeamMember(t.Context(), team.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	call("", 200)
	status, _ = session.postJSON("/api/keys/", url.Values{"action": {"revoke"}, "id": {strconv.FormatInt(issued.ID, 10)}})
	if status != 200 {
		t.Fatal(status)
	}
	call("", 401)
}

func TestAgentOffByDefault(t *testing.T) {
	base, _, _, _, stop := startTeamFixture(t)
	defer stop()
	session := newTestSession(t, base)
	if status, _ := session.get("/api/agent/"); status != 404 {
		t.Fatal(status)
	}
}
