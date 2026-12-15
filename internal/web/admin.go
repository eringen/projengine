package web

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/a-h/templ"
	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
	"github.com/eringen/pubengine"
	"github.com/eringen/pubengine/markdown"
	"github.com/labstack/echo/v4"
)

type DocumentGroup struct {
	Name      string
	Documents []workspace.Document
}

type AdminPage struct {
	Section                     string
	GuidanceCount, RecordsCount int
	Groups                      []DocumentGroup
	Page
	CSRF, ErrorMessage, Notice, Filter    string
	Authenticated, Enabled, PublishedView bool
	CanEditInstructions                   bool
	Documents                             []workspace.Document
	Document                              *workspace.Document
	Users                                 []auth.User
	Teams                                 []auth.Team
	KnownProjects                         []string
}

func adminBase() AdminPage {
	return AdminPage{Page: Page{View: "documents", AdminPage: true}, Enabled: true, Section: workspace.GuidanceSection}
}

func component(t *template.Template, name string, value any) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return t.ExecuteTemplate(w, name, value)
	})
}

func adminViews(t *template.Template) pubengine.ViewFuncs {
	return pubengine.ViewFuncs{AdminLogin: func(message, csrf, google string) templ.Component {
		return component(t, "login", LoginPage{CSRF: csrf, Next: "/admin/", ErrorMessage: message, Configured: true})
	}}
}

func taskSystemIndex(snap workspace.Snapshot) map[string]string {
	idx := map[string]string{}
	for _, t := range snap.Tasks {
		idx["tasks/"+t.State+"/"+t.ID+".md"] = t.System
	}
	return idx
}

func canViewDocument(doc workspace.Document, perms auth.Permissions, taskSystems map[string]string) bool {
	if perms.User.IsAdmin || perms.AllProjects {
		return true
	}
	if doc.Section == workspace.GuidanceSection {
		return true
	}
	if strings.HasPrefix(doc.Path, "tasks/") {
		if sys, ok := taskSystems[doc.Path]; ok {
			return perms.CanViewProject(sys)
		}
		// Task file may live in checkout while snapshot is published; check task ID fallback not leaking hidden systems.
		return false
	}
	// Non-task agent records (history/, systems/, handoffs/, etc.) require admin, wildcard view, or instruction-edit rights.
	return perms.CanEditInstructions()
}

