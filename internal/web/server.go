package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/eringen/projengine/internal/workspace"
	"github.com/eringen/pubengine"
	"github.com/eringen/pubengine/markdown"
	"github.com/labstack/echo/v4"
)

//go:embed templates.html admin.html workflow.html assets/*
var files embed.FS

type Config struct {
	WorkspaceName                string
	Addr                         string
	Hosts                        []string
	PublicOrigin                 string
	AdminPassword, SessionSecret string
	Documents                    *workspace.Documents
}
type Project struct {
	Name                string
	Total, Active, Done int
	Percent             int
}
type Owner struct {
	Name  string
	Count int
}
type Column struct {
	State string
	Tasks []workspace.Task
}
type Page struct {
	AdminPage                         bool
	Focus                             []workspace.Task
	Snapshot                          workspace.Snapshot
	View, Query, System, Owner, State string
	Tasks                             []workspace.Task
	Projects                          []Project
	Owners                            []Owner
	Columns                           []Column
	Active, Ready, Done               int
	Detail                            *workspace.Task
	Sections                          []string
	Shown                             int
}

func (p Page) Link(values ...string) string {
	q := url.Values{}
	if p.View != "overview" {
		q.Set("view", p.View)
	}
	if p.Query != "" {
		q.Set("q", p.Query)
	}
	if p.System != "" {
		q.Set("project", p.System)
	}
	if p.Owner != "" {
		q.Set("owner", p.Owner)
	}
	if p.State != "" {
		q.Set("state", p.State)
	}
	for i := 0; i+1 < len(values); i += 2 {
		if values[i+1] == "" {
			q.Del(values[i])
		} else {
			q.Set(values[i], values[i+1])
		}
	}
	if len(q) == 0 {
		return "/"
	}
	return "/?" + q.Encode()
}
func data(s workspace.Snapshot, q url.Values) Page {
	p := Page{Snapshot: s, View: q.Get("view"), Query: q.Get("q"), System: q.Get("project"), Owner: q.Get("owner"), State: q.Get("state"), Sections: workspace.SectionNames}
	switch p.View {
	case "board", "projects", "activity", "workflow":
	default:
		p.View = "overview"
	}
	if p.View == "workflow" {
		p.Query = ""
		p.System = ""
		p.Owner = ""
		p.State = ""
	}
	groups := map[string]*Project{}
	owners := map[string]int{}
	for _, t := range s.Tasks {
		if groups[t.System] == nil {
			groups[t.System] = &Project{Name: t.System}
		}
		g := groups[t.System]
		g.Total++
		switch t.State {
		case "active":
			p.Active++
			g.Active++
		case "ready":
			p.Ready++
		case "done":
			p.Done++
			g.Done++
		}
		if t.Owner != "" {
			owners[t.Owner] += 0
			if t.State == "active" {
				owners[t.Owner]++
			}
		}
		if t.ID == q.Get("task") {
			copy := t
			p.Detail = &copy
		}
		if p.System != "" && t.System != p.System || p.Owner != "" && t.Owner != p.Owner || p.State != "" && t.State != p.State {
			continue
		}
		haystack := t.Title + " " + t.ID + " " + t.System + " " + t.Owner
		for _, section := range t.Sections {
			haystack += " " + section
		}
		if p.Query != "" && !strings.Contains(strings.ToLower(haystack), strings.ToLower(p.Query)) {
			continue
		}
		p.Tasks = append(p.Tasks, t)
	}
	for _, g := range groups {
		g.Percent = g.Done * 100 / g.Total
		p.Projects = append(p.Projects, *g)
	}
	sort.Slice(p.Projects, func(i, j int) bool {
		a, b := p.Projects[i], p.Projects[j]
		if a.Active != b.Active {
			return a.Active > b.Active
		}
		return a.Name < b.Name
	})
	for name, count := range owners {
		p.Owners = append(p.Owners, Owner{name, count})
	}
	sort.Slice(p.Owners, func(i, j int) bool {
		a, b := p.Owners[i], p.Owners[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Name < b.Name
	})
	for _, state := range workspace.States {
		col := Column{State: state}
		for _, t := range p.Tasks {
			if t.State == state {
				col.Tasks = append(col.Tasks, t)
			}
		}
		p.Columns = append(p.Columns, col)
	}
	for _, state := range []string{"active", "ready", "inbox"} {
		for _, t := range p.Tasks {
			if t.State == state {
				p.Focus = append(p.Focus, t)
			}
		}
	}
	p.Shown = len(p.Tasks)
	return p
}

func New(cfg Config, watcher *workspace.Watcher) (*pubengine.App, error) {
	publicOrigin, err := validatePublicOrigin(cfg.PublicOrigin, cfg.Hosts)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.WorkspaceName) == "" {
		cfg.WorkspaceName = "Workspace"
	}
	templates, err := template.New("app").Funcs(template.FuncMap{
		"workspaceName": func() string { return cfg.WorkspaceName },
		"cardData": func(p Page, t workspace.Task) any {
			return struct {
				Page Page
				Task workspace.Task
			}{p, t}
		},
		"initial": func(s string) string {
			if s == "" {
				return "–"
			}
			return strings.ToUpper(string([]rune(s)[0]))
		},
		"recent": func(tasks []workspace.Task) []workspace.Task {
			out := []workspace.Task{}
			for _, t := range tasks {
				if t.State == "done" {
					out = append(out, t)
					if len(out) == 4 {
						break
					}
				}
			}
			return out
		},
		"label": func(s string) string {
			if s == "" {
				return "Unassigned"
			}
			return strings.ReplaceAll(s, "-", " ")
		},
		"short": func(s string) string {
			r := []rune(s)
			if len(r) > 150 {
				return string(r[:147]) + "…"
			}
			return s
		},
		"when": func(t time.Time) string {
			if t.IsZero() {
				return "Not yet read"
			}
			return t.Local().Format("02 Jan · 15:04:05")
		},
		"md": func(s string) (template.HTML, error) {
			var b bytes.Buffer
			err := markdown.Markdown(s).Render(context.Background(), &b)
			return template.HTML(b.String()), err
		},
	}).ParseFS(files, "templates.html", "admin.html", "workflow.html")
	if err != nil {
		return nil, err
	}
	var key [32]byte
	if _, err = rand.Read(key[:]); err != nil {
		return nil, err
	}
	secret := hex.EncodeToString(key[:])
	password := secret
	if cfg.Documents != nil {
		if len(cfg.AdminPassword) < 24 || len(cfg.SessionSecret) < 32 || subtle.ConstantTimeCompare([]byte(cfg.AdminPassword), []byte(cfg.SessionSecret)) == 1 {
			return nil, fmt.Errorf("admin needs distinct private password (24+ characters) and session secret (32+ characters)")
		}
		password = cfg.AdminPassword
		secret = cfg.SessionSecret
	}
	siteURL := "http://" + cfg.Addr
	if publicOrigin != nil {
		siteURL = publicOrigin.String()
	}
	app := pubengine.New(pubengine.SiteConfig{Name: "ProjEngine", Addr: cfg.Addr, URL: siteURL, CookieSecure: publicOrigin != nil, DatabasePath: ":memory:", AdminPassword: password, SessionSecret: secret, AnalyticsEnabled: false}, adminViews(templates, cfg.Documents != nil), pubengine.WithIPExtractor(echo.ExtractIPDirect()), pubengine.WithCustomRoutes(func(a *pubengine.App) {
		mount(a.Echo, watcher, templates)
		mountAdmin(a.Echo, templates, cfg.Documents, watcher.Published != nil)
	}))
	// Register before PubEngine middleware, protecting redirects and all built-in routes too.
	app.Echo.Pre(safety(cfg.Hosts, publicOrigin))
	return app, nil
}

