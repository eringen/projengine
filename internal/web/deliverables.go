package web

import (
	"context"
	"net/url"
	"regexp"
	"strings"

	"github.com/eringen/projengine/internal/workspace"
)

type Artifact struct{ Kind, Label, URL, Task, Section string }

var reference = regexp.MustCompile("https?://[^\\s<>()\\x60\\[\\]\\\"]+|\\b[0-9a-f]{7,40}\\b|[A-Za-z0-9_./-]+\\.md\\b")

func artifacts(t workspace.Task, docs map[string]string) []Artifact {
	var out []Artifact
	seen := map[string]bool{}
	for _, section := range []string{"Result", "Evidence", "Handoff"} {
		for _, s := range reference.FindAllString(t.Sections[section], 100) {
			s = strings.TrimRight(s, ".,;:")
			if seen[s] {
				continue
			}
			seen[s] = true
			a := Artifact{Kind: "commit", Label: s, Task: t.ID, Section: section}
			if strings.HasPrefix(s, "http") {
				u, err := url.Parse(s)
				if err != nil || u.Hostname() == "" || u.User != nil {
					continue
				}
				a.URL = s
				a.Kind = "link"
				if strings.Contains(u.Path, "/pull/") || strings.Contains(u.Path, "/merge_requests/") {
					a.Kind = "pr"
				}
				if strings.Contains(u.Path, "/issues/") {
					a.Kind = "issue"
				}
			} else if strings.HasSuffix(s, ".md") {
				a.Kind = "document"
				a.URL = docs[s]
			} else if strings.Trim(s, "0123456789") == "" {
				continue
			}
			out = append(out, a)
		}
	}
	return out
}

func (p *Page) shelf(ctx context.Context, docs *workspace.Documents) {
	links := map[string]string{}
	kind, stack := p.Options.Get("kind"), p.Options.Get("stack")
	if docs != nil {
		entries, _ := docs.List(ctx)
		for _, d := range entries {
			if strings.HasPrefix(d.Path, "tasks/") || !canViewDocument(d, p.Perms, nil) {
				continue
			}
			link := "/admin/?section=" + d.Section + "&file=" + url.QueryEscape(d.Path)
			links[d.Path] = link
			if p.View == "deliverables" && stack == "" && p.System == "" && p.Collection == "" && (kind == "" || kind == "record") && (strings.HasPrefix(d.Path, "systems/") || strings.HasPrefix(d.Path, "handoffs/") || strings.HasPrefix(d.Path, "history/")) {
				p.Artifacts = append(p.Artifacts, Artifact{Kind: "record", Label: d.Path, URL: link, Section: d.Group})
			}
		}
	}
	if p.Detail != nil {
		p.Outputs = artifacts(*p.Detail, links)
	}
	if p.View != "deliverables" {
		return
	}
	ids := map[string]bool{}
	var visit func(string)
	visit = func(id string) {
		if ids[id] {
			return
		}
		ids[id] = true
		if group := p.Rollup[id]; group != nil {
			for _, child := range group.Children {
				visit(child.ID)
			}
		}
	}
	if stack != "" {
		visit(stack)
	}
	for _, t := range p.Tasks {
		if stack != "" && !ids[t.ID] {
			continue
		}
		for _, a := range artifacts(t, links) {
			if kind == "" || a.Kind == kind {
				p.Artifacts = append(p.Artifacts, a)
			}
		}
	}
}
