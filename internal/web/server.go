package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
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

	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
	"github.com/eringen/pubengine"
	"github.com/eringen/pubengine/markdown"
	"github.com/labstack/echo/v4"
)

//go:embed templates.html follow.html admin.html login.html workflow.html list.html activity.html deliverables.html keys.html assets/*
var files embed.FS

type Config struct {
	APITokens                    bool
	WorkspaceName                string
	Addr                         string
	Hosts                        []string
	PublicOrigin                 string
	AdminPassword, SessionSecret string
	Documents                    *workspace.Documents
	Auth                         *auth.Store
}

type Project struct {
	Subject
	Name                string
	Total, Active, Done int
	Percent             int
}
type Owner struct {
	Subject
	Name  string
	Count int
}
type Column struct {
	State string
	Tasks []workspace.Task
}
type Page struct {
	directory                         discovery
	Collection, Assignee              string
	FollowingUnread                   int
	OnlyUnread                        bool
	APITokens                         bool
	Keys                              []auth.Token
	Artifacts, Outputs                []Artifact
	Activity                          Activity
	DeviceScope                       string
	Opened                            map[string]string
	Groups                            []ListGroup
	Options                           url.Values
	Rollup                            map[string]*Progress
	Stale, Unscoped                   []workspace.Task
	AdminPage                         bool
	AdminSection                      string
	User                              auth.User
	Perms                             auth.Permissions
	CSRF                              string
	TasksWritable                     bool
	Publish                           workspace.PublishStatus
	EditableProjects                  []string
	Focus                             []workspace.Task
	Snapshot                          workspace.Snapshot
	View, Query, System, Owner, State string
	Tasks                             []workspace.Task
	Projects                          []Project
	Owners                            []Owner
	Columns                           []Column
	Active, Ready, Done               int
	Claimable                         bool
	Attention                         string
	Waits                             map[string]*Wait
	ForYou                            int
	CanStart                          int
	ClaimReasons                      map[string]string
	EmptyReason                       string
	Detail                            *workspace.Task
	Sections                          []string
	Shown                             int
}

