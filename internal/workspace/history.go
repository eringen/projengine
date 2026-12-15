package workspace

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

// TaskChange is derived from the blobs on both sides of a first-parent
// change. A current task ID alone cannot establish historical visibility.
type TaskChange struct {
	At                                                             time.Time
	Hash, Author, ID, Project, Before, After, Owner, PreviousOwner string
}
type historyFile struct{ oid, state string }
type rawChange struct {
	TaskChange
	before, after historyFile
}

// History reads a bounded window from the exact published commit when using
// a publication source. No commit subject or diff is returned to the UI.
func (w *Watcher) History(ctx context.Context, commit string, canView func(string) bool) ([]TaskChange, error) {
	var changes []TaskChange
	var err error
	if w.Published == nil {
		changes, err = (&Published{repo: w.path}).readHistory(ctx, "HEAD")
	} else if !objectID.MatchString(commit) {
		return nil, errors.New("missing published revision")
	} else {
		changes, err = w.Published.publishedHistory(ctx, commit)
	}
	if err != nil {
		return nil, err
	}
	// Retain only same-project transitions in the shared index. Evaluate
	// current visibility for every request, including subsequent CSV exports.
	var visible []TaskChange
	for _, change := range changes {
		if canView(change.Project) {
			visible = append(visible, change)
		}
	}
	return visible, nil
}

// Keep at most one immutable revision. History parsing must never block
// the snapshot watcher or publication, which use a separate mutex.
func (p *Published) publishedHistory(ctx context.Context, commit string) ([]TaskChange, error) {
	p.historyMu.Lock()
	defer p.historyMu.Unlock()
	if commit == p.historyRef {
		return p.history, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	changes, err := p.readHistory(ctx, commit)
	if err == nil {
		p.historyRef, p.history = commit, changes
	}
	return changes, err
}

func (p *Published) readHistory(ctx context.Context, commit string) ([]TaskChange, error) {
	log, err := p.git(ctx, 8<<20, "", "log", "--format=%x00%H%x09%ct%x09%an", "--no-ext-diff", "--raw", "--no-abbrev", "--no-renames", "--first-parent", "--diff-merges=first-parent", "-1500", commit, "--", "tasks/")
	if err != nil {
		return nil, err
	}
	var input strings.Builder
	var oids []string
	seen := map[string]bool{}
	var changes []*rawChange
	for _, block := range strings.Split(string(log), "\x00") {
		header, files, _ := strings.Cut(block, "\n")
		meta := strings.SplitN(header, "\t", 3)
		if len(meta) != 3 || !objectID.MatchString(meta[0]) {
			continue
		}
		stamp, err := strconv.ParseInt(meta[1], 10, 64)
		if err != nil {
			continue
		}
		byID := map[string]*rawChange{}
		for line := range strings.SplitSeq(files, "\n") {
			raw, path, _ := strings.Cut(line, "\t")
			parts := strings.Split(path, "/")
			fields := strings.Fields(raw)
			if len(fields) != 5 || len(parts) != 3 || parts[0] != "tasks" || !slices.Contains(States, parts[1]) || !strings.HasSuffix(parts[2], ".md") {
				continue
			}
			id := strings.TrimSuffix(parts[2], ".md")
			if !slug.MatchString(id) {
				continue
			}
			change := byID[id]
			if change == nil {
				change = &rawChange{TaskChange: TaskChange{ID: id, Hash: meta[0], At: time.Unix(stamp, 0).UTC(), Author: meta[2]}}
				byID[id] = change
				changes = append(changes, change)
			}
			for i, target := range []*historyFile{&change.before, &change.after} {
				if !strings.HasPrefix(strings.TrimPrefix(fields[i], ":"), "100") {
					continue
				}
				oid := fields[i+2]
				if !objectID.MatchString(oid) {
					continue
				}
				*target = historyFile{oid, parts[1]}
				if !seen[oid] {
					seen[oid] = true
					oids = append(oids, oid)
					input.WriteString(oid + "\n")
				}
			}
		}
	}
	if len(oids) == 0 {
		return nil, nil
	}
	blobs, err := p.git(ctx, 32<<20, input.String(), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	data := map[string][]byte{}
	for _, oid := range oids {
		header, rest, _ := bytes.Cut(blobs, []byte{'\n'})
		fields := strings.Fields(string(header))
		if len(fields) != 3 || fields[0] != oid || fields[1] != "blob" {
			return nil, errors.New("invalid task history")
		}
		n, err := strconv.Atoi(fields[2])
		if err != nil || n < 0 || n >= len(rest) || rest[n] != '\n' {
			return nil, errors.New("invalid blob size")
		}
		if n <= maxTaskBytes {
			data[oid] = rest[:n]
		}
		blobs = rest[n+1:]
	}
	var result []TaskChange
	for _, change := range changes {
		valid := true
		for i, f := range []historyFile{change.before, change.after} {
			if f.oid == "" {
				continue
			}
			task, err := Parse(data[f.oid], f.state, change.ID+".md")
			if err != nil || change.Project != "" && change.Project != task.System {
				valid = false
				break
			}
			change.Project = task.System
			if i == 0 {
				change.Before, change.PreviousOwner = f.state, task.Owner
			} else {
				change.After, change.Owner = f.state, task.Owner
			}
		}
		if valid && change.Project != "" {
			result = append(result, change.TaskChange)
		}
	}
	return result, nil
}
