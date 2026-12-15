package web

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
	"github.com/labstack/echo/v4"
)

func TestProxyOriginGuard(t *testing.T) {
	public, err := validatePublicOrigin("https://dashboard.test/", []string{"localhost", "dashboard.test"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, host, origin, remote, method, path string
		configured                               bool
		want                                     int
	}{
		{"https proxy form", "dashboard.test", "https://dashboard.test", "192.168.1.2:1234", "POST", "/admin/save/", true, 200},
		{"wrong scheme", "dashboard.test", "http://dashboard.test", "192.168.1.2:1234", "POST", "/admin/save/", true, 403},
		{"wrong host", "dashboard.test", "https://evil.test", "192.168.1.2:1234", "POST", "/admin/save/", true, 403},
		{"wrong port", "dashboard.test", "https://dashboard.test:444", "192.168.1.2:1234", "POST", "/admin/save/", true, 403},
		{"missing origin", "dashboard.test", "", "192.168.1.2:1234", "POST", "/admin/save/", true, 403},
		{"untrusted forwarded scheme", "dashboard.test", "https://dashboard.test", "192.168.1.2:1234", "POST", "/admin/save/", false, 403},
		{"direct http still works", "dashboard.test", "http://dashboard.test", "192.168.1.2:1234", "POST", "/admin/save/", false, 200},
		{"public peer rejected", "dashboard.test", "https://dashboard.test", "203.0.113.8:1234", "POST", "/admin/save/", true, 403},
		{"unknown host rejected", "evil.test", "https://evil.test", "192.168.1.2:1234", "GET", "/", true, 403},
		{"local dashboard redirects", "localhost:8092", "", "127.0.0.1:1234", "GET", "/", true, 302},
		{"local healthz stays direct", "localhost:8092", "", "127.0.0.1:1234", "GET", "/healthz/", true, 200},
		{"local admin redirects", "localhost:8092", "", "127.0.0.1:1234", "GET", "/admin/?file=README.md", true, 302},
		{"local admin write rejected", "localhost:8092", "http://localhost:8092", "127.0.0.1:1234", "POST", "/admin/save/", true, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := echo.New()
			r := httptest.NewRequest(tc.method, "http://"+tc.host+tc.path, nil)
			r.RemoteAddr = tc.remote
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("X-Forwarded-Proto", "https")
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
			rec := httptest.NewRecorder()
			var configured *url.URL
			if tc.configured {
				configured = public
			}
			err := safety([]string{"localhost", "dashboard.test"}, configured)(func(c echo.Context) error { return c.String(200, "ok") })(e.NewContext(r, rec))
			if err != nil || rec.Code != tc.want {
				t.Fatalf("got %d, %v; want %d", rec.Code, err, tc.want)
			}
			if tc.want == 302 && rec.Header().Get("Location") != "https://dashboard.test"+tc.path {
				t.Fatalf("canonical redirect lost path: got %q", rec.Header().Get("Location"))
			}
		})
	}
	for _, invalid := range []string{"http://dashboard.test", "https://evil.test", "https://user:pass@dashboard.test", "https://dashboard.test/path", "https://dashboard.test?key=value", "https://dashboard.test?", "https://dashboard.test#fragment", "https://dashboard.test#", "https:///missing", "//dashboard.test"} {
		if _, err := validatePublicOrigin(invalid, []string{"dashboard.test"}); err == nil {
			t.Errorf("accepted invalid public origin %q", invalid)
		}
	}
}

func TestNetworkGuard(t *testing.T) {
	cases := []struct {
		host, remote, path, method string
		want                       int
	}{
		{"localhost", "127.0.0.1:1234", "/", "GET", 200},
		{"dashboard.test:8092", "192.168.1.5:1234", "/api/snapshot/", "GET", 200},
		{"evil.example", "127.0.0.1:1234", "/", "GET", 403},
		{"localhost", "8.8.8.8:1234", "/", "GET", 403},
		{"localhost", "127.0.0.1:1234", "/admin/", "GET", 200},
		{"localhost", "127.0.0.1:1234", "/public/../../preferences.md", "GET", 404},
		{"localhost", "127.0.0.1:1234", "/", "POST", 405},
	}
	for _, tc := range cases {
		t.Run(tc.host+tc.path+tc.method, func(t *testing.T) {
			e := echo.New()
			r := httptest.NewRequest(tc.method, "http://"+tc.host+tc.path, nil)
			r.RemoteAddr = tc.remote
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
			rec := httptest.NewRecorder()
			c := e.NewContext(r, rec)
			err := safety([]string{"localhost", "dashboard.test"}, nil)(func(c echo.Context) error { return c.String(200, "ok") })(c)
			if err != nil || rec.Code != tc.want {
				t.Fatalf("got %d, %v; want %d", rec.Code, err, tc.want)
			}
		})
	}
	for _, addr := range []string{":8092", "0.0.0.0:8092", "8.8.8.8:8092"} {
		if _, err := ValidateAddress(addr); err == nil {
			t.Fatalf("accepted %s", addr)
		}
	}
}

