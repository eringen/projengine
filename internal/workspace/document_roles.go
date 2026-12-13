package workspace

import (
	"path"
	"strings"
)

const (
	GuidanceSection = "guidance"
	RecordsSection  = "records"
)

// DescribeDocument classifies purpose, not commit authorship. Generated records
// never become editable merely because they are at the top level of the repo.
func DescribeDocument(name string) Document {
	d := Document{Path: name, Title: path.Base(name), Section: RecordsSection, Group: "Reference", order: 100}
	guidance := []struct{ path, title, summary, group string }{
		{"preferences.md", "Working preferences", "How you want the agents to work.", "Workspace guidance"},
		{"AGENTS.md", "Shared agent rules", "Behavior, ownership, scope, and safety rules.", "Workspace guidance"},
		{"START_HERE.md", "Getting started", "Where every agent begins.", "Workspace guidance"},
		{"README.md", "Workspace overview", "The purpose and structure of this workspace.", "Workspace guidance"},
		{"workflows/capture.md", "Capturing requests", "What becomes a task and how it enters the queue.", "Workflow rules"},
		{"workflows/execute.md", "Executing work", "How work is claimed and carried out.", "Workflow rules"},
		{"workflows/verify.md", "Verifying results", "What must be checked before a task is complete.", "Workflow rules"},
		{"runbooks/git-sync.md", "Git workflow", "Reviewing and syncing workspace changes.", "Workflow rules"},
		{"templates/task.md", "Task template", "The sections used for every project task.", "Workflow rules"},
	}
	for i, item := range guidance {
		if name == item.path {
			d.Title = item.title
			d.Summary = item.summary
			d.Group = item.group
			d.Section = GuidanceSection
			d.Editable = true
			d.order = i
			return d
		}
	}
	switch {
	case strings.HasPrefix(name, "tasks/"):
		d.Group = "Task records"
	case name == "HANDOFF.md" || strings.HasPrefix(name, "handoffs/"):
		d.Group = "Handoffs"
	case strings.HasPrefix(name, "history/"):
		d.Group = "History"
	case strings.HasPrefix(name, "systems/"):
		d.Group = "System notes"
	case strings.HasPrefix(name, "runbooks/"):
		d.Group = "Operational notes"
	case strings.HasPrefix(name, ".agents/") || strings.HasPrefix(name, "tools/"):
		d.Group = "Agent tooling"
	}
	return d
}
