package web

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
)

type testSession struct {
	t      *testing.T
	base   string
	client *http.Client
	jar    *cookiejar.Jar
	csrf   string
}

func newTestSession(t *testing.T, base string) *testSession {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &testSession{
		t:      t,
		base:   base,
		jar:    jar,
		client: &http.Client{Timeout: 5 * time.Second, Jar: jar},
	}
}

func (s *testSession) login(username, password string) int {
	s.t.Helper()
	resp, err := s.client.Get(s.base + "/login/")
	if err != nil {
		s.t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	re := regexp.MustCompile(`name="_csrf" value="([^"]+)"`)
	m := re.FindStringSubmatch(string(body))
	if len(m) < 2 {
		s.t.Fatalf("missing csrf token on /login/: %s", string(body))
	}
	s.csrf = m[1]
	noRedirect := &http.Client{
		Timeout: 5 * time.Second,
		Jar:     s.jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, _ := http.NewRequest("POST", s.base+"/login/", strings.NewReader(url.Values{
		"_csrf":    {s.csrf},
		"username": {username},
		"password": {password},
	}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", s.base)
	res, err := noRedirect.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	io.ReadAll(res.Body)
	res.Body.Close()
	return res.StatusCode
}

func (s *testSession) get(path string) (int, string) {
	s.t.Helper()
	resp, err := s.client.Get(s.base + path)
	if err != nil {
		s.t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if m := regexp.MustCompile(`name="csrf-token" content="([^"]+)"`).FindStringSubmatch(string(b)); len(m) == 2 {
		s.csrf = m[1]
	}
	return resp.StatusCode, string(b)
}

func (s *testSession) postJSON(path string, vals url.Values) (int, string) {
	s.t.Helper()
	req, _ := http.NewRequest("POST", s.base+path, strings.NewReader(vals.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", s.base)
	req.Header.Set("X-CSRF-Token", s.csrf)
	resp, err := s.client.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp.StatusCode, string(b)
}

func (s *testSession) cookieHeader() string {
	u, _ := url.Parse(s.base)
	parts := []string{}
	for _, c := range s.jar.Cookies(u) {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

func sampleTask(id, title, system, owner string) string {
	return `---
id: "` + id + `"
title: "` + title + `"
area: "code"
system: "` + system + `"
owner: "` + owner + `"
created: "2026-12-14"
updated: "2026-12-14"
---

## Outcome

Deliver ` + title + `.

## Context

Fixture task.

## Scope

Fixture scope.

## Approach

Implement cleanly.

## Completion checks

- Verify behavior.

## Handoff

Ready.

## Result

Completed.

## Evidence

Verified.
`
}

func startTeamFixture(t *testing.T, tokens ...bool) (base, dir string, store *auth.Store, watcher *workspace.Watcher, stop func()) {
	t.Helper()
	dir = t.TempDir()
	for _, st := range workspace.States {
		if err := os.MkdirAll(filepath.Join(dir, "tasks", st), 0700); err != nil {
			t.Fatal(err)
		}
	}
	os.MkdirAll(filepath.Join(dir, "tools"), 0700)
	os.MkdirAll(filepath.Join(dir, "templates"), 0700)
	os.MkdirAll(filepath.Join(dir, "history"), 0700)
	// Copy starter CLI and task template so we can run tools/tasks.py check on Go-written files.
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{filepath.Join(repoRoot, "examples", "workspace", "tools", "tasks.py"), filepath.Join(dir, "tools", "tasks.py")},
		{filepath.Join(repoRoot, "examples", "workspace", "templates", "task.md"), filepath.Join(dir, "templates", "task.md")},
	} {
		b, err := os.ReadFile(pair[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pair[1], b, 0700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Workspace guide\n"), 0644)
	os.WriteFile(filepath.Join(dir, "history", "log.md"), []byte("# Private agent log\n"), 0644)
	os.WriteFile(filepath.Join(dir, "tasks", "ready", "alpha-one.md"), []byte(sampleTask("alpha-one", "Alpha task", "alpha", "")), 0644)
	os.WriteFile(filepath.Join(dir, "tasks", "active", "alpha-bob.md"), []byte(sampleTask("alpha-bob", "Bob active alpha", "alpha", "bob")), 0644)
	os.WriteFile(filepath.Join(dir, "tasks", "ready", "beta-one.md"), []byte(sampleTask("beta-one", "Beta task", "beta", "")), 0644)
	os.WriteFile(filepath.Join(dir, "tasks", "active", "secret-one.md"), []byte(sampleTask("secret-one", "Secret task", "secret", "admin")), 0644)

	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.invalid")
	git("config", "commit.gpgsign", "false")
	git("add", "-A")
	git("commit", "-qm", "Secret project commit")

	dbPath := filepath.Join(t.TempDir(), "auth.db")
	store, err = auth.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnsureBootstrapAdmin(context.Background(), "admin", "admin-password-long-enough-123"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dbPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("auth db mode = %o, want 0600", info.Mode().Perm())
	}

	watcher = workspace.NewWatcher(dir)
	watcher.Refresh(context.Background())
	docs := &workspace.Documents{
		Workspace: dir,
		BackupDir: t.TempDir(),
		LockFile:  filepath.Join(t.TempDir(), "workspace.lock"),
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	app, err := New(Config{
		APITokens: len(tokens) > 0 && tokens[0],
		Addr:      addr,
		Hosts:     []string{"127.0.0.1"},
		Documents: docs,
		Auth:      store,
	}, watcher)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.StartContext(ctx) }()
	base = "http://" + addr
	ready := false
	for i := 0; i < 100; i++ {
		if resp, err := http.Get(base + "/healthz/"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				ready = true
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ready {
		cancel()
		t.Fatal("fixture server did not become ready")
	}
	return base, dir, store, watcher, func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("server shutdown: %v", err)
		}
		store.Close()
	}
}

func TestTeamsPermissionsTransfersAndCLICheck(t *testing.T) {
	base, dir, store, _, stop := startTeamFixture(t)
	defer stop()

	admin := newTestSession(t, base)
	if code := admin.login("admin", "admin-password-long-enough-123"); code != http.StatusSeeOther {
		t.Fatalf("admin login got %d", code)
	}
	if code, body := admin.get("/admin/?section=team"); code != 200 || !strings.Contains(body, "Teams &amp; project grants") {
		t.Fatalf("admin team page got %d", code)
	}

	// Create alice & bob via admin HTTP API.
	code, body := admin.postJSON("/admin/users/create/", url.Values{
		"username":     {"alice"},
		"display_name": {"Alice"},
		"password":     {"alice-secret-pass-1"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create alice: %d %s", code, body)
	}
	var aliceResp struct {
		UserID int64 `json:"userId"`
	}
	json.Unmarshal([]byte(body), &aliceResp)

	code, body = admin.postJSON("/admin/users/create/", url.Values{
		"username":     {"bob"},
		"display_name": {"Bob"},
		"password":     {"bob-secret-pass-1"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create bob: %d %s", code, body)
	}

	// Create alpha-team (view+edit+move on alpha) and beta-team (view-only on beta).
	code, body = admin.postJSON("/admin/teams/create/", url.Values{"name": {"Alpha Team"}, "description": {"Alpha contributors"}})
	if code != http.StatusCreated {
		t.Fatalf("create alpha team: %d %s", code, body)
	}
	var alphaTeam struct {
		TeamID int64 `json:"teamId"`
	}
	json.Unmarshal([]byte(body), &alphaTeam)

	code, body = admin.postJSON("/admin/teams/create/", url.Values{"name": {"Beta Viewers"}})
	if code != http.StatusCreated {
		t.Fatalf("create beta team: %d %s", code, body)
	}
	var betaTeam struct {
		TeamID int64 `json:"teamId"`
	}
	json.Unmarshal([]byte(body), &betaTeam)

	for _, call := range []struct {
		ep   string
		vals url.Values
	}{
		{"/admin/teams/member/", url.Values{"team_id": {strconv.FormatInt(alphaTeam.TeamID, 10)}, "user_id": {strconv.FormatInt(aliceResp.UserID, 10)}, "action": {"add"}}},
		{"/admin/teams/member/", url.Values{"team_id": {strconv.FormatInt(betaTeam.TeamID, 10)}, "user_id": {strconv.FormatInt(aliceResp.UserID, 10)}, "action": {"add"}}},
		{"/admin/teams/grant/", url.Values{"team_id": {strconv.FormatInt(alphaTeam.TeamID, 10)}, "project": {"alpha"}, "can_view": {"1"}, "can_edit_tasks": {"1"}, "can_move_tasks": {"1"}}},
		{"/admin/teams/grant/", url.Values{"team_id": {strconv.FormatInt(betaTeam.TeamID, 10)}, "project": {"beta"}, "can_view": {"1"}}},
	} {
		if c, b := admin.postJSON(call.ep, call.vals); c != 200 {
			t.Fatalf("%s: %d %s", call.ep, c, b)
		}
	}

	// Last-admin protection via HTTP API.
	adminUser, _ := store.GetUserByUsername(context.Background(), "admin")
	if c, b := admin.postJSON("/admin/users/update/", url.Values{"user_id": {strconv.FormatInt(adminUser.ID, 10)}, "display_name": {"Admin"}}); c != http.StatusConflict {
		t.Fatalf("expected 409 removing last admin, got %d %s", c, b)
	}
	if c, b := admin.postJSON("/admin/users/delete/", url.Values{"user_id": {strconv.FormatInt(adminUser.ID, 10)}}); c != http.StatusConflict {
		t.Fatalf("expected 409 deleting last admin, got %d %s", c, b)
	}

	// Alice signs in and must NOT see secret tasks, commits, or raw secret records.
	alice := newTestSession(t, base)
	if code := alice.login("alice", "alice-secret-pass-1"); code != http.StatusSeeOther {
		t.Fatalf("alice login got %d", code)
	}
	code, html := alice.get("/?view=board")
	if code != 200 || !strings.Contains(html, "Alpha task") || !strings.Contains(html, "Beta task") || strings.Contains(html, "Secret task") {
		t.Fatalf("alice board visibility wrong: code=%d", code)
	}
	if code, body := alice.get("/?task=secret-one"); code != 200 || strings.Contains(body, "Secret task") {
		t.Fatalf("direct hidden task link leaked")
	}
	if code, body := alice.get("/api/snapshot/"); code != 200 || strings.Contains(body, "secret-one") || strings.Contains(body, "Secret project commit") {
		t.Fatalf("snapshot leaked hidden project or commit: %s", body)
	}
	if code, _ := alice.get("/api/tasks/?id=secret-one"); code != http.StatusNotFound {
		t.Fatalf("hidden task API returned %d, want 404", code)
	}
	if code, body := alice.get("/admin/?section=records"); code != 200 || strings.Contains(body, "secret-one") || strings.Contains(body, "history/log.md") {
		t.Fatalf("records view leaked hidden task or non-task record")
	}
	if code, _ := alice.get("/admin/raw/?file=tasks/active/secret-one.md"); code != http.StatusNotFound {
		t.Fatalf("hidden task raw returned %d, want 404", code)
	}
	if code, _ := alice.get("/admin/raw/?file=history/log.md"); code != http.StatusForbidden {
		t.Fatalf("non-task agent record raw returned %d, want 403", code)
	}
	if code, _ := alice.get("/admin/?section=team"); code != http.StatusForbidden {
		t.Fatalf("non-admin team section returned %d, want 403", code)
	}

	// Instruction editing grant & immediate revocation.
	code, readmeBody := alice.get("/admin/?file=README.md")
	if code != 200 || strings.Contains(readmeBody, `id="editor"`) {
		t.Fatalf("alice without instruction grant saw editor")
	}
	if c, _ := alice.postJSON("/admin/preview/", url.Values{"content": {"**hi**"}}); c != http.StatusForbidden {
		t.Fatalf("alice preview without grant: %d", c)
	}
	if c, _ := alice.postJSON("/admin/save/", url.Values{"file": {"README.md"}, "revision": {"x"}, "content": {"# Nope\n"}}); c != http.StatusForbidden {
		t.Fatalf("alice save without grant: %d", c)
	}
	// Grant instruction editing to alice -> works immediately on next request!
	if c, b := admin.postJSON("/admin/users/update/", url.Values{
		"user_id":               {strconv.FormatInt(aliceResp.UserID, 10)},
		"display_name":          {"Alice"},
		"can_edit_instructions": {"1"},
	}); c != 200 {
		t.Fatalf("grant instruction edit: %d %s", c, b)
	}
	code, readmeBody = alice.get("/admin/?file=README.md")
	if code != 200 || !strings.Contains(readmeBody, `id="editor"`) {
		t.Fatalf("alice with grant did not see editor")
	}
	rev := regexp.MustCompile(`name="revision" value="([^"]+)"`).FindStringSubmatch(readmeBody)[1]
	if c, b := alice.postJSON("/admin/save/", url.Values{"file": {"README.md"}, "revision": {rev}, "content": {"# Edited by Alice\n"}}); c != 200 {
		t.Fatalf("alice save with grant failed: %d %s", c, b)
	}
	// Revoke immediately -> next save is 403!
	if c, b := admin.postJSON("/admin/users/update/", url.Values{
		"user_id":      {strconv.FormatInt(aliceResp.UserID, 10)},
		"display_name": {"Alice"},
	}); c != 200 {
		t.Fatalf("revoke instruction edit: %d %s", c, b)
	}
	if c, _ := alice.postJSON("/admin/save/", url.Values{"file": {"README.md"}, "revision": {rev}, "content": {"# Should fail\n"}}); c != http.StatusForbidden {
		t.Fatalf("alice save after revoke returned %d, want 403", c)
	}

	// Transfers & ownership forgery protection:
	// 1. Transferring alpha-one -> beta (alice has view-only on beta, not edit) MUST return 403.
	_, alphaJSON := alice.get("/api/tasks/?id=alpha-one")
	var alphaDetail struct {
		State    string `json:"state"`
		Revision string `json:"revision"`
	}
	json.Unmarshal([]byte(alphaJSON), &alphaDetail)
	if c, b := alice.postJSON("/api/tasks/edit/", url.Values{
		"id":                {"alpha-one"},
		"expected_state":    {alphaDetail.State},
		"expected_revision": {alphaDetail.Revision},
		"target_state":      {"ready"},
		"system":            {"beta"},
	}); c != http.StatusForbidden {
		t.Fatalf("one-sided project transfer returned %d %s, want 403", c, b)
	}
	// 2. Moving bob's active task alpha-bob MUST return 403 without touching disk.
	_, bobJSON := alice.get("/api/tasks/?id=alpha-bob")
	var bobDetail struct {
		State    string `json:"state"`
		Revision string `json:"revision"`
	}
	json.Unmarshal([]byte(bobJSON), &bobDetail)
	if c, b := alice.postJSON("/api/tasks/move/", url.Values{
		"id":                {"alpha-bob"},
		"expected_state":    {bobDetail.State},
		"expected_revision": {bobDetail.Revision},
		"target_state":      {"ready"},
	}); c != http.StatusForbidden {
		t.Fatalf("moving another user's active task returned %d %s, want 403", c, b)
	}
	// 3. Forged owner change on alpha-one MUST return 403.
	if c, b := alice.postJSON("/api/tasks/edit/", url.Values{
		"id":                {"alpha-one"},
		"expected_state":    {alphaDetail.State},
		"expected_revision": {alphaDetail.Revision},
		"target_state":      {"ready"},
		"owner":             {"bob"},
	}); c != http.StatusForbidden {
		t.Fatalf("forged owner change returned %d %s, want 403", c, b)
	}
	// 4. Editing beta-one (view-only) MUST return 403.
	_, betaJSON := alice.get("/api/tasks/?id=beta-one")
	var betaDetail struct {
		State    string `json:"state"`
		Revision string `json:"revision"`
	}
	json.Unmarshal([]byte(betaJSON), &betaDetail)
	if c, b := alice.postJSON("/api/tasks/move/", url.Values{
		"id":                {"beta-one"},
		"expected_state":    {betaDetail.State},
		"expected_revision": {betaDetail.Revision},
		"target_state":      {"inbox"},
	}); c != http.StatusForbidden {
		t.Fatalf("view-only move returned %d %s, want 403", c, b)
	}

	// Authorized creation, editing, and full workflow lifecycle by alice on alpha, followed by tools/tasks.py check!
	// First admin moves bob's active alpha task to done so alpha has a free active slot.
	if c, b := admin.postJSON("/api/tasks/move/", url.Values{
		"id":                {"alpha-bob"},
		"expected_state":    {bobDetail.State},
		"expected_revision": {bobDetail.Revision},
		"target_state":      {"done"},
	}); c != 200 {
		t.Fatalf("admin finish alpha-bob: %d %s", c, b)
	}

	c, created := alice.postJSON("/api/tasks/", url.Values{
		"title":                     {"Alice created task"},
		"area":                      {"code"},
		"system":                    {"alpha"},
		"section_Outcome":           {"Deliver new feature"},
		"section_Approach":          {"Write code and tests"},
		"section_Completion checks": {"Run test suite"},
	})
	if c != http.StatusCreated {
		t.Fatalf("alice create task: %d %s", c, created)
	}
	var createdRec struct {
		ID       string `json:"id"`
		State    string `json:"state"`
		Revision string `json:"revision"`
	}
	json.Unmarshal([]byte(created), &createdRec)
	if !strings.HasPrefix(createdRec.ID, "tsk-") {
		t.Fatalf("expected auto-generated tsk- ID, got %q", createdRec.ID)
	}
	// inbox -> ready -> active (auto-claimed as alice)
	c, moved := alice.postJSON("/api/tasks/move/", url.Values{
		"id":                {createdRec.ID},
		"expected_state":    {"inbox"},
		"expected_revision": {createdRec.Revision},
		"target_state":      {"ready"},
	})
	if c != 200 {
		t.Fatalf("move inbox->ready: %d %s", c, moved)
	}
	json.Unmarshal([]byte(moved), &createdRec)
	c, moved = alice.postJSON("/api/tasks/move/", url.Values{
		"id":                {createdRec.ID},
		"expected_state":    {"ready"},
		"expected_revision": {createdRec.Revision},
		"target_state":      {"active"},
	})
	if c != 200 {
		t.Fatalf("move ready->active: %d %s", c, moved)
	}
	json.Unmarshal([]byte(moved), &createdRec)
	// Edit Result & Evidence and move active -> done
	c, moved = alice.postJSON("/api/tasks/edit/", url.Values{
		"id":                {createdRec.ID},
		"expected_state":    {"active"},
		"expected_revision": {createdRec.Revision},
		"target_state":      {"done"},
		"section_Result":    {"Feature shipped cleanly."},
		"section_Evidence":  {"All unit tests passed."},
	})
	if c != 200 {
		t.Fatalf("edit+move active->done: %d %s", c, moved)
	}

	// Verify starter CLI checker accepts every web-created and web-edited file!
	cmd := exec.Command("python3", filepath.Join(dir, "tools", "tasks.py"), "check")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tasks.py check failed on web-written tasks: %v\n%s", err, out)
	}
}

func TestWebSocketAuthScopingRevocationAndLimits(t *testing.T) {
	base, _, store, _, stop := startTeamFixture(t)
	defer stop()

	wsURL := "ws://" + strings.TrimPrefix(base, "http://") + "/api/ws/"

	// 1. Signed-out WS upgrade must be rejected with 401.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{base}},
	})
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("signed-out WS got err=%v resp=%v, want 401", err, resp)
	}

	// 2. Wrong Origin WS upgrade must be rejected with 403 even with valid session cookie.
	admin := newTestSession(t, base)
	admin.login("admin", "admin-password-long-enough-123")
	admin.get("/")
	_, resp, err = websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Origin": []string{"http://evil.example"},
			"Cookie": []string{admin.cookieHeader()},
		},
	})
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong-origin WS got err=%v resp=%v, want 403", err, resp)
	}

	// Create alice restricted ONLY to alpha.
	aliceUser, _ := store.CreateUser(context.Background(), "alice", "Alice", "alice-secret-pass-1", false, false)
	team, _ := store.CreateTeam(context.Background(), "Alpha", "")
	store.AddTeamMember(context.Background(), team.ID, aliceUser.ID)
	store.SetTeamProjectGrant(context.Background(), team.ID, "alpha", true, false, false)

	alice := newTestSession(t, base)
	alice.login("alice", "alice-secret-pass-1")
	alice.get("/")

	// 3. Authenticated same-origin WS upgrades cleanly even with Accept-Encoding: gzip.
	dial := func(sess *testSession) (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{
				"Origin":          []string{base},
				"Cookie":          []string{sess.cookieHeader()},
				"Accept-Encoding": []string{"gzip, deflate"},
			},
		})
	}
	adminConn, _, err := dial(admin)
	if err != nil {
		t.Fatalf("admin WS dial: %v", err)
	}
	defer adminConn.Close(websocket.StatusNormalClosure, "")

	aliceConn, _, err := dial(alice)
	if err != nil {
		t.Fatalf("alice WS dial: %v", err)
	}
	defer aliceConn.Close(websocket.StatusNormalClosure, "")

	type wsEvent struct {
		msg string
		err error
	}
	aliceEvents := make(chan wsEvent, 8)
	aliceLoopCtx, aliceLoopCancel := context.WithCancel(context.Background())
	defer aliceLoopCancel()
	go func() {
		for {
			_, msg, err := aliceConn.Read(aliceLoopCtx)
			aliceEvents <- wsEvent{msg: string(msg), err: err}
			if err != nil {
				return
			}
		}
	}()

	// 4. Hidden project change notifies admin, sends ZERO notices to alice!
	_, secJSON := admin.get("/api/tasks/?id=secret-one")
	var secDetail struct {
		State    string `json:"state"`
		Revision string `json:"revision"`
	}
	json.Unmarshal([]byte(secJSON), &secDetail)
	if c, b := admin.postJSON("/api/tasks/edit/", url.Values{
		"id":                {"secret-one"},
		"expected_state":    {secDetail.State},
		"expected_revision": {secDetail.Revision},
		"target_state":      {secDetail.State},
		"title":             {"Updated secret title"},
	}); c != 200 {
		t.Fatalf("edit secret task: %d %s", c, b)
	}

	readAdminCtx, readAdminCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer readAdminCancel()
	_, adminMsg, err := adminConn.Read(readAdminCtx)
	if err != nil {
		t.Fatalf("admin did not receive WS notice: %v", err)
	}
	if !strings.Contains(string(adminMsg), `"receiver":"ws-signal"`) || !strings.Contains(string(adminMsg), `"op":"text"`) {
		t.Fatalf("unexpected WS envelope: %s", string(adminMsg))
	}

	select {
	case ev := <-aliceEvents:
		t.Fatalf("hidden project leaked WS notice to excluded viewer alice: msg=%q err=%v", ev.msg, ev.err)
	case <-time.After(300 * time.Millisecond):
	}

	// 5. Visible project change DOES notify alice immediately.
	_, alphaJSON := admin.get("/api/tasks/?id=alpha-one")
	var alphaDetail struct {
		State    string `json:"state"`
		Revision string `json:"revision"`
	}
	json.Unmarshal([]byte(alphaJSON), &alphaDetail)
	if c, b := admin.postJSON("/api/tasks/edit/", url.Values{
		"id":                {"alpha-one"},
		"expected_state":    {alphaDetail.State},
		"expected_revision": {alphaDetail.Revision},
		"target_state":      {alphaDetail.State},
		"title":             {"Updated alpha title"},
	}); c != 200 {
		t.Fatalf("edit alpha task: %d %s", c, b)
	}
	select {
	case ev := <-aliceEvents:
		if ev.err != nil || !strings.Contains(ev.msg, `"ws-signal"`) {
			t.Fatalf("alice did not receive visible alpha notice: err=%v msg=%q", ev.err, ev.msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for visible alpha WS notice")
	}

	// 6. Disabling alice immediately closes alice's open WS with 4401!
	if c, b := admin.postJSON("/admin/users/update/", url.Values{
		"user_id":      {strconv.FormatInt(aliceUser.ID, 10)},
		"display_name": {"Alice"},
		"disabled":     {"1"},
	}); c != 200 {
		t.Fatalf("disable alice: %d %s", c, b)
	}
	select {
	case ev := <-aliceEvents:
		if websocket.CloseStatus(ev.err) != wsCloseAuthExpired {
			t.Fatalf("expected WS close code 4401 on disable, got status=%d err=%v msg=%q", websocket.CloseStatus(ev.err), ev.err, ev.msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for alice WS 4401 close")
	}

	// 7. Per-user WS connection cap returns HTTP 429 on 9th concurrent connection.
	extra := make([]*websocket.Conn, 0, wsMaxPerUser-1)
	defer func() {
		for _, c := range extra {
			c.Close(websocket.StatusNormalClosure, "")
		}
	}()
	for i := 0; i < wsMaxPerUser-1; i++ {
		c, _, err := dial(admin)
		if err != nil {
			t.Fatalf("socket %d failed unexpectedly: %v", i+2, err)
		}
		extra = append(extra, c)
	}
	_, overResp, overErr := dial(admin)
	if overErr == nil || overResp == nil || overResp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on %dth connection, got err=%v resp=%v", wsMaxPerUser+1, overErr, overResp)
	}
}

func TestLoginRateLimiting(t *testing.T) {
	base, _, _, _, stop := startTeamFixture(t)
	defer stop()

	sess := newTestSession(t, base)
	got429 := false
	for i := 0; i < 15; i++ {
		code := sess.login("admin", "definitely-wrong-password")
		if code == http.StatusTooManyRequests {
			got429 = true
			break
		}
		if code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got %d, want 401 or 429", i, code)
		}
	}
	if !got429 {
		t.Fatal("login rate limiter never triggered 429")
	}
}

func TestReadOnlyTasksDirDisablesWrites(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses read-only directory permissions")
	}
	base, dir, _, _, stop := startTeamFixture(t)
	defer stop()

	// Make tasks/inbox read-only and restore permissions on cleanup.
	inbox := filepath.Join(dir, "tasks", "inbox")
	if err := os.Chmod(inbox, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(inbox, 0700)

	admin := newTestSession(t, base)
	admin.login("admin", "admin-password-long-enough-123")
	code, html := admin.get("/?view=board")
	if code != 200 || !strings.Contains(html, `data-tasks-writable="false"`) || strings.Contains(html, `data-open-create`) {
		t.Fatalf("read-only tasks dir should disable UI create controls")
	}
	c, _ := admin.postJSON("/api/tasks/", url.Values{
		"title":  {"Blocked"},
		"area":   {"code"},
		"system": {"alpha"},
	})
	if c != http.StatusForbidden {
		t.Fatalf("expected 403 on read-only tasks dir, got %d", c)
	}
}

func TestPublishPermissionsAndVisibility(t *testing.T) {
	testPublishPermissions(t, false, "")
}

func TestExternalPublicationKeepsLocalEdits(t *testing.T) {
	testPublishPermissions(t, true, "")
}

func TestSignedWebPublication(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("requires OpenSSH")
	}
	key := filepath.Join(t.TempDir(), "web-key")
	if err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).Run(); err != nil {
		t.Fatal(err)
	}
	testPublishPermissions(t, false, key)
}

func testPublishPermissions(t *testing.T, disablePublish bool, key string) {
	dir := t.TempDir()
	for _, st := range workspace.States {
		if err := os.MkdirAll(filepath.Join(dir, "tasks", st), 0700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".projengine.lock\n"), 0644)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Base readme\n"), 0644)
	os.WriteFile(filepath.Join(dir, "tasks", "ready", "alpha-one.md"), []byte(sampleTask("alpha-one", "Alpha task", "alpha", "")), 0644)
	os.WriteFile(filepath.Join(dir, "tasks", "ready", "beta-one.md"), []byte(sampleTask("beta-one", "Beta task", "beta", "")), 0644)

	gitOut := func(repo string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	gitOut(dir, "init", "-q", "-b", "main")
	gitOut(dir, "config", "user.name", "Fixture")
	gitOut(dir, "config", "user.email", "fixture@example.invalid")
	gitOut(dir, "config", "commit.gpgsign", "false")
	gitOut(dir, "add", "-A")
	gitOut(dir, "commit", "-qm", "initial")

	bare := filepath.Join(t.TempDir(), "origin.git")
	gitOut(dir, "clone", "--bare", "-q", dir, bare)

	dbPath := filepath.Join(t.TempDir(), "auth.db")
	store, err := auth.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.EnsureBootstrapAdmin(context.Background(), "admin", "admin-password-long-enough-123"); err != nil {
		t.Fatal(err)
	}
	aliceUser, _ := store.CreateUser(context.Background(), "alice", "Alice", "alice-pass-long-1", false, false)
	bobUser, _ := store.CreateUser(context.Background(), "bob", "Bob", "bob-pass-long-1", false, false)
	writerUser, _ := store.CreateUser(context.Background(), "writer", "Writer", "writer-pass-long-1", false, true)

	alphaTeam, _ := store.CreateTeam(context.Background(), "Alpha", "")
	betaTeam, _ := store.CreateTeam(context.Background(), "Beta", "")
	alphaViewTeam, _ := store.CreateTeam(context.Background(), "Alpha Viewers", "")
	store.AddTeamMember(context.Background(), alphaTeam.ID, aliceUser.ID)
	store.SetTeamProjectGrant(context.Background(), alphaTeam.ID, "alpha", true, true, true)
	store.AddTeamMember(context.Background(), betaTeam.ID, bobUser.ID)
	store.SetTeamProjectGrant(context.Background(), betaTeam.ID, "beta", true, true, true)
	store.AddTeamMember(context.Background(), alphaViewTeam.ID, writerUser.ID)
	store.SetTeamProjectGrant(context.Background(), alphaViewTeam.ID, "alpha", true, false, false)

	pub, err := workspace.NewPublished(context.Background(), bare, "main")
	if err != nil {
		t.Fatal(err)
	}
	watcher := workspace.NewWatcher(dir)
	watcher.Published = pub
	watcher.Refresh(context.Background())

	docs := &workspace.Documents{
		DisablePublish: disablePublish,
		AutoPublishKey: key,
		Workspace:      dir,
		BackupDir:      t.TempDir(),
		LockFile:       filepath.Join(t.TempDir(), "workspace.lock"),
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	app, err := New(Config{Addr: addr, Hosts: []string{"127.0.0.1"}, Documents: docs, Auth: store}, watcher)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.StartContext(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("server shutdown: %v", err)
		}
	}()
	base := "http://" + addr
	for i := 0; i < 100; i++ {
		if resp, err := http.Get(base + "/healthz/"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}

	admin := newTestSession(t, base)
	admin.login("admin", "admin-password-long-enough-123")
	admin.get("/")
	alice := newTestSession(t, base)
	alice.login("alice", "alice-pass-long-1")
	alice.get("/")
	bob := newTestSession(t, base)
	bob.login("bob", "bob-pass-long-1")
	bob.get("/")
	writer := newTestSession(t, base)
	writer.login("writer", "writer-pass-long-1")
	writer.get("/")

	// Keep an unrelated staged README draft and a different unstaged README edit.
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Staged readme\n"), 0644)
	gitOut(dir, "add", "README.md")
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Unstaged readme\n"), 0644)

	if key != "" {
		// Preserve a staged task from a second project and a separate working draft.
		other := "tasks/ready/beta-one.md"
		put := func(file, content string) {
			t.Helper()
			if err := os.WriteFile(file, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
		}
		put(filepath.Join(dir, other), sampleTask("beta-one", "Staged beta", "beta", ""))
		gitOut(dir, "add", other)
		staged := gitOut(dir, "rev-parse", ":"+other)
		put(filepath.Join(dir, other), sampleTask("beta-one", "Unstaged beta", "beta", ""))
		pubKey, err := os.ReadFile(key + ".pub")
		if err != nil {
			t.Fatal(err)
		}
		trusted := filepath.Join(t.TempDir(), "signers")
		put(trusted, "projengine@projengine.local "+string(pubKey))
		var last string
		check := func(client *testSession, route string, form url.Values, author string) string {
			t.Helper()
			code, body := client.postJSON(route, form)
			var response struct {
				ID, Commit, PublishWarning string
				PublishStatus              workspace.PublishStatus
			}
			if code/100 != 2 || json.Unmarshal([]byte(body), &response) != nil || response.Commit == "" || response.PublishWarning != "" || response.Commit == last {
				t.Fatalf("publication failed: %d %s", code, body)
			}
			last = response.Commit
			if gitOut(bare, "rev-parse", "main") != last || gitOut(dir, "rev-parse", "HEAD") != last || watcher.Snapshot().PublishedCommit != last {
				t.Fatal("checkout, published repo and watcher must agree")
			}
			gitOut(bare, "-c", "gpg.ssh.allowedSignersFile="+trusted, "verify-commit", last)
			if got := gitOut(bare, "log", "-1", "--format=%ae %ce"); got != author+"@projengine.local projengine@projengine.local" {
				t.Fatalf("wrong identities: %s", got)
			}
			if response.PublishStatus.PendingCount != 0 {
				t.Fatal("leaked a hidden draft")
			}
			return response.ID
		}
		id := check(alice, "/api/tasks/", url.Values{"title": {"Created"}, "system": {"alpha"}}, "alice")
		if got := gitOut(bare, "diff", "--name-only", "HEAD^", "HEAD"); got != "tasks/inbox/"+id+".md" {
			t.Fatal(got)
		}
		current, err := docs.ReadTask("alpha-one")
		if err != nil {
			t.Fatal(err)
		}
		form := url.Values{"id": {"alpha-one"}, "expected_state": {"ready"}, "expected_revision": {current.Revision}, "title": {"Edited"}}
		if code, _ := bob.postJSON("/api/tasks/edit/", form); code != 403 {
			t.Fatalf("denied edit returned %d", code)
		}
		check(alice, "/api/tasks/edit/", form, "alice")
		current, err = docs.ReadTask("alpha-one")
		if err != nil {
			t.Fatal(err)
		}
		check(alice, "/api/tasks/move/", url.Values{"id": {"alpha-one"}, "expected_state": {"ready"}, "expected_revision": {current.Revision}, "target_state": {"inbox"}}, "alice")
		if got := gitOut(bare, "ls-tree", "-r", "--name-only", "main", "tasks"); strings.Contains(got, "ready/alpha-one") || !strings.Contains(got, "inbox/alpha-one") {
			t.Fatal(got)
		}
		if gitOut(dir, "rev-parse", ":"+other) != staged || !strings.Contains(gitOut(bare, "show", "main:"+other), "Beta task") || gitOut(dir, "show", ":README.md") != "# Staged readme" {
			t.Fatal("unrelated staged or working edits published or lost")
		}
		// A broken signing setup must leave a retrievable draft and no new commit.
		if err := os.Rename(key, key+".offline"); err != nil {
			t.Fatal(err)
		}
		code, body := alice.postJSON("/api/tasks/", url.Values{"title": {"Local draft"}, "system": {"alpha"}})
		if code != 201 || !strings.Contains(body, "publishWarning") || !strings.Contains(body, `"pendingCount":1`) || gitOut(bare, "rev-parse", "main") != last {
			t.Fatalf("failed signing: %d %s", code, body)
		}
		if err := os.Rename(key+".offline", key); err != nil {
			t.Fatal(err)
		}
		if code, _ := alice.postJSON("/api/publish/", url.Values{}); code != 403 {
			t.Fatalf("manual batch should require all permissions: %d", code)
		}
		return
	}

	// 1. Bob creates a beta task -> hidden from Alice's board HTML and API publishStatus!
	c, body := bob.postJSON("/api/tasks/", url.Values{
		"title":  {"Beta pending"},
		"area":   {"code"},
		"system": {"beta"},
	})
	if c != http.StatusCreated {
		t.Fatalf("bob create beta task: %d %s", c, body)
	}
	var bobCreated struct {
		ID            string                  `json:"id"`
		PublishStatus workspace.PublishStatus `json:"publishStatus"`
	}
	json.Unmarshal([]byte(body), &bobCreated)
	if disablePublish {
		st := bobCreated.PublishStatus
		if !st.TasksWritable || st.CanPublish || st.PendingCount != 1 {
			t.Fatalf("unexpected external publication status: %+v", st)
		}
		before := gitOut(dir, "rev-parse", "HEAD")
		_, html := admin.get("/?view=board")
		if !strings.Contains(html, "1 local task change pending publication") || strings.Contains(html, "data-publish-tasks") {
			t.Fatal("expected a pending banner without a Publish button")
		}
		if code, _ := admin.postJSON("/api/publish/", url.Values{}); code != http.StatusForbidden {
			t.Fatalf("browser publication returned %d, want 403", code)
		}
		if gitOut(dir, "rev-parse", "HEAD") != before || gitOut(bare, "rev-parse", "refs/heads/main") != before {
			t.Fatal("external publication mode changed Git refs")
		}
		if _, err := docs.ReadTask(bobCreated.ID); err != nil {
			t.Fatalf("local draft unavailable: %v", err)
		}
		return
	}
	if bobCreated.PublishStatus.PendingCount != 1 || !bobCreated.PublishStatus.CanPublish {
		t.Fatalf("unexpected bob publish status: %+v", bobCreated.PublishStatus)
	}

	_, aliceHTML := alice.get("/?view=board")
	if strings.Contains(aliceHTML, "publish-banner") || strings.Contains(aliceHTML, bobCreated.ID) {
		t.Fatalf("alice board leaked hidden beta pending banner or path")
	}

	// Alice creates an alpha task -> Alice's publishStatus counts ONLY alpha (not beta)!
	c, body = alice.postJSON("/api/tasks/", url.Values{
		"title":  {"Alpha pending"},
		"area":   {"code"},
		"system": {"alpha"},
	})
	if c != http.StatusCreated {
		t.Fatalf("alice create alpha task: %d %s", c, body)
	}
	var aliceCreated struct {
		ID            string                  `json:"id"`
		PublishStatus workspace.PublishStatus `json:"publishStatus"`
	}
	json.Unmarshal([]byte(body), &aliceCreated)
	if aliceCreated.PublishStatus.PendingCount != 1 || len(aliceCreated.PublishStatus.PendingFiles) != 1 || !strings.Contains(aliceCreated.PublishStatus.PendingFiles[0], aliceCreated.ID) {
		t.Fatalf("alice publish status leaked hidden beta file: %+v", aliceCreated.PublishStatus)
	}

	_, mixedHTML := alice.get("/?view=board")
	if aliceCreated.PublishStatus.CanPublish || strings.Contains(mixedHTML, "data-publish-tasks") {
		t.Fatal("mixed batch offered a publish action the server would reject")
	}
	if !strings.Contains(mixedHTML, "1 local task change pending publication") || strings.Contains(mixedHTML, bobCreated.ID) {
		t.Fatal("mixed batch must show only the visible pending change")
	}

	// 2. Mixed batch: Alice CANNOT publish while beta also has pending changes.
	// Verify refs, index, and local drafts remain completely unchanged after 403!
	beforeBare := gitOut(bare, "rev-parse", "refs/heads/main")
	beforeHead := gitOut(dir, "rev-parse", "HEAD")
	beforeIndex := gitOut(dir, "diff", "--cached")
	c, denyBody := alice.postJSON("/api/publish/", url.Values{})
	if c != http.StatusForbidden {
		t.Fatalf("mixed batch publish returned %d %s, want 403", c, denyBody)
	}
	if strings.Contains(denyBody, "beta") || strings.Contains(denyBody, bobCreated.ID) {
		t.Fatalf("publish denial leaked hidden project/task name: %s", denyBody)
	}
	if gitOut(bare, "rev-parse", "refs/heads/main") != beforeBare ||
		gitOut(dir, "rev-parse", "HEAD") != beforeHead ||
		gitOut(dir, "diff", "--cached") != beforeIndex {
		t.Fatalf("denied mixed publish mutated git refs or index")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "README.md")); string(b) != "# Unstaged readme\n" {
		t.Fatalf("denied publish altered unrelated local draft")
	}

	// 3. Instruction-only account (writer) sees no Publish button and gets 403 on POST /api/publish/.
	_, writerHTML := writer.get("/?view=board")
	if strings.Contains(writerHTML, "data-publish-tasks") {
		t.Fatalf("instruction-only account saw Publish button")
	}
	if c, _ := writer.postJSON("/api/publish/", url.Values{}); c != http.StatusForbidden {
		t.Fatalf("instruction-only publish returned %d, want 403", c)
	}

	// Admin publishes the mixed batch so checkout is clean for transfer & revocation tests.
	if c, b := admin.postJSON("/api/publish/", url.Values{}); c != http.StatusOK {
		t.Fatalf("admin publish mixed batch: %d %s", c, b)
	}

	// 4. Transfer without rights on both sides (alpha -> beta edited locally in checkout):
	// Alice has alpha edit+move only, so POST /api/publish/ MUST return 403 with unchanged refs/index!
	alphaPath := filepath.Join(dir, "tasks", "ready", "alpha-one.md")
	origAlpha, _ := os.ReadFile(alphaPath)
	os.WriteFile(alphaPath, []byte(strings.Replace(string(origAlpha), `system: "alpha"`, `system: "beta"`, 1)), 0644)
	beforeBare = gitOut(bare, "rev-parse", "refs/heads/main")
	beforeHead = gitOut(dir, "rev-parse", "HEAD")
	beforeIndex = gitOut(dir, "diff", "--cached")
	if c, b := alice.postJSON("/api/publish/", url.Values{}); c != http.StatusForbidden {
		t.Fatalf("transfer without rights on both sides returned %d %s, want 403", c, b)
	}
	if gitOut(bare, "rev-parse", "refs/heads/main") != beforeBare ||
		gitOut(dir, "rev-parse", "HEAD") != beforeHead ||
		gitOut(dir, "diff", "--cached") != beforeIndex {
		t.Fatalf("denied transfer publish mutated git refs or index")
	}
	// Restore alpha-one and make an authorized alpha-only edit.
	os.WriteFile(alphaPath, origAlpha, 0644)
	_, alphaJSON := alice.get("/api/tasks/?id=alpha-one")
	var alphaDetail struct {
		State    string `json:"state"`
		Revision string `json:"revision"`
	}
	json.Unmarshal([]byte(alphaJSON), &alphaDetail)
	if c, b := alice.postJSON("/api/tasks/edit/", url.Values{
		"id":                {"alpha-one"},
		"expected_state":    {alphaDetail.State},
		"expected_revision": {alphaDetail.Revision},
		"target_state":      {alphaDetail.State},
		"title":             {"Alpha authorized update"},
	}); c != 200 {
		t.Fatalf("alice edit alpha-one: %d %s", c, b)
	}

	// 5. Revocation with an open session: revoke alice's alpha edit/move grant -> immediate 403!
	if err := store.SetTeamProjectGrant(context.Background(), alphaTeam.ID, "alpha", true, false, false); err != nil {
		t.Fatal(err)
	}
	if c, b := alice.postJSON("/api/publish/", url.Values{}); c != http.StatusForbidden {
		t.Fatalf("revoked alice publish returned %d %s, want 403", c, b)
	}

	// 6. Restore alice's grant -> authorized publish succeeds, commits ONLY alpha-one.md,
	// and sends WS notice to alice while sending ZERO WS notices to bob (beta-only)!
	if err := store.SetTeamProjectGrant(context.Background(), alphaTeam.ID, "alpha", true, true, true); err != nil {
		t.Fatal(err)
	}
	wsURL := "ws://" + addr + "/api/ws/"
	dialWS := func(sess *testSession) *websocket.Conn {
		dctx, dcancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer dcancel()
		conn, _, err := websocket.Dial(dctx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"Origin": []string{base}, "Cookie": []string{sess.cookieHeader()}},
		})
		if err != nil {
			t.Fatalf("ws dial: %v", err)
		}
		return conn
	}
	aliceWS := dialWS(alice)
	defer aliceWS.Close(websocket.StatusNormalClosure, "")
	bobWS := dialWS(bob)
	defer bobWS.Close(websocket.StatusNormalClosure, "")

	readLoop := func(conn *websocket.Conn) (<-chan string, context.CancelFunc) {
		ch := make(chan string, 8)
		rctx, rcancel := context.WithCancel(context.Background())
		go func() {
			for {
				_, msg, err := conn.Read(rctx)
				if err != nil {
					return
				}
				ch <- string(msg)
			}
		}()
		return ch, rcancel
	}
	aliceMsgs, cancelAliceWS := readLoop(aliceWS)
	defer cancelAliceWS()
	bobMsgs, cancelBobWS := readLoop(bobWS)
	defer cancelBobWS()

	c, pubBody := alice.postJSON("/api/publish/", url.Values{})
	if c != http.StatusOK {
		t.Fatalf("authorized alice publish failed: %d %s", c, pubBody)
	}
	var pubResp struct {
		Commit string   `json:"commit"`
		Files  []string `json:"files"`
	}
	json.Unmarshal([]byte(pubBody), &pubResp)
	committedFiles := gitOut(bare, "show", "--name-only", "--pretty=format:", pubResp.Commit)
	if committedFiles != "tasks/ready/alpha-one.md" {
		t.Fatalf("expected commit to contain only tasks/ready/alpha-one.md, got %q", committedFiles)
	}
	select {
	case msg := <-aliceMsgs:
		if !strings.Contains(msg, `"ws-signal"`) {
			t.Fatalf("unexpected alice WS msg: %s", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("alice did not receive WS notice after publishing alpha")
	}
	select {
	case leaked := <-bobMsgs:
		t.Fatalf("beta-only viewer bob received WS notice for alpha publish: %s", leaked)
	case <-time.After(350 * time.Millisecond):
	}
}

func TestMoveOnlyGrantClaimReleaseAndDenials(t *testing.T) {
	base, dir, store, _, stop := startTeamFixture(t)
	defer stop()

	moverUser, err := store.CreateUser(context.Background(), "mover", "Mover", "mover-pass-long-1", false, false)
	if err != nil {
		t.Fatal(err)
	}
	team, err := store.CreateTeam(context.Background(), "Alpha Movers", "")
	if err != nil {
		t.Fatal(err)
	}
	store.AddTeamMember(context.Background(), team.ID, moverUser.ID)
	// View + Move ONLY on alpha (NO Edit tasks); View ONLY on beta (NO Move or Edit).
	store.SetTeamProjectGrant(context.Background(), team.ID, "alpha", true, false, true)
	store.SetTeamProjectGrant(context.Background(), team.ID, "beta", true, false, false)

	admin := newTestSession(t, base)
	admin.login("admin", "admin-password-long-enough-123")
	admin.get("/")

	mover := newTestSession(t, base)
	if code := mover.login("mover", "mover-pass-long-1"); code != http.StatusSeeOther {
		t.Fatalf("mover login: %d", code)
	}
	mover.get("/?view=board")

	readDetail := func(sess *testSession, id string) (state, rev, owner string) {
		c, b := sess.get("/api/tasks/?id=" + id)
		if c != 200 {
			t.Fatalf("GET /api/tasks/?id=%s: %d %s", id, c, b)
		}
		var d struct {
			State    string `json:"state"`
			Revision string `json:"revision"`
			Task     struct {
				Owner string `json:"owner"`
			} `json:"task"`
		}
		json.Unmarshal([]byte(b), &d)
		return d.State, d.Revision, d.Task.Owner
	}

	// 1. Competing claim: alpha already has active task alpha-bob (owned by bob).
	// Mover cannot claim alpha-one while alpha-bob is active; disk stays unchanged!
	alphaOnePath := filepath.Join(dir, "tasks", "ready", "alpha-one.md")
	beforeAlphaOne, _ := os.ReadFile(alphaOnePath)
	st, rev, _ := readDetail(mover, "alpha-one")
	if c, b := mover.postJSON("/api/tasks/move/", url.Values{
		"id": {"alpha-one"}, "expected_state": {st}, "expected_revision": {rev}, "target_state": {"active"},
	}); c != http.StatusUnprocessableEntity {
		t.Fatalf("competing claim returned %d %s, want 422", c, b)
	}
	if after, _ := os.ReadFile(alphaOnePath); string(after) != string(beforeAlphaOne) {
		t.Fatal("competing claim modified file")
	}

	// 2. Unauthorized handoff: mover cannot move bob's active task alpha-bob -> 403, file unchanged!
	bobPath := filepath.Join(dir, "tasks", "active", "alpha-bob.md")
	beforeBob, _ := os.ReadFile(bobPath)
	bobSt, bobRev, _ := readDetail(mover, "alpha-bob")
	if c, b := mover.postJSON("/api/tasks/move/", url.Values{
		"id": {"alpha-bob"}, "expected_state": {bobSt}, "expected_revision": {bobRev}, "target_state": {"ready"},
	}); c != http.StatusForbidden {
		t.Fatalf("unauthorized handoff returned %d %s, want 403", c, b)
	}
	if after, _ := os.ReadFile(bobPath); string(after) != string(beforeBob) {
		t.Fatal("unauthorized handoff modified file")
	}

	// Admin finishes alpha-bob so alpha has a free active slot.
	if c, b := admin.postJSON("/api/tasks/move/", url.Values{
		"id": {"alpha-bob"}, "expected_state": {bobSt}, "expected_revision": {bobRev}, "target_state": {"done"},
	}); c != 200 {
		t.Fatalf("admin finish alpha-bob: %d %s", c, b)
	}

	// 3. Content edit bundled with a move MUST be denied (403) for a move-only user, leaving disk unchanged!
	if c, b := mover.postJSON("/api/tasks/edit/", url.Values{
		"id": {"alpha-one"}, "expected_state": {st}, "expected_revision": {rev},
		"target_state": {"active"}, "title": {"Sneaky title edit"},
	}); c != http.StatusForbidden {
		t.Fatalf("content edit bundled with move returned %d %s, want 403", c, b)
	}
	if after, _ := os.ReadFile(alphaOnePath); string(after) != string(beforeAlphaOne) {
		t.Fatal("bundled content edit modified file")
	}

	// Optional fields also require edit rights when submitted with a claim.
	if c, _ := mover.postJSON("/api/tasks/edit/", url.Values{
		"id": {"alpha-one"}, "expected_state": {st}, "expected_revision": {rev},
		"target_state": {"active"}, "blocked_by": {"alpha-bob"},
	}); c != http.StatusForbidden {
		t.Fatalf("move-only prerequisite edit returned %d", c)
	}
	if after, _ := os.ReadFile(alphaOnePath); string(after) != string(beforeAlphaOne) {
		t.Fatal("unauthorized edit wrote a file")
	}

	// 4. Forged owner claim for another user MUST be denied (403).
	if c, b := mover.postJSON("/api/tasks/move/", url.Values{
		"id": {"alpha-one"}, "expected_state": {st}, "expected_revision": {rev},
		"target_state": {"active"}, "owner": {"bob"},
	}); c != http.StatusForbidden {
		t.Fatalf("forged owner claim returned %d %s, want 403", c, b)
	}

	// 5. Move without a grant (beta is view-only) MUST return 403, leaving disk unchanged!
	betaPath := filepath.Join(dir, "tasks", "ready", "beta-one.md")
	beforeBeta, _ := os.ReadFile(betaPath)
	betaSt, betaRev, _ := readDetail(mover, "beta-one")
	if c, b := mover.postJSON("/api/tasks/move/", url.Values{
		"id": {"beta-one"}, "expected_state": {betaSt}, "expected_revision": {betaRev}, "target_state": {"inbox"},
	}); c != http.StatusForbidden {
		t.Fatalf("move without grant returned %d %s, want 403", c, b)
	}
	if after, _ := os.ReadFile(betaPath); string(after) != string(beforeBeta) {
		t.Fatal("move without grant modified file")
	}

	// 6. Move-only Ready -> Active assigns mover, Active -> Ready clears ownership,
	// Ready -> Active (via /api/tasks/edit/ with no content edit) -> Done retains mover!
	if c, b := mover.postJSON("/api/tasks/move/", url.Values{
		"id": {"alpha-one"}, "expected_state": {st}, "expected_revision": {rev}, "target_state": {"active"},
	}); c != 200 {
		t.Fatalf("move-only ready->active failed: %d %s", c, b)
	}
	st, rev, owner := readDetail(mover, "alpha-one")
	if st != "active" || owner != "mover" {
		t.Fatalf("expected active owned by mover, got state=%q owner=%q", st, owner)
	}

	if c, b := mover.postJSON("/api/tasks/move/", url.Values{
		"id": {"alpha-one"}, "expected_state": {st}, "expected_revision": {rev}, "target_state": {"ready"},
	}); c != 200 {
		t.Fatalf("move-only active->ready release failed: %d %s", c, b)
	}
	st, rev, owner = readDetail(mover, "alpha-one")
	if st != "ready" || owner != "" {
		t.Fatalf("expected ready with cleared owner, got state=%q owner=%q", st, owner)
	}

	// Same rules apply on /api/tasks/edit/ when only changing state (no content edit).
	if c, b := mover.postJSON("/api/tasks/edit/", url.Values{
		"id": {"alpha-one"}, "expected_state": {st}, "expected_revision": {rev}, "target_state": {"active"},
	}); c != 200 {
		t.Fatalf("move-only ready->active via /api/tasks/edit/ failed: %d %s", c, b)
	}
	st, rev, owner = readDetail(mover, "alpha-one")
	if st != "active" || owner != "mover" {
		t.Fatalf("expected active owned by mover via edit endpoint, got state=%q owner=%q", st, owner)
	}

	// Active -> Done retains mover's ownership.
	if c, b := mover.postJSON("/api/tasks/move/", url.Values{
		"id": {"alpha-one"}, "expected_state": {st}, "expected_revision": {rev}, "target_state": {"done"},
	}); c != 200 {
		t.Fatalf("move-only active->done failed: %d %s", c, b)
	}
	st, rev, owner = readDetail(mover, "alpha-one")
	if st != "done" || owner != "mover" {
		t.Fatalf("expected done retaining mover owner, got state=%q owner=%q", st, owner)
	}

	// Starter CLI checker accepts every resulting task file!
	cmd := exec.Command("python3", filepath.Join(dir, "tools", "tasks.py"), "check")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tasks.py check failed after move-only workflow: %v\n%s", err, out)
	}
}

func TestAttentionAndPrerequisiteConflicts(t *testing.T) {
	base, dir, store, w, stop := startTeamFixture(t)
	defer stop()
	admin := newTestSession(t, base)
	if admin.login("admin", "admin-password-long-enough-123") != http.StatusSeeOther {
		t.Fatal("login")
	}
	docs := workspace.Documents{Workspace: dir}
	rec, err := docs.ReadTask("beta-one")
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"id": {"beta-one"}, "expected_state": {"ready"}, "expected_revision": {rec.Revision}}
	var missing string
	for _, target := range []string{"unknown", "secret-one"} {
		form.Set("blocked_by", target)
		status, body := admin.postJSON("/api/tasks/edit/", form)
		if status != 422 || (missing != "" && missing != body) {
			t.Fatalf("opaque error: %d %s", status, body)
		}
		missing = body
	}
	file := filepath.Join(dir, "tasks", "inbox", "beta-two.md")
	if err := os.WriteFile(file, []byte(sampleTask("beta-two", "Prerequisite", "beta", "")), 0600); err != nil {
		t.Fatal(err)
	}
	form.Set("blocked_by", "beta-two")
	form.Set("unblock_owner", "admin")
	form.Set("unblock_action", "Review")
	if status, body := admin.postJSON("/api/tasks/edit/", form); status != 200 {
		t.Fatal(body)
	}
	waits := taskWaits(t.Context(), store, w.Snapshot().Tasks, "admin")
	if len(waits) != 1 || !waits["beta-one"].Mine || len(waits["beta-one"].Pending) != 1 {
		t.Fatal(waits)
	}
	rec, err = docs.ReadTask("beta-one")
	if err != nil {
		t.Fatal(err)
	}
	form.Set("expected_revision", rec.Revision)
	form.Set("unblock_owner", "")
	form.Set("unblock_action", "")
	form.Set("target_state", "active")
	if code, body := admin.postJSON("/api/tasks/edit/", form); code != 409 || !strings.Contains(body, "beta-two") {
		t.Fatalf("%d: %s", code, body)
	}
	after, err := docs.ReadTask("beta-one")
	if err != nil || rec.Revision != after.Revision || after.State != "ready" {
		t.Fatal("stale edit wrote a draft")
	}
}

func TestWaitOwnerLosesAccess(t *testing.T) {
	ctx := t.Context()
	store, err := auth.Open(filepath.Join(t.TempDir(), "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	u, err := store.CreateUser(ctx, "alex", "Alex", "fixture-password-1234", false, false)
	if err != nil {
		t.Fatal(err)
	}
	team, err := store.CreateTeam(ctx, "docs", "docs")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddTeamMember(ctx, team.ID, u.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.SetTeamProjectGrant(ctx, team.ID, "docs", true, false, false); err != nil {
		t.Fatal(err)
	}
	tasks := []workspace.Task{{ID: "test", System: "docs", State: "ready", TaskMetadata: workspace.TaskMetadata{UnblockOwner: "alex", UnblockAction: "Review"}}}
	if !taskWaits(ctx, store, tasks, "alex")["test"].Mine {
		t.Fatal("personal wait missing")
	}
	if err := store.RemoveTeamMember(ctx, team.ID, u.ID); err != nil {
		t.Fatal(err)
	}
	wait := taskWaits(ctx, store, tasks, "alex")["test"]
	if wait.Mine || !strings.Contains(wait.Manual, "unavailable") {
		t.Fatal(wait)
	}
}
