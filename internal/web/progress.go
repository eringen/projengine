package web

import (
	"fmt"
	"time"

	"github.com/eringen/projengine/internal/workspace"
)

type Progress struct {
	Children []workspace.Task
	Done     int
}

func dayAge(date string, now time.Time) int {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil || d.After(now) {
		return 0
	}
	return int(now.UTC().Sub(d) / (24 * time.Hour))
}

func stoppedSince(date string) string {
	if date == "" {
		return ""
	}
	if days := dayAge(date, time.Now()); days > 0 {
		return fmt.Sprintf("waiting %dd", days)
	}
	return "waiting since today"
}

// Count direct children across the permitted snapshot, independent of search.
func (p *Page) progress() {
	p.Rollup = make(map[string]*Progress)
	for _, t := range p.Snapshot.Tasks {
		if t.Parent == "" {
			continue
		}
		r := p.Rollup[t.Parent]
		if r == nil {
			r = &Progress{}
			p.Rollup[t.Parent] = r
		}
		r.Children = append(r.Children, t)
		if t.State == "done" {
			r.Done++
		}
	}
}
func (p *Page) triage(t workspace.Task, now time.Time) {
	if p.Attention != "all" || p.Waits[t.ID] != nil {
		return
	}
	days := dayAge(t.Updated, now)
	if t.State == "inbox" && days > 14 || t.State == "active" && days > 7 {
		p.Stale = append(p.Stale, t)
	} else if t.State == "inbox" {
		p.Unscoped = append(p.Unscoped, t)
	}
}
