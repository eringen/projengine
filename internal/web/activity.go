package web

import (
	"cmp"
	"encoding/csv"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
	"github.com/labstack/echo/v4"
)

type Activity struct {
	Events                   []auth.Event
	Bars                     []Bar
	Warning                  string
	Days, Height, Prev, Next int
	Start, End               string
}

type Bar struct {
	Lane, Title, ID string
	X, Y, Width     int
}

func activity(c echo.Context, w *workspace.Watcher, store *auth.Store, p *Page, revision string, export bool) error {
	ctx := c.Request().Context()
	a := Activity{Days: 7}
	if p.Options.Get("days") == "30" {
		a.Days = 30
	}
	changes, err := w.History(ctx, revision, p.Perms.CanViewProject)
	if err != nil {
		a.Warning = "Git history is unavailable or exceeds the read limit."
	}
	if p.Options.Get("tab") == "timeline" && !export {
		a.timeline(changes, p, time.Now().UTC())
		p.Activity = a
		return nil
	}
	events, err := store.Events(ctx, p.Perms)
	if err != nil {
		return err
	}
	for _, ch := range changes {
		action := "git-edit"
		detail := ch.After
		switch {
		case ch.Before == "":
			action = "git-create"
		case ch.After == "":
			action = "git-remove"
			detail = ch.Before
		case ch.Before != ch.After:
			action = "git-move"
			detail = ch.Before + " → " + ch.After
		case ch.Owner != ch.PreviousOwner:
			action = "handoff"
			detail = ch.PreviousOwner + " → " + ch.Owner
		}
		actor := "Git"
		if p.Perms.User.IsAdmin || p.Perms.AllProjects {
			actor = ch.Author
			detail += " · " + ch.Hash[:10]
		}
		events = append(events, auth.Event{At: ch.At, Actor: actor, Action: action, Task: ch.ID, Project: ch.Project, Detail: detail})
	}
	for _, e := range events {
		day := e.At.Format(time.DateOnly)
		v := p.Options
		if !p.MatchesProject(e.Project) || v.Get("action") != "" && e.Action != v.Get("action") ||
			day < v.Get("from") || v.Get("to") != "" && day > v.Get("to") ||
			!strings.Contains(strings.ToLower(e.Actor+" "+e.OnBehalfOf), strings.ToLower(v.Get("actor"))) {
			continue
		}
		a.Events = append(a.Events, e)
	}
	slices.SortStableFunc(a.Events, func(x, y auth.Event) int { return y.At.Compare(x.At) })
	if !export {
		n, _ := strconv.Atoi(p.Options.Get("page"))
		if n < 1 || n > 1+max(0, len(a.Events)-1)/40 {
			n = 1
		}
		start := (n - 1) * 40
		end := min(start+40, len(a.Events))
		if start > 0 {
			a.Prev = n - 1
		}
		if end < len(a.Events) {
			a.Next = n + 1
		}
		a.Events = a.Events[start:end]
	}
	p.Activity = a
	return nil
}

