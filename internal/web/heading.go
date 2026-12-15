package web

import (
	"strings"

	"github.com/eringen/projengine/internal/workspace"
)

// Heading drives the visible heading, breadcrumb and browser title together
// on initial loads and every subsequent TalkDOM navigation or live morph.
type Heading struct {
	Project, View, Summary string
}

func (h Heading) Text() string {
	title := h.View
	if h.Project != "" {
		title = h.Project + " · " + title
	}
	if h.Summary != "" {
		title += " · " + h.Summary
	}
	return title
}

func (p Page) Heading() Heading {
	h := Heading{View: map[string]string{"following": "Following", "overview": "Overview", "board": "Task board", "list": "Task list", "activity": "Activity", "projects": "Projects", "workflow": "Workflow", "deliverables": "Deliverables", "keys": "API tokens"}[p.View]}
	var filters []string
	add := func(label, value string) {
		if value != "" {
			filters = append(filters, strings.TrimSpace(label+" "+value))
		}
	}
	v := p.Options
	dates := func() {
		add("From", v.Get("from"))
		add("To", v.Get("to"))
	}
	if p.View == "workflow" || p.View == "keys" || p.View == "projects" {
		return h
	}
	h.Project = p.System
	if p.Collection != "" {
		h.Project = p.SelectedProject().Label
		if h.Project == "" {
			h.Project = "Unavailable project"
		}
	}
	if p.OnlyUnread {
		add("", "Unread")
	}
	switch p.View {
	case "activity":
		if v.Get("tab") == "timeline" {
			h.View = "Activity"
			add("", "Time claimed")
			period := "7 days"
			if v.Get("days") == "30" {
				period = "30 days"
			}
			add("", period)
			if v.Get("lane") == "project" {
				add("By", "project")
			}
		} else {
			add("Actor", v.Get("actor"))
			add("Action", v.Get("action"))
			dates()
		}
	case "deliverables":
		add("Task", v.Get("stack"))
		add("Type", v.Get("kind"))
	default:
		switch {
		case p.Claimable:
			h.View = "Ready to start"
		case p.Attention == "mine":
			h.View = "For you"
		case p.Attention == "all":
			h.View = "Attention"
		}
		if state := p.State; state != "" {
			for _, name := range workspace.States {
				if name == state {
					state = strings.ToUpper(name[:1]) + name[1:]
					break
				}
			}
			add("", state)
		}
		if p.Assignee != "" {
			name := p.SelectedOwner().Label
			if name == "" {
				name = "Unavailable"
			}
			add("Assignee", name)
		} else {
			add("Owner", p.OwnerFor(p.Owner).Label)
		}
		if p.Query != "" {
			add("Search", "“"+p.Query+"”")
		}
		if v.Get("blocked") == "1" {
			add("", "Blocked")
		}
		add("Mode", v.Get("mode"))
		if tag := v.Get("tag"); tag != "" {
			add("", "#"+tag)
		}
		switch period := v.Get("updated"); period {
		case "custom":
			dates()
		case "1d", "24h":
			add("Updated", "today")
		case "3d", "7d", "30d":
			add("Updated in", period)
		}
		if group := v.Get("group"); p.View == "list" && group != "" && group != "status" {
			if group == "none" {
				add("", "Ungrouped")
			} else {
				add("By", group)
			}
		}
		if key := v.Get("sort"); key != "" && (key != "updated" || v.Get("dir") == "asc" || p.View != "list") {
			arrow := " ↓"
			if v.Get("dir") == "asc" {
				arrow = " ↑"
			}
			add("Sort", key+arrow)
		}
	}
	h.Summary = strings.Join(filters, " · ")
	return h
}
