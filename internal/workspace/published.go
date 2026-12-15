package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var objectID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// Published reads immutable objects from a local bare repository. It never
// opens or changes the working checkout, acquires writer locks, or runs hooks.
// Read is safe for concurrent use; returned snapshots are immutable.
type Published struct {
	repo, ref  string
	mu         sync.Mutex
	cached     Snapshot
	historyMu  sync.Mutex
	historyRef string
	history    []TaskChange
}

func NewPublished(ctx context.Context, repo, branch string) (*Published, error) {
	path, err := filepath.Abs(repo)
	if err != nil {
		return nil, errors.New("published repository path is invalid")
	}
	p := &Published{repo: path, ref: "refs/heads/" + branch}
	if _, err := p.git(ctx, 1024, "", "check-ref-format", p.ref); err != nil {
		return nil, errors.New("published branch is invalid")
	}
	out, err := p.git(ctx, 1024, "", "rev-parse", "--is-bare-repository")
	if err != nil || strings.TrimSpace(string(out)) != "true" {
		return nil, errors.New("published repository must be a readable local bare Git repository")
	}
	return p, nil
}

type cappedOutput struct {
	// Do not embed bytes.Buffer: its promoted ReadFrom method would let
	// io.Copy bypass Write and therefore bypass the output limit.
	data  bytes.Buffer
	limit int
}

func (b *cappedOutput) Write(data []byte) (int, error) {
	if len(data) > b.limit-b.data.Len() {
		return 0, errors.New("published Git output limit exceeded")
	}
	return b.data.Write(data)
}

func (p *Published) git(ctx context.Context, limit int, input string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "-C", p.repo, "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1")
	cmd.Stdin = strings.NewReader(input)
	out := &cappedOutput{limit: limit}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return nil, errors.New("published Git source is unavailable or exceeds its read limits")
	}
	return out.data.Bytes(), nil
}

func (p *Published) Read(ctx context.Context) (Snapshot, error) {
	now := time.Now().UTC()
	snap := Snapshot{Tasks: []Task{}, Commits: []Commit{}, Warnings: []string{}, CheckedAt: now, Source: "published"}
	out, err := p.git(ctx, 1024, "", "rev-parse", "--verify", "--end-of-options", p.ref+"^{commit}")
	if err != nil {
		return snap, err
	}
	commit := strings.TrimSpace(string(out))
	if !objectID.MatchString(commit) {
		return snap, errors.New("published branch has no valid commit")
	}
	p.mu.Lock()
	cached := p.cached
	p.mu.Unlock()
	if cached.PublishedCommit == commit {
		snap = cached
		snap.Warnings = append([]string(nil), cached.Warnings...)
		snap.CheckedAt, snap.LastSuccess = now, now
		return snap, nil
	}
	snap.PublishedCommit = commit
	snap, err = p.readTaskTree(ctx, commit, snap)
	if err != nil {
		return snap, err
	}
	sort.Slice(snap.Tasks, func(i, j int) bool {
		a, b := snap.Tasks[i], snap.Tasks[j]
		if a.Updated != b.Updated {
			return a.Updated > b.Updated
		}
		return a.ID < b.ID
	})
	snap.Commits, err = readCommits(ctx, p.repo, commit)
	if err != nil {
		return snap, err
	}
	snap.Available, snap.GitAvailable, snap.LastSuccess = true, true, now
	p.mu.Lock()
	p.cached = snap
	p.mu.Unlock()
	snap.Warnings = append([]string(nil), snap.Warnings...)
	return snap, nil
}

// readTaskTree also accepts the immutable tree of a proposed local commit.
func (p *Published) readTaskTree(ctx context.Context, commit string, snap Snapshot) (Snapshot, error) {
	// Pin every read to the resolved commit, even if another push arrives now.
	tree, err := p.git(ctx, 2<<20, "", "ls-tree", "-r", "-t", "-l", "-z", "--full-tree", commit, "--", "tasks", directoryFile)
	if err != nil {
		return snap, err
	}
	type entry struct {
		id, state, name string
		size            int
	}
	var entries []entry
	var input strings.Builder
	total, count := 0, 0
	for _, line := range bytes.Split(tree, []byte{0}) {
		if len(line) == 0 {
			continue
		}
		meta, name, ok := strings.Cut(string(line), "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 4 || !objectID.MatchString(fields[2]) {
			return snap, errors.New("published task tree is invalid")
		}
		if name == directoryFile {
			var data []byte
			size, e := strconv.Atoi(fields[3])
			if e == nil && size <= maxDirectoryBytes && (fields[0] == "100644" || fields[0] == "100755") && fields[1] == "blob" {
				data, err = p.git(ctx, maxDirectoryBytes, "", "cat-file", "blob", fields[2])
				if err != nil {
					return snap, err
				}
			}
			snap.setDirectory(data)
			continue
		}
		parts := strings.Split(name, "/")
		validState := false
		if len(parts) > 1 {
			for _, state := range States {
				validState = validState || parts[1] == state
			}
		}
		if name == "tasks" || len(parts) == 2 && validState {
			if fields[1] != "tree" {
				return snap, errors.New("published task directory is not a tree")
			}
			continue
		}
		if len(parts) != 3 || parts[0] != "tasks" || !validState || !strings.HasSuffix(parts[2], ".md") {
			continue
		}
		count++
		if count > 5000 {
			return snap, errors.New("published workspace exceeds 5000-task limit")
		}
		if fields[1] != "blob" || fields[0] != "100644" && fields[0] != "100755" {
			snap.Warnings = append(snap.Warnings, name+": not a regular file")
			continue
		}
		size, err := strconv.Atoi(fields[3])
		if err != nil || size < 0 {
			return snap, errors.New("published task size is invalid")
		}
		if size > maxTaskBytes {
			snap.Warnings = append(snap.Warnings, name+": larger than 1 MiB")
			continue
		}
		total += size
		if total > 32<<20 {
			return snap, errors.New("published task content exceeds 32 MiB")
		}
		entries = append(entries, entry{fields[2], parts[1], parts[2], size})
		input.WriteString(fields[2] + "\n")
	}
	if len(entries) > 0 {
		// One bounded batch reads all selected blobs; paths never become commands.
		blobs, err := p.git(ctx, total+len(entries)*128, input.String(), "cat-file", "--batch")
		if err != nil {
			return snap, err
		}
		seen := map[string]bool{}
		for _, e := range entries {
			header, rest, ok := bytes.Cut(blobs, []byte{'\n'})
			if !ok || string(header) != fmt.Sprintf("%s blob %d", e.id, e.size) || len(rest) < e.size+1 || rest[e.size] != '\n' {
				return snap, errors.New("published task blob is invalid")
			}
			task, err := Parse(rest[:e.size], e.state, e.name)
			blobs = rest[e.size+1:]
			if err != nil {
				snap.Warnings = append(snap.Warnings, e.state+"/"+e.name+": "+err.Error())
				continue
			}
			if seen[task.ID] {
				snap.Warnings = append(snap.Warnings, e.state+"/"+e.name+": duplicate ID")
				continue
			}
			seen[task.ID] = true
			snap.Tasks = append(snap.Tasks, task)
		}
		if len(blobs) != 0 {
			return snap, errors.New("unexpected published blob data")
		}
	}
	return snap, nil
}
