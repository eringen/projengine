package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
	"github.com/labstack/echo/v4"
)

// Subjects decorate visible records. Only the raw System and Owner are ever
// passed to task mutations, authorization, and concurrency checks.
type Subject struct {
	Key, Label, Param, Value string
	Following                bool
}

func (s Subject) URL() string {
	return "/?" + url.Values{"view": {"board"}, s.Param: {s.Value}}.Encode()
}
func (s Subject) Kind() string {
	if s.Param == "project" || s.Param == "collection" {
		return "Project"
	}
	return "Assignee"
}

type discovery struct {
	systems, owners map[string]Subject
	subjects        map[string]Subject
	opened          map[string]string
	candidates      []auth.User
}

func discover(snapshot workspace.Snapshot, accounts []auth.User, follows map[string]bool) discovery {
	d := discovery{systems: map[string]Subject{}, owners: map[string]Subject{}, subjects: map[string]Subject{}}
	users := map[string]auth.User{}
	for _, u := range accounts {
		users[u.Username] = u
	}
	dir := snapshot.Directory
	labels := map[string]string{}
	add := func(dest map[string]Subject, raw string, s Subject) {
		s.Following = follows[s.Key]
		dest[raw] = s
		d.subjects[s.Key] = s
		key := s.Kind() + ":" + strings.ToLower(s.Label)
		if prev, ok := labels[key]; ok && prev != s.Key {
			labels[key] = ""
		} else {
			labels[key] = s.Key
		}
	}
	for _, t := range snapshot.Tasks {
		if _, ok := d.systems[t.System]; !ok {
			s := Subject{Key: "project:" + t.System, Label: t.System, Param: "project", Value: t.System}
			if dir != nil {
				if g := dir.Systems[t.System]; g != nil {
					s = Subject{Key: "collection:" + g.ID, Label: g.Name, Param: "collection", Value: g.ID}
				}
			}
			add(d.systems, t.System, s)
		}
		if _, ok := d.owners[t.Owner]; !ok && t.Owner != "" {
			s := Subject{Key: "owner:" + t.Owner, Label: t.Owner, Param: "owner", Value: t.Owner}
			if u, ok := users[t.Owner]; ok {
				s.Key = "user:" + strconv.FormatInt(u.ID, 10)
				if u.DisplayName != "" {
					s.Label = u.DisplayName
				}
			} else if a := dir.ResolveOwner(t.Owner); a != nil {
				s = Subject{Key: "assignee:" + a.ID, Label: a.Name, Param: "assignee", Value: a.ID}
			}
			add(d.owners, t.Owner, s)
		}
	}
	// Two people or projects can have identical display names.
	for _, m := range []map[string]Subject{d.systems, d.owners} {
		for raw, s := range m {
			if labels[s.Kind()+":"+strings.ToLower(s.Label)] == "" {
				s.Label += " (" + s.Value + ")"
				m[raw], d.subjects[s.Key] = s, s
			}
		}
	}
	return d
}

func loadDiscovery(ctx context.Context, store *auth.Store, docs *workspace.Documents, visible workspace.Snapshot, user auth.User) (discovery, error) {
	users, err := store.ListUsers(ctx)
	if err != nil {
		return discovery{}, err
	}
	follows, err := store.Follows(ctx, user.ID, deviceScope(docs, user))
	if err != nil {
		return discovery{}, err
	}
	d := discover(visible, users, follows)
	d.opened, err = store.Opened(ctx, user.ID)
	if user.IsAdmin {
		d.candidates = users
	}
	return d, err
}

func mountFollows(e *echo.Echo, w *workspace.Watcher, docs *workspace.Documents, store *auth.Store, hub *WSHub) {
	e.POST("/api/follows/", func(c echo.Context) error {
		perms, _, _, ok := authenticateRequest(c, store)
		if !ok {
			return c.NoContent(401)
		}
		ctx := c.Request().Context()
		key, value := c.FormValue("subject"), c.FormValue("follow")
		if value != "1" && value != "0" {
			return c.NoContent(400)
		}
		d, err := loadDiscovery(ctx, store, docs, filterSnapshot(w.Snapshot(), perms), perms.User)
		if err != nil {
			return err
		}
		if _, ok := d.subjects[key]; !ok {
			return c.NoContent(404)
		}
		if err := store.SetFollow(ctx, perms.User.ID, deviceScope(docs, perms.User), key, value == "1"); err != nil {
			return err
		}
		hub.RevalidateUser(perms.User.ID)
		return c.JSON(200, map[string]bool{"following": value == "1"})
	})
}