func mount(e *echo.Echo, w *workspace.Watcher, t *template.Template) {
	render := func(name string) echo.HandlerFunc {
		return func(c echo.Context) error {
			if len(c.Request().URL.RawQuery) > 4096 {
				return c.String(414, "Query too long")
			}
			var b bytes.Buffer
			if err := t.ExecuteTemplate(&b, name, data(w.Snapshot(), c.QueryParams())); err != nil {
				return err
			}
			return c.HTMLBlob(200, b.Bytes())
		}
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		e.Add(method, "/", render("page"))
		e.Add(method, "/api/view/", render("workspace"))
		e.Add(method, "/api/snapshot/", func(c echo.Context) error { return c.JSON(200, w.Snapshot()) })
		e.Add(method, "/healthz/", func(c echo.Context) error {
			if !w.Snapshot().Available {
				return c.JSON(503, map[string]string{"status": "source unavailable"})
			}
			return c.JSON(200, map[string]string{"status": "ok"})
		})
	}
	assetFS, _ := fs.Sub(files, "assets")
	for _, name := range []string{"style.css", "theme.js", "app.js", "editor.js", "favicon.svg"} {
		body, _ := fs.ReadFile(assetFS, name)
		kind := map[string]string{"style.css": "text/css; charset=utf-8", "theme.js": "text/javascript; charset=utf-8", "app.js": "text/javascript; charset=utf-8", "editor.js": "text/javascript; charset=utf-8", "favicon.svg": "image/svg+xml"}[name]
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			e.Add(method, "/public/"+name, func(c echo.Context) error { return c.Blob(200, kind, body) })
		}
	}
}