func TestRealPubEngineRoutes(t *testing.T) {
	source := t.TempDir()
	for _, state := range workspace.States {
		os.MkdirAll(filepath.Join(source, "tasks", state), 0700)
	}
	task := `---
id: "safe"
title: "<script>alert(1)</script>"
area: "code"
system: "project"
owner: "alex"
created: "2026-12-13"
updated: "2026-12-13"
---
## Outcome
**Markdown works**
<script>alert(2)</script>
[bad](javascript:alert(3))
## Context
Context
## Scope
Scope
## Approach
Build
## Completion checks
Check
## Handoff
Working
## Result

## Evidence
`
	os.WriteFile(filepath.Join(source, "tasks", "active", "safe.md"), []byte(task), 0600)
	w := workspace.NewWatcher(source)
	w.Refresh(context.Background())
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	app, err := New(Config{
		Addr:          addr,
		Hosts:         []string{"127.0.0.1"},
		AdminPassword: "test-admin-password-long-enough",
		SessionSecret: "test-session-secret-separate-and-long-enough",
	}, w)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.StartContext(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	noRedirect := &http.Client{
		Timeout: time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	ready := false
	for i := 0; i < 100; i++ {
		resp, err := noRedirect.Get("http://" + addr + "/healthz/")
		if err == nil {
			resp.Body.Close()
			ready = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ready {
		t.Fatal("server did not start")
	}

	// Verify signed-out protection before logging in.
	for _, path := range []string{"/", "/?task=safe", "/admin/"} {
		resp, err := noRedirect.Get("http://" + addr + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "/login/") {
			t.Fatalf("signed-out %s: got %d location %q", path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	for _, path := range []string{"/api/view/?view=board", "/api/snapshot/", "/api/tasks/?id=safe"} {
		resp, err := noRedirect.Get("http://" + addr + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("signed-out %s: got %d, want 401", path, resp.StatusCode)
		}
	}

	// Sign in via /login/ with CSRF and same-origin headers.
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Timeout: time.Second, Jar: jar}
	loginPageResp, err := client.Get("http://" + addr + "/login/")
	if err != nil {
		t.Fatal(err)
	}
	loginBody, _ := io.ReadAll(loginPageResp.Body)
	loginPageResp.Body.Close()
	if loginPageResp.StatusCode != 200 || !strings.Contains(string(loginBody), `id="login-username"`) {
		t.Fatalf("login page failed: %d", loginPageResp.StatusCode)
	}
	csrfRE := regexp.MustCompile(`name="_csrf" value="([^"]+)"`)
	csrf := csrfRE.FindStringSubmatch(string(loginBody))[1]
	loginReq, _ := http.NewRequest("POST", "http://"+addr+"/login/", strings.NewReader(url.Values{
		"_csrf":    {csrf},
		"username": {"admin"},
		"password": {"test-admin-password-long-enough"},
	}.Encode()))
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginReq.Header.Set("Origin", "http://"+addr)
	loginResp, err := client.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(loginResp.Body)
	loginResp.Body.Close()
	if loginResp.StatusCode != 200 {
		t.Fatalf("login post failed: %d", loginResp.StatusCode)
	}

	for _, path := range []string{"/?task=safe", "/admin/", "/api/view/?view=board", "/api/snapshot/", "/public/talkdom.js", "/public/talkdom-ws.js", "/public/theme.js", "/public/app.js", "/public/style.css"} {
		resp, err := client.Get("http://" + addr + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d", path, resp.StatusCode)
		}
		policy := "no-store"
		if strings.HasPrefix(path, "/public/") {
			policy = "private, no-cache"
			tag := resp.Header.Get("ETag")
			if tag == "" {
				t.Fatalf("%s has no tag", path)
			}
			req, _ := http.NewRequest("GET", "http://"+addr+path, nil)
			req.Header.Set("If-None-Match", tag)
			cached, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, _ := io.ReadAll(cached.Body)
			cached.Body.Close()
			if cached.StatusCode != 304 || len(data) != 0 {
				t.Fatalf("%s did not revalidate: %d, %d bytes", path, cached.StatusCode, len(data))
			}
		}
		if resp.Header.Get("Cache-Control") != policy || strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'self' 'unsafe-inline'") {
			t.Fatal("security headers overridden")
		}
		if path == "/public/theme.js" && !strings.Contains(resp.Header.Get("Content-Type"), "text/javascript") {
			t.Fatalf("theme.js content-type: %q", resp.Header.Get("Content-Type"))
		}
		if path == "/?task=safe" || path == "/admin/" {
			html := string(body)
			themeIdx := strings.Index(html, `<script src="/public/theme.js"></script>`)
			cssIdx := strings.Index(html, `<link rel="stylesheet" href="/public/style.css">`)
			if themeIdx < 0 || cssIdx < 0 || themeIdx > cssIdx {
				t.Fatalf("%s must load synchronous /public/theme.js before style.css", path)
			}
			for _, id := range []string{`value="default"`, `value="nord"`, `value="solarized-light"`, `value="adwaita"`} {
				if !strings.Contains(html, id) {
					t.Fatalf("%s missing theme option %s", path, id)
				}
			}
		}
		if path == "/?task=safe" {
			html := string(body)
			if strings.Contains(html, "<script>alert(") || strings.Contains(html, "href=\"javascript:") {
				t.Fatal("task content was not escaped")
			}
			if !strings.Contains(html, "<strong>Markdown works</strong>") {
				t.Fatal("PubEngine Markdown was not rendered")
			}
		}
	}
	for _, path := range []string{"/admin/post/test/", "/feed.xml", "/public/secret.env", "/tasks/active/safe.md"} {
		resp, err := client.Get("http://" + addr + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatalf("unwanted route %s: %d", path, resp.StatusCode)
		}
	}
}

func TestFilters(t *testing.T) {
	snapshot := workspace.Snapshot{
		Tasks: []workspace.Task{
			{ID: "a", Title: "Ship dashboard", System: "demo", Owner: "alex", State: "active", Sections: map[string]string{"Handoff": "Browser testing"}},
			{ID: "b", Title: "Other", System: "else", Owner: "sam", State: "done"},
		},
		Commits: []workspace.Commit{{Hash: "abc1234", Subject: "Secret commit"}},
	}
	adminPerms := auth.Permissions{User: auth.User{Username: "admin", IsAdmin: true}, AllProjects: true}
	p := visiblePage(filterSnapshot(snapshot, adminPerms), url.Values{"q": {"browser"}, "owner": {"alex"}, "project": {"demo"}}, adminPerms, workspace.PublishStatus{}, nil)
	if p.Shown != 1 || p.Tasks[0].ID != "a" || p.Active != 1 || p.Done != 1 || len(p.Snapshot.Commits) != 1 {
		t.Fatal("filter or global counts wrong")
	}

	restricted := auth.Permissions{
		User:     auth.User{Username: "alice"},
		Projects: map[string]auth.ProjectGrant{"demo": {Project: "demo", CanView: true}},
	}
	rp := visiblePage(filterSnapshot(snapshot, restricted), url.Values{"task": {"b"}}, restricted, workspace.PublishStatus{}, nil)
	if rp.Shown != 1 || rp.Done != 0 || rp.Detail != nil || len(rp.Projects) != 1 || len(rp.Snapshot.Commits) != 0 {
		t.Fatalf("restricted visibility leaked hidden project or commits: shown=%d done=%d detail=%v projects=%d commits=%d", rp.Shown, rp.Done, rp.Detail, len(rp.Projects), len(rp.Snapshot.Commits))
	}
}

func TestReadyQueue(t *testing.T) {
	task := func(id, project, state string) workspace.Task {
		return workspace.Task{ID: id, Title: id, System: project, State: state, Area: "code",
			Created: "2026-01-01", Updated: "2026-01-01",
			Sections: map[string]string{"Outcome": "ok", "Approach": "ok", "Completion checks": "ok"}}
	}
	s := workspace.Snapshot{Tasks: []workspace.Task{
		task("next", "busy", "ready"), task("next-free", "free", "ready"), task("other", "busy", "active"),
		task("view", "look", "ready"), task("hidden", "secret", "ready"),
	}}
	perms := auth.Permissions{Projects: map[string]auth.ProjectGrant{
		"busy": {CanView: true, CanMoveTasks: true}, "free": {CanView: true, CanMoveTasks: true}, "look": {CanView: true},
	}}
	q := url.Values{"claimable": {"1"}, "q": {"next"}}
	pub := workspace.PublishStatus{TasksWritable: true}
	p := visiblePage(filterSnapshot(s, perms), q, perms, pub, nil)
	if p.Ready != 3 || p.CanStart != 1 || p.Shown != 1 || p.Tasks[0].ID != "next-free" || p.ClaimReasons["next"] != "Project busy · other" {
		t.Fatalf("ready=%d available=%d shown=%d reasons=%v", p.Ready, p.CanStart, p.Shown, p.ClaimReasons)
	}
	if p.Link("task", "next-free") != "/?claimable=1&q=next&task=next-free&view=board" || p.Link("state", "ready") != "/?q=next&state=ready&view=board" {
		t.Fatal("queue navigation lost context")
	}
	q.Del("q")
	q.Set("project", "look")
	if got := visiblePage(filterSnapshot(s, perms), q, perms, pub, nil); got.Shown != 0 || !strings.Contains(got.EmptyReason, "move permission") {
		t.Fatal(got.EmptyReason)
	}
	q.Del("project")
	if got := visiblePage(filterSnapshot(s, perms), q, perms, workspace.PublishStatus{}, nil); got.Shown != 0 || !strings.Contains(got.EmptyReason, "read-only") {
		t.Fatal(got.EmptyReason)
	}
	q.Set("state", "ready")
	if got := visiblePage(filterSnapshot(s, perms), q, perms, pub, nil); got.Claimable || got.Shown != 3 {
		t.Fatal("all ready must include unavailable tasks")
	}
}