func (p Page) Link(values ...string) string {
	q := viewOptions(p.Options)
	if p.Collection != "" {
		q.Set("collection", p.Collection)
	}
	if p.Assignee != "" {
		q.Set("assignee", p.Assignee)
	}
	if p.OnlyUnread {
		q.Set("unread", "1")
	}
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
	if p.Attention != "" {
		q.Set("attention", p.Attention)
	}
	if p.Claimable {
		q.Set("claimable", "1")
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
	if q.Get("view") != "following" {
		q.Del("unread")
	}
	if q.Get("state") != "" || q.Get("view") != "board" {
		q.Del("claimable")
		q.Del("attention")
	}
	if q.Get("claimable") != "" {
		q.Del("attention")
	}
	if len(q) == 0 {
		return "/"
	}
	return "/?" + q.Encode()
}

const checkoutConflict = "The checkout differs from the published board. Sync before claiming."

func (p Page) claimReason(t workspace.Task, activeID string) string {
	switch {
	case !p.TasksWritable:
		return "Tasks are read-only"
	case !p.Perms.CanMoveTasks(t.System):
		return "Move permission required"
	case p.Publish.CheckoutBehind:
		return checkoutConflict
	case p.Waits[t.ID] != nil && p.Waits[t.ID].Manual != "":
		return "Clear the manual wait first"
	case p.Waits[t.ID] != nil && p.Waits[t.ID].Message != "":
		return p.Waits[t.ID].Message
	case activeID != "":
		return "Project busy · " + activeID
	}
	if err := workspace.ValidateTaskWorkflow(t, nil); err != nil {
		return err.Error()
	}
	return ""
}

func (p Page) CanMoveTask(t workspace.Task) bool {
	if !p.TasksWritable {
		return false
	}
	if !p.Perms.CanMoveTasks(t.System) {
		return false
	}
	if t.State == "active" {
		return p.Perms.CanTransferActiveClaim(t.Owner)
	}
	return true
}

func (p Page) CanEditTask(t workspace.Task) bool {
	return p.TasksWritable && p.Perms.CanEditTasks(t.System)
}

func (p Page) CanEditDetail() bool {
	return p.Detail != nil && p.CanEditTask(*p.Detail)
}

func (p Page) CanMoveDetail() bool {
	return p.Detail != nil && p.CanMoveTask(*p.Detail)
}

func filterSnapshot(s workspace.Snapshot, perms auth.Permissions) workspace.Snapshot {
	if perms.User.IsAdmin || perms.AllProjects {
		return s
	}
	out := s
	out.Tasks = make([]workspace.Task, 0, len(s.Tasks))
	for _, t := range s.Tasks {
		if perms.CanViewProject(t.System) {
			out.Tasks = append(out.Tasks, t)
		}
	}
	// Do not expose global Git commit subjects to users with restricted project visibility.
	out.Commits = []workspace.Commit{}
	out.PublishedCommit = ""
	// Parser warnings may contain paths or identifiers from other projects.
	if len(out.Warnings) > 0 {
		out.Warnings = []string{"Workspace warnings are available to an administrator."}
	}
	return out
}

func matchesSearch(t workspace.Task, query string) bool {
	fields := []string{t.Title, t.ID, t.System, t.Owner, t.Priority, t.Mode, t.Parent,
		strings.Join(t.Tags, " "), strings.Join(t.BlockedBy, " "), t.UnblockOwner, t.UnblockAction, t.BlockedReason}
	for _, section := range t.Sections {
		fields = append(fields, section)
	}
	return strings.Contains(strings.ToLower(strings.Join(fields, " ")), query)
}

func visiblePage(filtered workspace.Snapshot, q url.Values, perms auth.Permissions, pub workspace.PublishStatus, waits map[string]*Wait) Page {
	return buildPage(filtered, q, perms, pub, waits, discover(filtered, nil, nil))
}
func buildPage(filtered workspace.Snapshot, q url.Values, perms auth.Permissions, pub workspace.PublishStatus, waits map[string]*Wait, d discovery) Page {
	p := Page{
		directory: d, Opened: d.opened, Collection: q.Get("collection"), Assignee: q.Get("assignee"),
		OnlyUnread:    q.Get("view") == "following" && q.Get("unread") == "1",
		User:          perms.User,
		Publish:       pub,
		TasksWritable: pub.TasksWritable,
		ClaimReasons:  make(map[string]string),
		Waits:         waits,
		Perms:         perms,
		Snapshot:      filtered,
		View:          q.Get("view"),
		Query:         q.Get("q"),
		System:        q.Get("project"),
		Owner:         q.Get("owner"),
		State:         q.Get("state"),
		Sections:      workspace.SectionNames,
	}
	if q.Get("claimable") == "1" && p.State == "" && (p.View == "board" || p.View == "" || p.View == "overview") {
		p.View, p.Claimable = "board", true
	}
	if queue := q.Get("attention"); (queue == "all" || queue == "mine") && !p.Claimable && p.State == "" && (p.View == "" || p.View == "board" || p.View == "overview") {
		p.View, p.Attention = "board", queue
	}
	for _, w := range waits {
		if w.Mine {
			p.ForYou++
		}
	}
	switch p.View {
	case "keys", "following", "board", "list", "deliverables", "projects", "activity", "workflow":
	default:
		p.View = "overview"
	}
	if p.View == "workflow" {
		p.Collection, p.Assignee = "", ""
		p.Query = ""
		p.System = ""
		p.Owner = ""
		p.State = ""
	}
	groups := map[string]*Project{}
	owners := map[string]int{}
	knownProjects := []string{}
	seen := map[string]bool{}
	// Occupancy comes from the entire visible snapshot, even if search hides the owner.
	active := make(map[string]string)
	for _, t := range filtered.Tasks {
		if t.State == "active" {
			active[t.System] = t.ID
		}
	}
	p.Options = viewOptions(q)
	p.progress()
	now := time.Now()
	query := strings.ToLower(p.Query)
	matchingReady, movableReady := 0, 0
	for _, t := range filtered.Tasks {
		project, owner := p.ProjectFor(t.System), p.OwnerFor(t.Owner)
		if !seen[t.System] {
			knownProjects = append(knownProjects, t.System)
			seen[t.System] = true
		}
		g := groups[project.Key]
		if g == nil {
			g = &Project{Name: project.Label, Subject: project}
			groups[project.Key] = g
		}
		g.Total++
		switch t.State {
		case "active":
			p.Active++
			g.Active++
		case "ready":
			p.Ready++
			reason := p.claimReason(t, active[t.System])
			if reason == "" {
				p.CanStart++
			} else {
				p.ClaimReasons[t.ID] = reason
			}
		case "done":
			p.Done++
			g.Done++
		}
		if t.Owner != "" {
			owners[owner.Key] += 0
			if t.State == "active" {
				owners[owner.Key]++
			}
		}
		if t.ID == q.Get("task") {
			copy := t
			p.Detail = &copy
		}
		if project.Following || owner.Following {
			if p.Unread(t) {
				p.FollowingUnread++
			} else if p.OnlyUnread {
				continue
			}
		} else if p.View == "following" {
			continue
		}
		if !p.MatchesProject(t.System) || p.Assignee != "" && owner.Key != "assignee:"+p.Assignee || p.Owner != "" && t.Owner != p.Owner || p.State != "" && t.State != p.State {
			continue
		}
		if !p.matchesOptions(t, now) || query != "" && !p.matchesNames(t, query) {
			continue
		}
		if p.Attention != "" {
			p.triage(t, now)
			if w, ok := waits[t.ID]; !ok || (p.Attention == "mine" && !w.Mine) {
				continue
			}
		}
		if p.Claimable {
			if t.State != "ready" {
				continue
			}
			matchingReady++
			if p.Perms.CanMoveTasks(t.System) {
				movableReady++
			}
			if p.ClaimReasons[t.ID] != "" {
				continue
			}
		}
		p.Tasks = append(p.Tasks, t)
	}
	if p.Claimable && len(p.Tasks) == 0 {
		switch {
		case !p.TasksWritable:
			p.EmptyReason = "Tasks are read-only in this workspace."
		case !p.Perms.CanMoveAnyTask() || (matchingReady > 0 && movableReady == 0):
			p.EmptyReason = "You need move permission to claim tasks in these projects."
		case matchingReady == 0:
			p.EmptyReason = "No Ready tasks match these filters."
		case p.Publish.CheckoutBehind:
			p.EmptyReason = checkoutConflict
		default:
			p.EmptyReason = "No tasks can be claimed yet. See all Ready tasks for the reasons."
		}
	}
	p.sortTasks()
	if p.View == "list" {
		p.makeList()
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
	for key, count := range owners {
		subject := d.subjects[key]
		p.Owners = append(p.Owners, Owner{Subject: subject, Name: subject.Label, Count: count})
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
	if dir := filtered.Directory; dir != nil {
		for id := range dir.Systems {
			if !seen[id] && perms.CanEditTasks(id) {
				knownProjects = append(knownProjects, id)
			}
		}
	}
	p.EditableProjects = perms.EditableProjects(knownProjects)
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
		"choices":       strings.Fields,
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
		"join": strings.Join,
		"allowedTransitions": func(state string) []string {
			out := []string{}
			for _, s := range workspace.States {
				if s != state && workspace.AllowedTransition(state, s) {
					out = append(out, s)
				}
			}
			return out
		},
	}).ParseFS(files, "templates.html", "follow.html", "admin.html", "login.html", "workflow.html", "list.html", "activity.html", "deliverables.html", "keys.html")
	if err != nil {
		return nil, err
	}
	var key [32]byte
	if _, err = rand.Read(key[:]); err != nil {
		return nil, err
	}
	secret := hex.EncodeToString(key[:])
	password := secret
	if cfg.AdminPassword != "" || cfg.SessionSecret != "" {
		if len(cfg.AdminPassword) < 24 || len(cfg.SessionSecret) < 32 || subtle.ConstantTimeCompare([]byte(cfg.AdminPassword), []byte(cfg.SessionSecret)) == 1 {
			return nil, fmt.Errorf("admin needs distinct private password (24+ characters) and session secret (32+ characters)")
		}
		password = cfg.AdminPassword
		secret = cfg.SessionSecret
	}

	store := cfg.Auth
	if store == nil {
		store, err = auth.Open(":memory:")
		if err != nil {
			return nil, err
		}
		if cfg.AdminPassword != "" {
			if _, err := store.EnsureBootstrapAdmin(context.Background(), "admin", cfg.AdminPassword); err != nil {
				return nil, err
			}
		}
	}

	hub := NewWSHub(store)
	watcher.SetOnChange(hub.NotifySnapshotChange)
	limiter := auth.NewRateLimiter(5*time.Minute, 10, 30)
	cookieSecure := publicOrigin != nil

	siteURL := "http://" + cfg.Addr
	if publicOrigin != nil {
		siteURL = publicOrigin.String()
	}
	app := pubengine.New(pubengine.SiteConfig{
		Name:             "ProjEngine",
		Addr:             cfg.Addr,
		URL:              siteURL,
		CookieSecure:     cookieSecure,
		DatabasePath:     ":memory:",
		AdminPassword:    password,
		SessionSecret:    secret,
		AnalyticsEnabled: false,
	}, adminViews(templates), pubengine.WithIPExtractor(echo.ExtractIPDirect()), pubengine.WithCustomRoutes(func(a *pubengine.App) {
		mountAuth(a.Echo, templates, store, hub, limiter, cookieSecure)
		mount(a.Echo, watcher, cfg.Documents, templates, store, hub, publicOrigin, cfg.APITokens)
		mountAdmin(a.Echo, templates, watcher, cfg.Documents, store, hub)
		mountTeamAdmin(a.Echo, store, hub, watcher)
		mountTasks(a.Echo, watcher, cfg.Documents, store, hub)
		if a.Echo.Server != nil {
			a.Echo.Server.RegisterOnShutdown(hub.CloseAll)
		}
	}))
	// Register before PubEngine middleware, protecting redirects and all built-in routes too.
	var agent echo.HandlerFunc
	if cfg.APITokens {
		agent = agentAPI(watcher, cfg.Documents, store)
	}
	app.Echo.Pre(safety(cfg.Hosts, publicOrigin, agent))
	return app, nil
}

func mount(e *echo.Echo, w *workspace.Watcher, docs *workspace.Documents, t *template.Template, store *auth.Store, hub *WSHub, publicOrigin *url.URL, tokens bool) {
	if tokens {
		mountKeys(e, store)
	}
	render := func(name string, api bool) echo.HandlerFunc {
		return func(c echo.Context) error {
			perms, _, _, ok := authenticateRequest(c, store)
			if !ok {
				if api {
					return c.String(http.StatusUnauthorized, "Sign in required")
				}
				return c.Redirect(http.StatusFound, "/login/?next="+url.QueryEscape(c.Request().URL.RequestURI()))
			}
			if len(c.Request().URL.RawQuery) > 4096 {
				return c.String(414, "Query too long")
			}
			snapshot := w.Snapshot()
			pub := filterPublishStatus(docs.ViewStatus(c.Request().Context(), snapshot), perms)
			visible := filterSnapshot(snapshot, perms)
			waits := taskWaits(c.Request().Context(), store, visible.Tasks, perms.User.Username)
			d, err := loadDiscovery(c.Request().Context(), store, docs, visible, perms.User)
			if err != nil {
				return err
			}
			p := buildPage(visible, c.QueryParams(), perms, pub, waits, d)
			p.APITokens = tokens
			if p.View == "keys" {
				if !tokens {
					return c.NoContent(404)
				}
				keys, err := store.Tokens(c.Request().Context(), p.User.ID)
				if err != nil {
					return err
				}
				p.Keys = keys
			}
			p.DeviceScope = deviceScope(docs, p.User)

			if p.View == "activity" {
				if err := activity(c, w, store, &p, snapshot.PublishedCommit, false); err != nil {
					return err
				}
			}
			if p.View == "deliverables" || p.Detail != nil {
				p.shelf(c.Request().Context(), docs)
			}
			p.CSRF = pubengine.CsrfToken(c)
			var b bytes.Buffer
			if err := t.ExecuteTemplate(&b, name, p); err != nil {
				return err
			}
			return c.HTMLBlob(200, b.Bytes())
		}
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		e.Add(method, "/", render("page", false))
		e.Add(method, "/api/view/", render("workspace", true))
		e.Add(method, "/api/snapshot/", func(c echo.Context) error {
			perms, _, _, ok := authenticateRequest(c, store)
			if !ok {
				return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Sign in required"})
			}
			return c.JSON(200, filterSnapshot(w.Snapshot(), perms))
		})
		e.Add(method, "/healthz/", func(c echo.Context) error {
			if !w.Snapshot().Available {
				return c.JSON(503, map[string]string{"status": "source unavailable"})
			}
			return c.JSON(200, map[string]string{"status": "ok"})
		})
	}
	mountExport(e, w, store)
	e.GET("/api/templates/", func(c echo.Context) error {
		perms, _, _, ok := authenticateRequest(c, store)
		if !ok || !perms.CanCreateAnyTask() || docs == nil {
			return refuse(c, 403, "Task creation is disabled")
		}
		entries, err := docs.TaskTemplates(c.Request().Context())
		if err != nil {
			return refuse(c, 422, "Task templates unavailable")
		}
		return c.JSON(200, entries)
	})
	e.GET("/api/ws/", hub.Handle(publicOrigin, w))
	mountFollows(e, w, docs, store, hub)
	e.POST("/api/opened/", func(c echo.Context) error {
		perms, _, _, ok := authenticateRequest(c, store)
		if !ok {
			return c.NoContent(401)
		}
		id := c.FormValue("id")
		for _, task := range w.Snapshot().Tasks {
			if task.ID != id || !perms.CanViewProject(task.System) {
				continue
			}
			version := task.State + ":" + task.Revision
			if version != c.FormValue("version") {
				return c.NoContent(409)
			}
			changed, err := store.MarkOpened(c.Request().Context(), perms.User.ID, id, version)
			if err != nil {
				return c.NoContent(500)
			}
			if changed {
				follows, _ := store.Follows(c.Request().Context(), perms.User.ID, deviceScope(docs, perms.User))
				if len(follows) > 0 {
					hub.RevalidateUser(perms.User.ID)
				}
			}
			return c.JSON(200, map[string]bool{"ok": true})
		}
		return c.NoContent(404)
	})

	assetFS, _ := fs.Sub(files, "assets")
	for name, kind := range embeddedTypes {
		body, err := fs.ReadFile(assetFS, name)
		if err != nil {
			panic(err) // A listed asset must be present in the embedded release.
		}
		// Compression can vary by request. The tag identifies the original bytes.
		tag := fmt.Sprintf("W/\"%x\"", sha256.Sum256(body))
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			e.Add(method, "/public/"+name, func(c echo.Context) error {
				h := c.Response().Header()
				h.Set("ETag", tag)
				h.Set("Content-Type", kind)
				http.ServeContent(c.Response(), c.Request(), name, time.Time{}, bytes.NewReader(body))
				return nil
			})
		}
	}
}

