package web

import (
	"cmp"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/eringen/projengine/internal/workspace"
)

type ListGroup struct {
	Name string
	Rows []ListRow
}
type ListRow struct {
	workspace.Task
	Depth  int
	Branch bool
}

func viewOptions(q url.Values) url.Values {
	v := url.Values{}
	for _, k := range strings.Fields("sort dir group updated from to mode tag blocked tab actor action lane days page kind stack") {
		if s := q.Get(k); s != "" {
			v.Set(k, s)
		}
	}
	return v
}
func (p Page) matchesOptions(t workspace.Task, now time.Time) bool {
	v := p.Options
	if v.Get("blocked") == "1" && p.Waits[t.ID] == nil {
		return false
	}
	if mode := v.Get("mode"); mode != "" && mode != t.Mode {
		return false
	}
	if tag := v.Get("tag"); tag != "" && !slices.Contains(t.Tags, tag) {
		return false
	}
	if v.Get("updated") == "custom" {
		return (v.Get("from") == "" || t.Updated >= v.Get("from")) && (v.Get("to") == "" || t.Updated <= v.Get("to"))
	}
	days := map[string]int{"24h": 1, "1d": 1, "3d": 3, "7d": 7, "30d": 30}[v.Get("updated")]
	return days == 0 || dayAge(t.Updated, now) < days
}

func (p *Page) sortTasks() {
	key, dir := p.Options.Get("sort"), p.Options.Get("dir")
	if key == "" && p.View != "list" {
		return
	}
	ranks := map[string]int{"low": -1, "high": 1, "urgent": 2}
	slices.SortStableFunc(p.Tasks, func(a, b workspace.Task) int {
		c := cmp.Compare(a.Updated, b.Updated)
		switch key {
		case "created":
			c = cmp.Compare(a.Created, b.Created)
		case "priority":
			c = cmp.Compare(ranks[a.Priority], ranks[b.Priority])
		case "title":
			c = cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
		}
		if c == 0 {
			return cmp.Compare(a.ID, b.ID)
		}
		if dir == "asc" {
			return c
		}
		return -c
	})
}

func (p *Page) makeList() {
	by := p.Options.Get("group")
	groups := map[string][]workspace.Task{}
	for _, t := range p.Tasks {
		key := t.State
		switch by {
		case "project":
			key = p.ProjectFor(t.System).Label
		case "owner":
			key = cmp.Or(p.OwnerFor(t.Owner).Label, "Unassigned")
		case "parent":
			key = "Task trees"
		case "none":
			key = "All tasks"
		}
		groups[key] = append(groups[key], t)
	}
	var keys []string
	for key := range groups {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if by == "" || by == "status" {
		keys = workspace.States
	}
	for _, key := range keys {
		if len(groups[key]) == 0 {
			continue
		}
		g := ListGroup{Name: key}
		tasks := groups[key]
		children := map[string][]workspace.Task{}
		index := workspace.IndexTasks(tasks)
		for _, t := range tasks {
			parent := ""
			if _, ok := index[t.Parent]; ok && by == "parent" {
				parent = t.Parent
			}
			children[parent] = append(children[parent], t)
		}
		var add func(string, int)
		add = func(parent string, depth int) {
			for _, t := range children[parent] {
				g.Rows = append(g.Rows, ListRow{t, depth, len(children[t.ID]) > 0})
				add(t.ID, depth+1)
			}
		}
		add("", 0)
		p.Groups = append(p.Groups, g)
	}
}

func (p Page) TaskIndex() string {
	rows := make([][3]string, 0, len(p.Snapshot.Tasks))
	for _, t := range p.Snapshot.Tasks {
		rows = append(rows, [3]string{t.ID, t.Title, t.System})
	}
	data, _ := json.Marshal(rows)
	return string(data)
}

func (p Page) Unread(t workspace.Task) bool {
	return p.Opened != nil && p.Opened[t.ID] != t.State+":"+t.Revision
}
