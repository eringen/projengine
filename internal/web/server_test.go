package web

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eringen/projengine/internal/workspace"
	"github.com/labstack/echo/v4"
	"net/http/httptest"
)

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
			err := safety([]string{"localhost", "dashboard.test"})(func(c echo.Context) error { return c.String(200, "ok") })(c)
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
	app, err := New(Config{Addr: addr, Hosts: []string{"127.0.0.1"}}, w)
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
	client := &http.Client{Timeout: time.Second}
	ready := false
	for i := 0; i < 100; i++ {
		resp, err := client.Get("http://" + addr + "/healthz/")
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
	for _, path := range []string{"/?task=safe", "/admin/", "/api/view/?view=board", "/api/snapshot/", "/public/talkdom.js", "/public/theme.js", "/public/app.js", "/public/style.css"} {
		resp, err := client.Get("http://" + addr + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d", path, resp.StatusCode)
		}
		if resp.Header.Get("Cache-Control") != "no-store" || strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'self' 'unsafe-inline'") {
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
	snapshot := workspace.Snapshot{Tasks: []workspace.Task{{ID: "a", Title: "Ship dashboard", System: "demo", Owner: "alex", State: "active", Sections: map[string]string{"Handoff": "Browser testing"}}, {ID: "b", Title: "Other", System: "else", Owner: "sam", State: "done"}}}
	p := data(snapshot, map[string][]string{"q": {"browser"}, "owner": {"alex"}, "project": {"demo"}})
	if p.Shown != 1 || p.Tasks[0].ID != "a" || p.Active != 1 || p.Done != 1 {
		t.Fatal("filter or global counts wrong")
	}
}
