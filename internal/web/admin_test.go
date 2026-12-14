package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eringen/projengine/internal/workspace"
)

func TestAdminAuthenticationAndSaving(t *testing.T) {
	for _, proxied := range []bool{false, true} {
		t.Run(fmt.Sprintf("proxy=%t", proxied), func(t *testing.T) {
			verifyAdminAuthenticationAndSaving(t, proxied)
		})
	}
}

func verifyAdminAuthenticationAndSaving(t *testing.T, proxied bool) {

	dir := t.TempDir()
	for _, state := range workspace.States {
		os.MkdirAll(filepath.Join(dir, "tasks", state), 0700)
	}
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Original\n"), 0644)
	os.WriteFile(filepath.Join(dir, "TEAM_RULES.md"), []byte("# Team rules\n"), 0644)
	os.MkdirAll(filepath.Join(dir, "history"), 0700)
	os.WriteFile(filepath.Join(dir, "history", "record.md"), []byte("# Agent record\n"), 0644)
	for _, args := range [][]string{{"init", "-q"}, {"add", "README.md", "TEAM_RULES.md", "history"}} {
		if err := exec.Command("git", append([]string{"-C", dir}, args...)...).Run(); err != nil {
			t.Fatal(err)
		}
	}
	w := workspace.NewWatcher(dir)
	w.Refresh(context.Background())
	docs := &workspace.Documents{Workspace: dir, BackupDir: t.TempDir(), LockFile: filepath.Join(t.TempDir(), "workspace.lock"), ExtraGuidance: []string{"TEAM_RULES.md"}}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	cfg := Config{Addr: addr, Hosts: []string{"127.0.0.1"}, AdminPassword: "test-admin-password-long-enough", SessionSecret: "test-session-secret-separate-and-long-enough", Documents: docs}
	base := "http://" + addr
	client := &http.Client{Timeout: time.Second}
	secureSessionCookie := false
	if proxied {
		target, _ := url.Parse(base)
		proxy := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(target))
		defer proxy.Close()
		base = proxy.URL
		cfg.PublicOrigin = base
		client = proxy.Client()
		client.Timeout = time.Second
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if req.Response != nil {
				for _, cookie := range req.Response.Cookies() {
					if cookie.Name == sessionCookieName {
						if !cookie.Secure {
							return fmt.Errorf("proxy session cookie lacks Secure")
						}
						secureSessionCookie = true
					}
				}
			}
			return nil
		}
	}
	app, err := New(cfg, w)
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
	jar, _ := cookiejar.New(nil)
	client.Jar = jar
	ready := false
	for i := 0; i < 100; i++ {
		resp, err := client.Get(base + "/healthz/")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ready {
		t.Fatal("admin fixture did not become healthy")
	}
	read := func(resp *http.Response) string { b, _ := io.ReadAll(resp.Body); resp.Body.Close(); return string(b) }
	resp, err := client.Get(base + "/admin/?file=README.md")
	if err != nil {
		t.Fatal(err)
	}
	if proxied {
		if !app.Config.CookieSecure {
			t.Fatal("Secure config not set")
		}
		for _, cookie := range resp.Cookies() {
			if !cookie.Secure {
				t.Fatalf("proxy cookie %s lacks Secure", cookie.Name)
			}
		}
	}
	body := read(resp)
	if resp.StatusCode != 200 || !strings.Contains(body, `id="login-username"`) || strings.Contains(body, "# Original") {
		t.Fatal("unauthenticated admin page leaked file")
	}
	csrfRE := regexp.MustCompile(`name="_csrf" value="([^"]+)"`)
	csrf := csrfRE.FindStringSubmatch(body)[1]
	post := func(endpoint string, values url.Values, origin string) *http.Response {
		req, _ := http.NewRequest("POST", base+endpoint, strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	form := url.Values{"_csrf": {csrf}, "file": {"README.md"}, "content": {"# Edited\n"}, "revision": {"invalid"}}
	resp = post("/admin/save/", form, base)
	read(resp)
	if resp.StatusCode != 401 {
		t.Fatal("unauthenticated write allowed")
	}
	resp = post("/admin/login/", url.Values{"_csrf": {csrf}, "username": {"admin"}, "password": {"test-admin-password-long-enough"}}, base)
	body = read(resp)
	if resp.StatusCode != 200 || !strings.Contains(body, "Choose an instruction to edit") {
		t.Fatalf("login failed: %d", resp.StatusCode)
	}
	if proxied {
		if !secureSessionCookie {
			t.Fatal("secure proxy session cookie missing")
		}
		secure, _ := url.Parse(base)
		if len(jar.Cookies(secure)) < 2 {
			t.Fatal("proxy session/CSRF cookies missing")
		}
	}
	if strings.Contains(body, "history/record.md") {
		t.Fatal("agent record leaked into default editing list")
	}
	resp, _ = client.Get(base + "/admin/?file=TEAM_RULES.md")
	body = read(resp)
	if !strings.Contains(body, `id="editor"`) || !strings.Contains(body, "# Team rules") {
		t.Fatal("additional guidance did not open in editor")
	}
	resp, _ = client.Get(base + "/admin/?section=records")
	body = read(resp)
	if !strings.Contains(body, "history/record.md") || strings.Contains(body, ">Workspace overview</strong>") {
		t.Fatal("record collection incorrect")
	}
	resp, _ = client.Get(base + "/admin/?file=history%2Frecord.md&section=guidance")
	body = read(resp)
	if strings.Contains(body, `id="editor"`) || !strings.Contains(body, `id="record-view"`) {
		t.Fatal("direct record link opened an editor")
	}
	record, _ := docs.Read(context.Background(), "history/record.md")
	recordForm := url.Values{"_csrf": {csrf}, "file": {record.Path}, "revision": {record.Revision}, "content": {"changed"}}
	resp = post("/admin/save/", recordForm, base)
	read(resp)
	if resp.StatusCode != 403 {
		t.Fatal("forged record save was not denied")
	}
	recordAfter, _ := os.ReadFile(filepath.Join(dir, "history", "record.md"))
	if string(recordAfter) != record.Content {
		t.Fatal("record changed")
	}
	backups, _ := os.ReadDir(docs.BackupDir)
	if len(backups) != 0 {
		t.Fatal("denied save created backup")
	}
	resp, _ = client.Get(base + "/admin/?file=README.md")
	body = read(resp)
	if !strings.Contains(body, "# Original") {
		t.Fatal("source not shown")
	}
	revRE := regexp.MustCompile(`name="revision" value="([^"]+)"`)
	form.Set("revision", revRE.FindStringSubmatch(body)[1])
	form.Set("_csrf", csrfRE.FindStringSubmatch(body)[1])
	resp = post("/admin/save/", form, "http://evil.example")
	read(resp)
	if resp.StatusCode != 403 {
		t.Fatal("cross-origin save allowed")
	}
	missing := url.Values{}
	for k, v := range form {
		if k != "_csrf" {
			missing[k] = v
		}
	}
	resp = post("/admin/save/", missing, base)
	read(resp)
	if resp.StatusCode != 403 {
		t.Fatal("missing CSRF allowed")
	}
	resp = post("/admin/preview/", url.Values{"_csrf": form["_csrf"], "content": {"**Preview**\n<script>alert(1)</script>"}}, base)
	body = read(resp)
	if resp.StatusCode != 200 || !strings.Contains(body, "<strong>Preview</strong>") || strings.Contains(body, "<script>") {
		t.Fatal("preview rendering unsafe or broken")
	}
	resp = post("/admin/save/", form, base)
	body = read(resp)
	if resp.StatusCode != 200 {
		t.Fatalf("save: %d %s", resp.StatusCode, body)
	}
	var result map[string]string
	if json.Unmarshal([]byte(body), &result) != nil || result["revision"] == "" {
		t.Fatal("missing revision")
	}
	b, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	if string(b) != "# Edited\n" {
		t.Fatal("save did not reach disk")
	}
	resp = post("/admin/save/", form, base)
	read(resp)
	if resp.StatusCode != 409 {
		t.Fatal("stale edit allowed")
	}
	resp, _ = client.Get(base + "/admin/raw/?file=../secret.md")
	read(resp)
	if resp.StatusCode != 404 {
		t.Fatal("traversal allowed")
	}
	resp = post("/admin/logout/", url.Values{"_csrf": form["_csrf"]}, base)
	read(resp)
	resp, _ = client.Get(base + "/admin/raw/?file=README.md")
	read(resp)
	if resp.StatusCode != 401 {
		t.Fatal("logout failed")
	}

}