func (p Page) ProjectFor(raw string) Subject {
	if s, ok := p.directory.systems[raw]; ok {
		return s
	}
	return Subject{Label: raw, Param: "project", Value: raw}
}
func (p Page) OwnerFor(raw string) Subject {
	if s, ok := p.directory.owners[raw]; ok {
		return s
	}
	return Subject{Label: raw, Param: "owner", Value: raw}
}
func (p Page) SelectedProject() Subject {
	if p.Collection != "" {
		return p.directory.subjects["collection:"+p.Collection]
	}
	return p.ProjectFor(p.System)
}
func (p Page) SelectedOwner() Subject {
	if p.Assignee != "" {
		return p.directory.subjects["assignee:"+p.Assignee]
	}
	return p.OwnerFor(p.Owner)
}
func (p Page) MatchesProject(system string) bool {
	if p.Collection != "" {
		dir := p.Snapshot.Directory
		return dir != nil && dir.Systems[system] != nil && dir.Systems[system].ID == p.Collection
	}
	return p.System == "" || p.System == system
}
func (p Page) MatchingFollow(t workspace.Task) string {
	project, owner := p.ProjectFor(t.System), p.OwnerFor(t.Owner)
	if project.Following && owner.Following {
		return "Project + assignee"
	}
	if project.Following {
		return "Project"
	}
	if owner.Following {
		return "Assignee"
	}
	return ""
}
func (p Page) FollowCount() int {
	n := 0
	for _, s := range p.directory.subjects {
		if s.Following {
			n++
		}
	}
	return n
}
func (p Page) EditorChoices() string {
	type choice struct {
		ID, Label, Group string
		Aliases          []string
		Default          bool
	}
	data := struct {
		Projects []choice
		Users    []choice
		Actor    string
	}{Actor: p.User.Username}
	for _, id := range p.EditableProjects {
		c := choice{ID: id, Label: id}
		if dir := p.Snapshot.Directory; dir != nil {
			if g := dir.Systems[id]; g != nil {
				c.Label, c.Group, c.Default = g.Name, g.ID, g.Default == id
				// Aliases and repository hints can mention sibling systems.
				if p.User.IsAdmin || p.Perms.AllProjects {
					c.Aliases = g.Aliases
				}
			}
		}
		data.Projects = append(data.Projects, c)
	}
	for _, u := range p.directory.candidates {
		if !u.Disabled {
			data.Users = append(data.Users, choice{ID: u.Username, Label: u.DisplayName})
		}
	}
	b, _ := json.Marshal(data)
	return string(b)
}

func (p Page) matchesNames(t workspace.Task, query string) bool {
	if matchesSearch(t, query) {
		return true
	}
	if strings.Contains(strings.ToLower(p.ProjectFor(t.System).Label+" "+p.OwnerFor(t.Owner).Label), query) {
		return true
	}
	if d := p.Snapshot.Directory; d != nil && (p.User.IsAdmin || p.Perms.AllProjects) {
		if g := d.Systems[t.System]; g != nil {
			for _, s := range g.Aliases {
				if strings.Contains(strings.ToLower(s), query) {
					return true
				}
			}
		}
	}
	return false
}

func (p Page) Subjects() []Subject {
	list := make([]Subject, 0, len(p.directory.subjects))
	for _, s := range p.Projects {
		list = append(list, s.Subject)
	}
	for _, s := range p.Owners {
		list = append(list, s.Subject)
	}
	return list
}
func (p Page) SelectedSubjects() []Subject {
	var list []Subject
	for _, s := range []Subject{p.SelectedProject(), p.SelectedOwner()} {
		if s.Key != "" {
			list = append(list, s)
		}
	}
	return list
}
func (p Page) Selected(s Subject) bool {
	switch s.Param {
	case "project":
		return p.System == s.Value && p.Collection == ""
	case "collection":
		return p.Collection == s.Value
	case "assignee":
		return p.Assignee == s.Value
	}
	return p.Owner == s.Value && p.Assignee == ""
}

// Project lookup only considers writable systems. Exact system names remain
// authoritative even when a project label is shared across multiple systems.
func normalized(value string) string {
	return strings.ToLower(strings.NewReplacer(" ", "", "-", "", "_", "").Replace(strings.TrimSpace(value)))
}
func resolveSystem(s workspace.Snapshot, perms auth.Permissions, value string, create bool) (string, error) {
	value = strings.TrimSpace(value)
	known := map[string]bool{}
	for _, t := range s.Tasks {
		if perms.CanEditTasks(t.System) {
			known[t.System] = true
		}
	}
	for id, g := range perms.Projects {
		if id != "*" && g.CanEditTasks {
			known[id] = true
		}
	}
	if s.Directory != nil {
		for id := range s.Directory.Systems {
			if perms.CanEditTasks(id) {
				known[id] = true
			}
		}
	}
	if known[value] {
		return value, nil
	}
	match := normalized(value)
	choices := map[string]bool{}
	for id := range known {
		if normalized(id) == match {
			choices[id] = true
		}
	}
	if s.Directory != nil {
		for _, g := range s.Directory.Projects {
			hit := normalized(g.Name) == match || normalized(g.ID) == match
			if perms.AllProjects || perms.User.IsAdmin {
				for _, alias := range g.Aliases {
					hit = hit || normalized(alias) == match
				}
			}
			if !hit {
				continue
			}
			if known[g.Default] {
				choices[g.Default] = true
				continue
			}
			for _, id := range g.Systems {
				if known[id] {
					choices[id] = true
				}
			}
		}
	}
	if len(choices) > 1 {
		return "", errors.New("Several systems match. Choose an exact system ID.")
	}
	for id := range choices {
		return id, nil
	}
	if s.Directory != nil && !create && (perms.User.IsAdmin || perms.AllEditTasks) {
		return "", errors.New("Choose an existing project or confirm a new project ID.")
	}
	return value, nil // Explicit IDs still go through the normal write authorizer.
}

// DirectoryJSON is used only to draft a reviewed file in the administrator's
// browser. It never grants a web endpoint write access to workspace policy.
func (p Page) DirectoryJSON() string {
	if !p.User.IsAdmin {
		return ""
	}
	if p.Snapshot.Directory == nil {
		for _, warning := range p.Snapshot.Warnings {
			if strings.Contains(warning, "projengine.json") {
				return ""
			}
		}
		return `{"version":1}`
	}
	data, _ := json.Marshal(p.Snapshot.Directory)
	return string(data)
}