// Each active claim gets a row in its owner's or project's lane. Derive
// intervals from stage and owner transitions rather than counting work hours.
func (a *Activity) timeline(changes []workspace.TaskChange, p *Page, now time.Time) {
	window := time.Duration(a.Days) * 24 * time.Hour
	start := now.Add(-window)
	a.Start, a.End = start.Format(time.DateOnly), now.Format(time.DateOnly)
	type claim struct {
		at    time.Time
		owner string
	}
	claims := map[string]claim{}
	current := workspace.IndexTasks(p.Snapshot.Tasks)
	draw := func(project, id string, s claim, until time.Time) {
		if s.at.Before(start) {
			s.at = start
		}
		if until.After(now) {
			until = now
		}
		if until.Before(s.at) {
			return
		}
		lane := p.OwnerFor(s.owner).Label
		if p.Options.Get("lane") == "project" {
			lane = p.ProjectFor(project).Label
		}
		x := int(800 * s.at.Sub(start) / window)
		width := max(3, int(800*until.Sub(s.at)/window))
		title := fmt.Sprintf("%s · %s · %s — %s UTC", id, s.owner, s.at.Format("Jan 02 15:04"), until.Format("Jan 02 15:04"))
		a.Bars = append(a.Bars, Bar{Lane: lane, Title: title, ID: id, X: 160 + x, Width: width})
	}
	for i := len(changes) - 1; i >= 0; i-- {
		ch := changes[i]
		if !p.MatchesProject(ch.Project) {
			continue
		}
		key := ch.Project + "/" + ch.ID
		previous, ok := claims[key]
		if ok && ch.After == "active" && ch.Before == "active" && previous.owner == ch.Owner {
			continue
		}
		if ok && ch.Before == "active" {
			draw(ch.Project, ch.ID, previous, ch.At)
		}
		delete(claims, key)
		if ch.After == "active" {
			claims[key] = claim{ch.At, ch.Owner}
		}
	}
	for key, s := range claims {
		project, id, _ := strings.Cut(key, "/")
		t := current[id]
		if t.State == "active" && t.System == project && t.Owner == s.owner {
			draw(project, id, s, now)
		}
	}
	slices.SortFunc(a.Bars, func(x, y Bar) int {
		return cmp.Or(cmp.Compare(x.Lane, y.Lane), cmp.Compare(x.X, y.X), cmp.Compare(x.ID, y.ID))
	})
	for i := range a.Bars {
		a.Bars[i].Y = 22 + i*30
	}
	a.Height = len(a.Bars)*30 + 8
}

func safeCell(s string) string {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(s, "\t") || strings.HasPrefix(s, "\r") || strings.HasPrefix(s, "\n") || (trimmed != "" && strings.ContainsAny(trimmed[:1], "=+-@")) {
		return "'" + s
	}
	return s
}

func mountExport(e *echo.Echo, w *workspace.Watcher, store *auth.Store) {
	e.POST("/api/activity.csv/", func(c echo.Context) error {
		perms, _, _, ok := authenticateRequest(c, store)
		if !ok {
			return refuse(c, 401, "Sign in required")
		}
		v := c.QueryParams()
		snapshot := w.Snapshot()
		p := Page{Options: viewOptions(v), System: v.Get("project"), Collection: v.Get("collection"), Perms: perms, Snapshot: filterSnapshot(snapshot, perms)}
		if err := activity(c, w, store, &p, snapshot.PublishedCommit, true); err != nil {
			return refuse(c, 500, "Activity unavailable")
		}
		if err := audit(c, store, auth.Event{Actor: perms.User.Username, Action: "export", Detail: "Activity CSV"}); err != nil {
			return refuse(c, 500, "Export audit unavailable")
		}
		c.Response().Header().Set("Content-Disposition", "attachment; filename=activity.csv")
		c.Response().Header().Set("Content-Type", "text/csv; charset=utf-8")
		writer := csv.NewWriter(c.Response())
		if err := writer.Write(strings.Fields("utc actor on_behalf_of action project task detail")); err != nil {
			return err
		}
		for _, event := range p.Activity.Events {
			fields := []string{event.At.Format(time.RFC3339), event.Actor, event.OnBehalfOf, event.Action, event.Project, event.Task, event.Detail}
			for i, s := range fields {
				fields[i] = safeCell(s)
			}
			if err := writer.Write(fields); err != nil {
				return err
			}
		}
		writer.Flush()
		return writer.Error()
	})
}

func (p Page) ExportURL() string {
	q := url.Values{}
	for _, k := range []string{"action", "actor", "from", "to"} {
		if s := p.Options.Get(k); s != "" {
			q.Set(k, s)
		}
	}
	if p.Collection != "" {
		q.Set("collection", p.Collection)
	}
	if p.System != "" {
		q.Set("project", p.System)
	}
	return "/api/activity.csv/?" + q.Encode()
}