// PublicOrigin is an explicit HTTPS endpoint, not a value inferred from headers.
func validatePublicOrigin(value string, hosts []string) (*url.URL, error) {
	if value == "" {
		return nil, nil
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || (u.Path != "" && u.Path != "/") || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(value, "#") {
		return nil, fmt.Errorf("public origin must be an HTTPS origin without credentials, path, query, or fragment")
	}
	for _, host := range hosts {
		if strings.EqualFold(host, u.Hostname()) {
			u.Host = strings.ToLower(u.Host)
			u.Path = ""
			return u, nil
		}
	}
	return nil, fmt.Errorf("public origin hostname must also be included in allowed hosts")
}

func safety(hosts []string, publicOrigin *url.URL) echo.MiddlewareFunc {
	allowed := map[string]bool{}
	for _, h := range hosts {
		allowed[strings.ToLower(h)] = true
	}
	paths := map[string]bool{"/": true, "/api/view/": true, "/api/snapshot/": true, "/healthz/": true, "/public/talkdom.js": true, "/public/theme.js": true, "/public/app.js": true, "/public/style.css": true, "/public/favicon.svg": true, "/public/editor.js": true, "/admin/": true, "/admin/raw/": true, "/admin/login/": true, "/admin/logout/": true, "/admin/save/": true, "/admin/preview/": true}
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Response().Before(func() {
				h := c.Response().Header()
				h.Set("Cache-Control", "no-store")
				h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; font-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
				h.Set("Referrer-Policy", "same-origin")
				h.Set("X-Content-Type-Options", "nosniff")
				h.Set("X-Frame-Options", "DENY")
				h.Set("X-Robots-Tag", "noindex, nofollow, noarchive")
				h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
			})
			host := c.Request().Host
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
			if !allowed[strings.ToLower(host)] {
				return c.String(403, "Host is not allowed")
			}
			remote, _, err := net.SplitHostPort(c.Request().RemoteAddr)
			ip, ipErr := netip.ParseAddr(remote)
			if err != nil || ipErr != nil || !(ip.IsPrivate() || ip.IsLoopback()) {
				return c.String(403, "Private network access only")
			}
			if !paths[c.Request().URL.Path] {
				return c.String(404, "Not found")
			}
			writePath := map[string]bool{"/admin/login/": true, "/admin/logout/": true, "/admin/save/": true, "/admin/preview/": true}[c.Request().URL.Path]
			if publicOrigin != nil && strings.HasPrefix(c.Request().URL.Path, "/admin/") && c.Request().Host != publicOrigin.Host {
				if !writePath && (c.Request().Method == http.MethodGet || c.Request().Method == http.MethodHead) {
					return c.Redirect(http.StatusFound, publicOrigin.String()+c.Request().URL.RequestURI())
				}
				return c.String(403, "Use the configured admin origin")
			}
			if c.Request().Method == http.MethodPost && writePath {
				origin, err := url.Parse(c.Request().Header.Get("Origin"))
				scheme := "http"
				if c.Request().TLS != nil {
					scheme = "https"
				}
				if publicOrigin != nil {
					scheme = publicOrigin.Scheme
				}
				if err != nil || origin.Host != c.Request().Host || origin.Scheme != scheme || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
					return c.String(403, "Same-origin form submission required")
				}
			} else if c.Request().Method != http.MethodGet && c.Request().Method != http.MethodHead || writePath {
				c.Response().Header().Set("Allow", "GET, HEAD")
				if writePath {
					c.Response().Header().Set("Allow", "POST")
				}
				return c.String(405, "Method not allowed")
			}
			return next(c)
		}
	}
}

func ValidateAddress(addr string) (string, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return "", err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !(ip.IsPrivate() || ip.IsLoopback()) {
		return "", fmt.Errorf("listen address must use a private or loopback IP")
	}
	return host, nil
}