func mountAdmin(e *echo.Echo, t *template.Template, watcher *workspace.Watcher, docs *workspace.Documents, store *auth.Store, hub *WSHub) {
	enabled := docs != nil
	published := watcher != nil && watcher.Published != nil

	load := func(c echo.Context, perms auth.Permissions) (AdminPage, int, error) {
		p := adminBase()
		p.Page.User = perms.User
		p.Page.DeviceScope = deviceScope(docs, perms.User)
		p.Page.Perms = perms
		p.PublishedView = published
		p.Enabled = enabled
		p.CSRF = pubengine.CsrfToken(c)
		p.Page.CSRF = p.CSRF
		p.Authenticated = true
		p.CanEditInstructions = enabled && perms.CanEditInstructions()
		p.Notice = c.QueryParam("notice")
		p.ErrorMessage = c.QueryParam("error")

		section := c.QueryParam("section")
		if section == "team" {
			if !perms.CanManageTeams() {
				return p, http.StatusForbidden, errors.New("Admin access required to manage teams and users")
			}
			p.Section = "team"
			p.Page.AdminSection = "team"
			users, err := store.ListUsers(c.Request().Context())
			if err != nil {
				return p, http.StatusInternalServerError, err
			}
			teams, err := store.ListTeams(c.Request().Context())
			if err != nil {
				return p, http.StatusInternalServerError, err
			}
			p.Users = users
			p.Teams = teams
			seen := map[string]bool{}
			for _, tk := range watcher.Snapshot().Tasks {
				if !seen[tk.System] {
					seen[tk.System] = true
					p.KnownProjects = append(p.KnownProjects, tk.System)
				}
			}
			if enabled {
				if list, err := docs.List(c.Request().Context()); err == nil {
					populateDocuments(&p, list, perms, taskSystemIndex(watcher.Snapshot()))
				}
			}
			return p, http.StatusOK, nil
		}

		if !enabled {
			return p, http.StatusOK, nil
		}
		list, err := docs.List(c.Request().Context())
		if err != nil {
			return p, http.StatusNotFound, err
		}
		taskSys := taskSystemIndex(watcher.Snapshot())
		// Supplement taskSystemIndex with checkout task files when in published mode so newly created local tasks resolve cleanly.
		if published {
			if localSnap, err := workspace.Read(docs.Workspace); err == nil {
				for _, tk := range localSnap.Tasks {
					taskSys["tasks/"+tk.State+"/"+tk.ID+".md"] = tk.System
				}
			}
		}

		p.Filter = c.QueryParam("q")
		if section == workspace.RecordsSection {
			p.Section = workspace.RecordsSection
		}
		if name := c.QueryParam("file"); name != "" {
			doc, err := docs.Read(c.Request().Context(), name)
			if err != nil {
				populateDocuments(&p, list, perms, taskSys)
				p.Page.AdminSection = p.Section
				return p, http.StatusNotFound, err
			}
			if !canViewDocument(doc, perms, taskSys) {
				populateDocuments(&p, list, perms, taskSys)
				p.Page.AdminSection = p.Section
				if strings.HasPrefix(doc.Path, "tasks/") {
					return p, http.StatusNotFound, errors.New("Document not found")
				}
				return p, http.StatusForbidden, errors.New("You do not have permission to view this document")
			}
			// Only users with instruction-edit rights see the editable form.
			if doc.Editable && !perms.CanEditInstructions() {
				doc.Editable = false
			}
			p.Document = &doc
			p.Section = doc.Section
		}
		populateDocuments(&p, list, perms, taskSys)
		p.Page.AdminSection = p.Section
		if c.QueryParam("saved") == "1" && p.Notice == "" {
			p.Notice = "Saved to Workspace. A backup of the previous version was retained."
		}
		return p, http.StatusOK, nil
	}

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		e.Add(method, "/admin/", func(c echo.Context) error {
			perms, _, _, ok := authenticateRequest(c, store)
			if !ok {
				return c.Redirect(http.StatusFound, "/login/?next="+url.QueryEscape(c.Request().URL.RequestURI()))
			}
			p, status, err := load(c, perms)
			if err != nil {
				p.ErrorMessage = err.Error()
				return pubengine.RenderStatus(c, status, component(t, "admin", p))
			}
			return pubengine.Render(c, component(t, "admin", p))
		})
		e.Add(method, "/admin/raw/", func(c echo.Context) error {
			perms, _, _, ok := authenticateRequest(c, store)
			if !ok {
				if wantsJSON(c) {
					return refuse(c, http.StatusUnauthorized, "Sign in to view Markdown")
				}
				return c.String(http.StatusUnauthorized, "Sign in to view Markdown")
			}
			if !enabled {
				if wantsJSON(c) {
					return refuse(c, http.StatusNotFound, "Markdown documents unavailable")
				}
				return c.String(http.StatusNotFound, "Markdown documents unavailable")
			}
			file := c.QueryParam("file")
			doc, err := docs.Read(c.Request().Context(), file)
			if err != nil {
				if wantsJSON(c) {
					return refuse(c, http.StatusNotFound, "Markdown file unavailable")
				}
				return c.String(http.StatusNotFound, "Markdown file unavailable")
			}
			taskSys := taskSystemIndex(watcher.Snapshot())
			if published {
				if localSnap, err := workspace.Read(docs.Workspace); err == nil {
					for _, tk := range localSnap.Tasks {
						taskSys["tasks/"+tk.State+"/"+tk.ID+".md"] = tk.System
					}
				}
			}
			if !canViewDocument(doc, perms, taskSys) {
				if strings.HasPrefix(doc.Path, "tasks/") {
					if wantsJSON(c) {
						return refuse(c, http.StatusNotFound, "Markdown file unavailable")
					}
					return c.String(http.StatusNotFound, "Markdown file unavailable")
				}
				if wantsJSON(c) {
					return refuse(c, http.StatusForbidden, "You do not have permission to view this file")
				}
				return c.String(http.StatusForbidden, "You do not have permission to view this file")
			}
			c.Response().Header().Set("Content-Type", "text/plain; charset=utf-8")
			return c.String(http.StatusOK, doc.Content)
		})
	}

	e.POST("/admin/preview/", func(c echo.Context) error {
		perms, _, _, ok := authenticateRequest(c, store)
		if !ok {
			if wantsJSON(c) {
				return refuse(c, http.StatusUnauthorized, "Your session expired. Sign in again in another tab; your draft is kept.")
			}
			return c.String(http.StatusUnauthorized, "Your session expired. Sign in again in another tab; your draft is kept.")
		}
		if !enabled || !perms.CanEditInstructions() {
			if wantsJSON(c) {
				return refuse(c, http.StatusForbidden, "You do not have permission to edit instructions.")
			}
			return c.String(http.StatusForbidden, "You do not have permission to edit instructions.")
		}
		content := c.FormValue("content")
		if len(content) > 1<<20 {
			if wantsJSON(c) {
				return refuse(c, http.StatusRequestEntityTooLarge, "Markdown exceeds 1 MiB")
			}
			return c.String(http.StatusRequestEntityTooLarge, "Markdown exceeds 1 MiB")
		}
		var b bytes.Buffer
		if err := markdown.Markdown(content).Render(c.Request().Context(), &b); err != nil {
			return err
		}
		return c.HTMLBlob(http.StatusOK, b.Bytes())
	})

	e.POST("/admin/save/", func(c echo.Context) error {
		jsonMode := wantsJSON(c)
		perms, _, _, ok := authenticateRequest(c, store)
		fail := func(status int, message string) error {
			if jsonMode {
				return refuse(c, status, message)
			}
			p := adminBase()
			p.Authenticated = ok
			p.Page.User = perms.User
			p.Page.DeviceScope = deviceScope(docs, perms.User)
			p.Page.Perms = perms
			p.CSRF = pubengine.CsrfToken(c)
			p.Page.CSRF = p.CSRF
			p.CanEditInstructions = enabled && ok && perms.CanEditInstructions()
			p.ErrorMessage = message
			if docs != nil {
				doc := docs.Describe(c.FormValue("file"))
				doc.Content = c.FormValue("content")
				doc.Revision = c.FormValue("revision")
				if (!doc.Editable || !perms.CanEditInstructions()) && ok {
					doc.Editable = false
					if current, err := docs.Read(c.Request().Context(), doc.Path); err == nil {
						doc = current
						doc.Editable = false
					}
				}
				p.Document = &doc
				p.Section = doc.Section
				if ok {
					if list, err := docs.List(c.Request().Context()); err == nil {
						populateDocuments(&p, list, perms, taskSystemIndex(watcher.Snapshot()))
					}
				}
			}
			return pubengine.RenderStatus(c, status, component(t, "admin", p))
		}
		if !ok {
			return fail(http.StatusUnauthorized, "Your session expired. Sign in again in another tab, then save your draft.")
		}
		if !enabled || !perms.CanEditInstructions() {
			return fail(http.StatusForbidden, "You do not have permission to edit instructions.")
		}
		if err := c.Request().ParseForm(); err != nil {
			return fail(http.StatusBadRequest, "Invalid form")
		}
		doc, err := docs.Save(c.Request().Context(), c.FormValue("file"), c.FormValue("revision"), c.FormValue("content"))
		if err != nil {
			status := http.StatusUnprocessableEntity
			switch {
			case errors.Is(err, workspace.ErrReadOnly):
				status = http.StatusForbidden
			case errors.Is(err, workspace.ErrConflict):
				status = http.StatusConflict
			case errors.Is(err, workspace.ErrBusy):
				status = http.StatusLocked
			case errors.Is(err, workspace.ErrDocument):
				status = http.StatusNotFound
			}
			return fail(status, err.Error())
		}
		audit(c, store, auth.Event{Actor: perms.User.Username, Action: "instructions", Detail: doc.Path})
		_ = hub // Guidance edits do not alter tasks; notify no task-only viewers unnecessarily.
		if jsonMode {
			return c.JSON(http.StatusOK, map[string]string{"revision": doc.Revision, "message": "Saved to Workspace. Previous version backed up."})
		}
		p := adminBase()
		p.Authenticated = true
		p.Page.User = perms.User
		p.Page.DeviceScope = deviceScope(docs, perms.User)
		p.Page.Perms = perms
		p.CSRF = pubengine.CsrfToken(c)
		p.Page.CSRF = p.CSRF
		p.CanEditInstructions = true
		p.Document = &doc
		p.Notice = "Saved to Workspace. Previous version backed up."
		if list, err := docs.List(c.Request().Context()); err == nil {
			populateDocuments(&p, list, perms, taskSystemIndex(watcher.Snapshot()))
		}
		p.Page.AdminSection = p.Section
		return pubengine.Render(c, component(t, "admin", p))
	})
}

func populateDocuments(p *AdminPage, list []workspace.Document, perms auth.Permissions, taskSys map[string]string) {
	p.Documents = nil
	p.Groups = nil
	p.GuidanceCount = 0
	p.RecordsCount = 0
	groups := map[string]int{}
	for _, doc := range list {
		if !canViewDocument(doc, perms, taskSys) {
			continue
		}
		if doc.Section == workspace.GuidanceSection {
			p.GuidanceCount++
		} else {
			p.RecordsCount++
		}
		if doc.Section != p.Section {
			continue
		}
		search := strings.ToLower(doc.Path + " " + doc.Title + " " + doc.Summary + " " + path.Base(doc.Path))
		if p.Filter != "" && !strings.Contains(search, strings.ToLower(p.Filter)) {
			continue
		}
		p.Documents = append(p.Documents, doc)
		i, ok := groups[doc.Group]
		if !ok {
			i = len(p.Groups)
			groups[doc.Group] = i
			p.Groups = append(p.Groups, DocumentGroup{Name: doc.Group})
		}
		p.Groups[i].Documents = append(p.Groups[i].Documents, doc)
	}
}