// The framework serves talkdom.js itself with its own content tag.
var embeddedTypes = map[string]string{
	"style.css":      "text/css; charset=utf-8",
	"theme.js":       "text/javascript; charset=utf-8",
	"talkdom-ws.js":  "text/javascript; charset=utf-8",
	"app.js":         "text/javascript; charset=utf-8",
	"editor.js":      "text/javascript; charset=utf-8",
	"favicon.svg":    "image/svg+xml",
	"marks.svg":      "image/svg+xml",
	"icons.svg":      "image/svg+xml",
	"pixel.woff":     "font/woff",
	"coast.png":      "image/png",
	"coast-full.png": "image/png",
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

func safety(hosts []string, publicOrigin *url.URL, agent ...echo.HandlerFunc) echo.MiddlewareFunc {
	allowed := map[string]bool{}
	for _, h := range hosts {
		allowed[strings.ToLower(h)] = true
	}
	paths := map[string]bool{
		"/": true, "/login/": true, "/logout/": true,
		"/api/view/": true, "/api/templates/": true, "/api/snapshot/": true, "/api/ws/": true,
		"/api/tasks/": true, "/api/tasks/edit/": true, "/api/tasks/move/": true, "/api/publish/": true, "/api/opened/": true, "/api/follows/": true, "/api/activity.csv/": true,
		"/healthz/":          true,
		"/public/talkdom.js": true,
		"/admin/":            true, "/admin/raw/": true, "/admin/login/": true, "/admin/logout/": true,
		"/admin/save/": true, "/admin/preview/": true,
		"/admin/users/create/": true, "/admin/users/update/": true, "/admin/users/password/": true, "/admin/users/delete/": true,
		"/admin/teams/create/": true, "/admin/teams/delete/": true, "/admin/teams/member/": true, "/admin/teams/grant/": true,
	}
	for name := range embeddedTypes {
		paths["/public/"+name] = true
	}
	postOnly := map[string]bool{
		"/logout/": true, "/admin/login/": true, "/admin/logout/": true,
		"/admin/save/": true, "/admin/preview/": true,
		"/admin/users/create/": true, "/admin/users/update/": true, "/admin/users/password/": true, "/admin/users/delete/": true,
		"/admin/teams/create/": true, "/admin/teams/delete/": true, "/admin/teams/member/": true, "/admin/teams/grant/": true,
		"/api/tasks/edit/": true, "/api/tasks/move/": true, "/api/publish/": true, "/api/opened/": true, "/api/follows/": true, "/api/activity.csv/": true,
	}
	if len(agent) > 0 && agent[0] != nil {
		paths["/api/keys/"], postOnly["/api/keys/"] = true, true
		paths["/api/agent/"] = true
	}
	getAndPost := map[string]bool{
		"/login/": true, "/api/tasks/": true,
	}
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			path := c.Request().URL.Path
			// Keep Echo's Gzip middleware from wrapping WebSocket upgrade hijacking.
			if path == "/api/ws/" {
				c.Request().Header.Del("Accept-Encoding")
			}
			c.Response().Before(func() {
				h := c.Response().Header()
				if strings.HasPrefix(path, "/public/") && paths[path] && h.Get("ETag") != "" {
					// Only known, version-checked static files may be reused by this browser.
					h.Set("Cache-Control", "private, no-cache")
				} else {
					h.Set("Cache-Control", "no-store")
				}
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
			if !paths[path] {
				return c.String(404, "Not found")
			}
			if path == "/api/agent/" {
				if publicOrigin != nil && c.Request().Host != publicOrigin.Host {
					return c.NoContent(403)
				}
				return agent[0](c)
			}
			method := c.Request().Method
			isWrite := postOnly[path] || (getAndPost[path] && method == http.MethodPost)
			// Redirect all non-health routes to PublicOrigin when configured so Secure cookies work everywhere.
			if publicOrigin != nil && path != "/healthz/" && c.Request().Host != publicOrigin.Host {
				if !isWrite && (method == http.MethodGet || method == http.MethodHead) {
					return c.Redirect(http.StatusFound, publicOrigin.String()+c.Request().URL.RequestURI())
				}
				return c.String(403, "Use the configured public origin")
			}
			if method == http.MethodPost && (postOnly[path] || getAndPost[path]) {
				if !sameOriginRequest(c.Request(), publicOrigin) {
					return c.String(403, "Same-origin form submission required")
				}
			} else if method != http.MethodGet && method != http.MethodHead || postOnly[path] {
				if postOnly[path] {
					c.Response().Header().Set("Allow", "POST")
				} else if getAndPost[path] {
					c.Response().Header().Set("Allow", "GET, HEAD, POST")
				} else {
					c.Response().Header().Set("Allow", "GET, HEAD")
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

func deviceScope(docs *workspace.Documents, user auth.User) string {
	root := ""
	if docs != nil {
		root = docs.Workspace
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%s", root, user.ID, user.CreatedAt))))
}
