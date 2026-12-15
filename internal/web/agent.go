package web

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
	"github.com/labstack/echo/v4"
)

// Management always uses session authentication, origin checks and CSRF.
func mountKeys(e *echo.Echo, store *auth.Store) {
	e.POST("/api/keys/", func(c echo.Context) error {
		p, _, _, ok := authenticateRequest(c, store)
		if !ok {
			return refuse(c, 401, "Sign in required")
		}
		ctx := c.Request().Context()
		if c.FormValue("action") == "revoke" {
			id, err := strconv.ParseInt(c.FormValue("id"), 10, 64)
			if err != nil || store.Revoke(ctx, p.User.ID, id) != nil {
				return refuse(c, 404, "Token unavailable")
			}
			audit(c, store, auth.Event{Actor: p.User.Username, Action: "token-revoke", Detail: auth.Token{ID: id}.Actor()})
			return c.JSON(200, map[string]bool{"revoked": true})
		}
		if c.FormValue("action") != "create" {
			return refuse(c, 400, "Unknown action")
		}
		key, t, err := store.Mint(ctx, p, c.FormValue("project"), c.FormValue("create") == "on", c.FormValue("handoff") == "on")
		if err != nil {
			return refuse(c, 403, "Token exceeds current project access")
		}
		if audit(c, store, auth.Event{Actor: p.User.Username, Action: "token-create", Project: t.Project, Detail: t.Actor()}) != nil {
			_ = store.Revoke(ctx, p.User.ID, t.ID)
			return refuse(c, 500, "Token audit unavailable")
		}
		return c.JSON(201, map[string]any{"token": key, "id": t.ID})
	})
}

type agentInput struct {
	Action   string `json:"action"`
	Title    string `json:"title"`
	Area     string `json:"area"`
	Outcome  string `json:"outcome"`
	ID       string `json:"id"`
	State    string `json:"expected_state"`
	Revision string `json:"expected_revision"`
	Handoff  string `json:"handoff"`
}

// This single JSON endpoint runs after host and network validation, before
// session middleware. It never consumes ambient credentials or submits forms.
func agentAPI(w *workspace.Watcher, docs *workspace.Documents, store *auth.Store) echo.HandlerFunc {
	return func(c echo.Context) error {
		r := c.Request()
		if r.Method != "GET" && r.Method != "POST" {
			return refuse(c, 405, "Use GET or POST")
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("Origin") != "" || r.URL.RawQuery != "" || len(r.Header.Values("Authorization")) != 1 {
			return refuse(c, 400, "Use only bearer authentication without cookies, browser origin or query parameters")
		}
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		ctx := r.Context()
		p, t, err := store.LookupToken(ctx, key)
		if !ok || err != nil {
			return refuse(c, 401, "Valid bearer token required")
		}
		snapshot := filterSnapshot(w.Snapshot(), p)
		if r.Method == "GET" {
			return c.JSON(200, map[string]any{"tasks": snapshot.Tasks, "attention": taskWaits(ctx, store, snapshot.Tasks, p.User.Username), "available": snapshot.Available})
		}
		if docs == nil {
			return refuse(c, 403, "Task editing is disabled")
		}
		if strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]) != "application/json" {
			return refuse(c, 415, "Send a JSON object")
		}
		var in agentInput
		decoder := json.NewDecoder(http.MaxBytesReader(c.Response(), r.Body, 1<<20))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&in) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			return refuse(c, 400, "Invalid JSON or unsupported field")
		}
		for _, value := range []string{in.Outcome, in.Handoff} {
			for line := range strings.SplitSeq(value, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "## ") {
					return refuse(c, 400, "Use third-level headings inside task sections")
				}
			}
			if strings.Contains(value, "<!--") || strings.Contains(value, "-->") {
				return refuse(c, 400, "HTML comments are not supported in agent text")
			}
		}
		create := in.Action == "create"
		if !create && in.Action != "handoff" {
			return refuse(c, 400, "Use create or handoff")
		}
		if create && !t.Create || !create && !t.Handoff {
			return refuse(c, 403, "Token lacks this action or task edit permission")
		}
		live := func() (auth.Permissions, error) {
			fresh, token, err := store.LookupToken(ctx, key)
			if err != nil || token.ID != t.ID || (create && !token.Create) || (!create && !token.Handoff) {
				return auth.Permissions{}, workspace.ErrForbidden
			}
			return fresh, nil
		}
		publisher := docs.AutoPublisher(ctx, w.Published, t.Actor()+" for "+p.User.Username, p.User.Username+"@projengine.local", func(changes []workspace.PendingTaskChange) error {
			fresh, err := live()
			if err != nil || len(changes) != 1 || changes[0].IsCreate != create || changes[0].IsMove || (!create && changes[0].ID != in.ID) {
				return workspace.ErrPublishForbidden
			}
			return publishAuthorizer(fresh)(changes)
		})
		var rec workspace.TaskRecord
		status := 200
		if create {
			if in.ID != "" || in.Handoff != "" || in.State != "" || in.Revision != "" {
				return refuse(c, 400, "Unexpected creation fields")
			}
			status = 201
			rec, err = docs.CreateTask(workspace.TaskCreateInput{Title: in.Title, Area: in.Area, System: t.Project, Sections: map[string]string{"Outcome": in.Outcome}, Publish: publisher, ActorUsername: p.User.Username}, func(system string) error {
				fresh, err := live()
				if err != nil || !fresh.CanEditTasks(system) {
					return workspace.ErrForbidden
				}
				return nil
			})
		} else {
			if in.Title != "" || in.Area != "" || in.Outcome != "" || strings.TrimSpace(in.Handoff) == "" || in.State == "" || in.Revision == "" {
				return refuse(c, 400, "Supply a task, state, revision and handoff only")
			}
			if _, ok := workspace.IndexTasks(snapshot.Tasks)[in.ID]; !ok {
				return refuse(c, 404, "Task unavailable")
			}
			rec, err = docs.UpdateTask(workspace.TaskUpdateInput{ID: in.ID, ExpectedState: in.State, ExpectedRevision: in.Revision, Sections: map[string]string{"Handoff": in.Handoff}, ActorUsername: p.User.Username, Publish: publisher}, func(check workspace.TaskAuthCheck) error {
				fresh, err := live()
				if err != nil || check.IsMove || check.IsOwnerChange || !fresh.CanEditTasks(check.Stored.System) {
					return workspace.ErrForbidden
				}
				return taskAuthorizer(fresh)(check)
			})
		}
		if err != nil {
			return refuse(c, taskErrorStatus(err), err.Error())
		}
		event := auth.Event{Actor: t.Actor(), OnBehalfOf: p.User.Username, Action: in.Action, Project: t.Project, Task: rec.Task.ID, Detail: rec.State}
		audit(c, store, event)
		if rec.PublishedCommit != "" {
			event.Action = "publish"
			audit(c, store, event)
		}
		w.Refresh(ctx)
		return c.JSON(status, map[string]any{"id": rec.Task.ID, "revision": rec.Revision, "state": rec.State, "published": rec.PublishedCommit != "", "publishFailed": rec.PublishErr != nil})
	}
}
