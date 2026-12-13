package web

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"io"
	"net/http"
	"strings"

	"github.com/a-h/templ"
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
	Documents                             []workspace.Document
	Document                              *workspace.Document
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
func adminViews(t *template.Template, enabled bool) pubengine.ViewFuncs {
	return pubengine.ViewFuncs{AdminLogin: func(message, csrf, google string) templ.Component {
		p := adminBase()
		p.Enabled = enabled
		p.ErrorMessage = message
		p.CSRF = csrf
		return component(t, "admin", p)
	}}
}
func mountAdmin(e *echo.Echo, t *template.Template, docs *workspace.Documents, published bool) {
	enabled := docs != nil
	load := func(c echo.Context) (AdminPage, error) {
		p := adminBase()
		p.PublishedView = published
		p.Enabled = enabled
		p.CSRF = pubengine.CsrfToken(c)
		p.Authenticated = enabled && pubengine.IsAdmin(c)
		if !p.Authenticated {
			return p, nil
		}
		list, err := docs.List(c.Request().Context())
		if err != nil {
			return p, err
		}
		p.Filter = c.QueryParam("q")
		if c.QueryParam("section") == workspace.RecordsSection {
			p.Section = workspace.RecordsSection
		}
		if name := c.QueryParam("file"); name != "" {
			doc, err := docs.Read(c.Request().Context(), name)
			if err != nil {
				populateDocuments(&p, list)
				return p, err
			}
			p.Document = &doc
			p.Section = doc.Section
		}
		populateDocuments(&p, list)
		if c.QueryParam("saved") == "1" {
			p.Notice = "Saved to Workspace. A backup of the previous version was retained."
		}
		return p, nil
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		e.Add(method, "/admin/", func(c echo.Context) error {
			p, err := load(c)
			if err != nil {
				p.ErrorMessage = err.Error()
				return pubengine.RenderStatus(c, 404, component(t, "admin", p))
			}
			return pubengine.Render(c, component(t, "admin", p))
		})
		e.Add(method, "/admin/raw/", func(c echo.Context) error {
			if !enabled || !pubengine.IsAdmin(c) {
				return c.String(401, "Sign in to view Markdown")
			}
			doc, err := docs.Read(c.Request().Context(), c.QueryParam("file"))
			if err != nil {
				return c.String(404, "Markdown file unavailable")
			}
			c.Response().Header().Set("Content-Type", "text/plain; charset=utf-8")
			return c.String(200, doc.Content)
		})
	}
	e.POST("/admin/preview/", func(c echo.Context) error {
		if !enabled || !pubengine.IsAdmin(c) {
			return c.String(401, "Your admin session expired. Sign in again in another tab; your draft is kept.")
		}
		content := c.FormValue("content")
		if len(content) > 1<<20 {
			return c.String(413, "Markdown exceeds 1 MiB")
		}
		var b bytes.Buffer
		if err := markdown.Markdown(content).Render(c.Request().Context(), &b); err != nil {
			return err
		}
		return c.HTMLBlob(200, b.Bytes())
	})
	e.POST("/admin/save/", func(c echo.Context) error {
		wantsJSON := strings.Contains(c.Request().Header.Get("Accept"), "application/json")
		fail := func(status int, message string) error {
			if wantsJSON {
				return c.JSON(status, map[string]string{"error": message})
			}
			p := adminBase()
			p.Authenticated = enabled && pubengine.IsAdmin(c)
			p.CSRF = pubengine.CsrfToken(c)
			p.ErrorMessage = message
			doc := docs.Describe(c.FormValue("file"))
			doc.Content = c.FormValue("content")
			doc.Revision = c.FormValue("revision")
			if !doc.Editable && p.Authenticated {
				if current, err := docs.Read(c.Request().Context(), doc.Path); err == nil {
					doc = current
				}
			}
			p.Document = &doc
			p.Section = doc.Section
			if p.Authenticated {
				if list, err := docs.List(c.Request().Context()); err == nil {
					populateDocuments(&p, list)
				}
			}
			return pubengine.RenderStatus(c, status, component(t, "admin", p))
		}
		if !enabled || !pubengine.IsAdmin(c) {
			return fail(401, "Your session expired. Sign in again in another tab, then save your draft.")
		}
		if err := c.Request().ParseForm(); err != nil {
			return fail(400, "Invalid form")
		}
		doc, err := docs.Save(c.Request().Context(), c.FormValue("file"), c.FormValue("revision"), c.FormValue("content"))
		if err != nil {
			status := 422
			switch {
			case errors.Is(err, workspace.ErrReadOnly):
				status = 403
			case errors.Is(err, workspace.ErrConflict):
				status = 409
			case errors.Is(err, workspace.ErrBusy):
				status = 423
			case errors.Is(err, workspace.ErrDocument):
				status = 404
			}
			return fail(status, err.Error())
		}
		if wantsJSON {
			return c.JSON(200, map[string]string{"revision": doc.Revision, "message": "Saved to Workspace. Previous version backed up."})
		}
		p := adminBase()
		p.Authenticated = true
		p.CSRF = pubengine.CsrfToken(c)
		p.Document = &doc
		p.Notice = "Saved to Workspace. Previous version backed up."
		if list, err := docs.List(c.Request().Context()); err == nil {
			populateDocuments(&p, list)
		}
		return pubengine.Render(c, component(t, "admin", p))
	})
}

func populateDocuments(p *AdminPage, list []workspace.Document) {
	p.Documents = nil
	p.Groups = nil
	p.GuidanceCount = 0
	p.RecordsCount = 0
	groups := map[string]int{}
	for _, doc := range list {
		if doc.Editable {
			p.GuidanceCount++
		} else {
			p.RecordsCount++
		}
		if doc.Section != p.Section {
			continue
		}
		search := strings.ToLower(doc.Path + " " + doc.Title + " " + doc.Summary)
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
