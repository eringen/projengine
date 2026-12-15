// Package workspace reads the workspace without modifying it or running agents.
package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var States = []string{"inbox", "ready", "active", "done"}
var SectionNames = []string{"Outcome", "Context", "Scope", "Approach", "Completion checks", "Handoff", "Result", "Evidence"}
var slug = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
var comments = regexp.MustCompile(`(?s)<!--.*?-->`)

const maxTaskBytes = 1 << 20

type Task struct {
	TaskMetadata
	ID       string            `json:"id"`
	Title    string            `json:"title"`
	Area     string            `json:"area"`
	System   string            `json:"system"`
	Owner    string            `json:"owner"`
	Created  string            `json:"created"`
	Updated  string            `json:"updated"`
	State    string            `json:"state"`
	Revision string            `json:"revision,omitempty"`
	Sections map[string]string `json:"sections"`
}

type Commit struct {
	Hash    string    `json:"hash"`
	Subject string    `json:"subject"`
	Author  string    `json:"author"`
	Time    time.Time `json:"time"`
}

type Snapshot struct {
	Directory         *Directory `json:"-"`
	Tasks             []Task     `json:"tasks"`
	Commits           []Commit   `json:"commits"`
	Warnings          []string   `json:"warnings"`
	CheckedAt         time.Time  `json:"checkedAt"`
	LastSuccess       time.Time  `json:"lastSuccess"`
	Revision          string     `json:"revision"`
	Available         bool       `json:"available"`
	GitAvailable      bool       `json:"gitAvailable"`
	SyncState         string     `json:"syncState,omitempty"`
	Source            string     `json:"source"`
	PublishedCommit   string     `json:"publishedCommit,omitempty"`
	CheckoutBehind    bool       `json:"-"`
	CheckoutSyncState string     `json:"checkoutSyncState,omitempty"`
}

func Parse(data []byte, state, name string) (Task, error) {
	var task Task
	parts := strings.SplitN(strings.ReplaceAll(string(data), "\r\n", "\n"), "---\n", 3)
	if len(parts) != 3 || parts[0] != "" {
		return task, errors.New("missing frontmatter")
	}
	required := map[string]any{"id": &task.ID, "title": &task.Title, "area": &task.Area, "system": &task.System, "owner": &task.Owner, "created": &task.Created, "updated": &task.Updated}
	fields := task.TaskMetadata.fields()
	for k, v := range required {
		fields[k] = v
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(parts[1]), "\n") {
		key, value, ok := strings.Cut(line, ":")
		dest, known := fields[key]
		if !ok || !known || seen[key] {
			return task, errors.New("invalid frontmatter field")
		}
		raw := strings.TrimSpace(value)
		if err := readField(key, raw, dest); err != nil {
			return task, err
		}
		seen[key] = true
	}
	for k := range required {
		if !seen[k] {
			return task, errors.New("missing required task field")
		}
	}
	if err := task.TaskMetadata.validate(); err != nil {
		return task, err
	}
	if !slug.MatchString(task.ID) || name != task.ID+".md" {
		return task, errors.New("invalid task ID or fields")
	}
	for _, value := range []string{task.Title, task.Area, task.System} {
		if strings.TrimSpace(value) == "" {
			return task, errors.New("required field is empty")
		}
	}
	for _, value := range []string{task.Created, task.Updated} {
		if _, err := time.Parse("2006-01-02", value); err != nil {
			return task, errors.New("invalid task date")
		}
	}
	if task.Updated < task.Created {
		return task, errors.New("updated precedes created")
	}
	validState := false
	for _, s := range States {
		validState = validState || s == state
	}
	if !validState {
		return task, errors.New("invalid state")
	}
	task.State = state
	task.Sections = map[string]string{}
	section := ""
	for _, line := range strings.Split(comments.ReplaceAllString(parts[2], ""), "\n") {
		if strings.HasPrefix(line, "## ") {
			section = strings.TrimSpace(strings.TrimPrefix(line, "## "))
			if _, ok := task.Sections[section]; !ok {
				task.Sections[section] = ""
			}
		} else if section != "" {
			task.Sections[section] += line + "\n"
		}
	}
	for _, name := range SectionNames {
		value, ok := task.Sections[name]
		if !ok {
			return task, fmt.Errorf("missing %s section", name)
		}
		task.Sections[name] = strings.TrimSpace(value)
	}
	if state == "active" && task.Owner == "" {
		return task, errors.New("active task has no owner")
	}
	task.Revision = revision(data)
	return task, nil
}

func Read(path string) (Snapshot, error) {
	snapshot := Snapshot{Tasks: []Task{}, Commits: []Commit{}, Warnings: []string{}, CheckedAt: time.Now().UTC()}
	root, err := os.OpenRoot(path)
	if err != nil {
		return snapshot, errors.New("workspace directory is unavailable")
	}
	defer root.Close()
	snapshot.loadDirectory(root)
	info, err := root.Lstat("tasks")
	if err != nil || !info.IsDir() {
		return snapshot, errors.New("tasks directory is unavailable or is not a directory")
	}
	seen := map[string]bool{}
	count := 0
	totalBytes := 0
	for _, state := range States {
		dir := filepath.Join("tasks", state)
		info, err := root.Lstat(dir)
		// Git does not preserve empty directories. A missing stage is empty,
		// while a missing task root, unreadable stage, or symlink is an error.
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.IsDir() {
			return snapshot, fmt.Errorf("tasks/%s is unavailable or is not a directory", state)
		}
		f, err := root.Open(dir)
		if err != nil {
			return snapshot, fmt.Errorf("cannot read tasks/%s", state)
		}
		entries, err := f.ReadDir(-1)
		f.Close()
		if err != nil {
			return snapshot, fmt.Errorf("cannot list tasks/%s", state)
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			count++
			if count > 5000 {
				return snapshot, errors.New("workspace exceeds 5000-task limit")
			}
			label := state + "/" + entry.Name()
			if !entry.Type().IsRegular() {
				snapshot.Warnings = append(snapshot.Warnings, label+": not a regular file")
				continue
			}
			file, err := root.Open(filepath.Join(dir, entry.Name()))
			if err != nil {
				snapshot.Warnings = append(snapshot.Warnings, label+": unreadable")
				continue
			}
			info, err := file.Stat()
			if err != nil || !info.Mode().IsRegular() {
				file.Close()
				snapshot.Warnings = append(snapshot.Warnings, label+": not a regular file")
				continue
			}
			data, err := io.ReadAll(io.LimitReader(file, maxTaskBytes+1))
			file.Close()
			if err != nil || len(data) > maxTaskBytes {
				snapshot.Warnings = append(snapshot.Warnings, label+": unreadable or larger than 1 MiB")
				continue
			}
			totalBytes += len(data)
			if totalBytes > 32<<20 {
				return snapshot, errors.New("workspace task content exceeds 32 MiB")
			}
			task, err := Parse(data, state, entry.Name())
			if err != nil {
				snapshot.Warnings = append(snapshot.Warnings, label+": "+err.Error())
				continue
			}
			if seen[task.ID] {
				snapshot.Warnings = append(snapshot.Warnings, label+": duplicate ID during task transition")
				continue
			}
			seen[task.ID] = true
			snapshot.Tasks = append(snapshot.Tasks, task)
		}
	}
	sort.Slice(snapshot.Tasks, func(i, j int) bool {
		a, b := snapshot.Tasks[i], snapshot.Tasks[j]
		if a.Updated != b.Updated {
			return a.Updated > b.Updated
		}
		return a.ID < b.ID
	})
	snapshot.Available = true
	snapshot.LastSuccess = snapshot.CheckedAt
	return snapshot, nil
}

// No shell is involved; recent commit metadata is bounded and optionally pinned.
func readCommits(ctx context.Context, path string, revision ...string) ([]Commit, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	args := []string{"--no-pager", "-C", path, "log", "-20", "--format=%h%x1f%s%x1f%an%x1f%aI", "--no-show-signature"}
	args = append(args, revision...)
	args = append(args, "--", "tasks")
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1")
	out := &limitedBuffer{}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return nil, errors.New("Git activity is unavailable")
	}
	commits := []Commit{}
	for _, line := range strings.Split(strings.TrimSpace(out.data), "\n") {
		fields := strings.Split(line, "\x1f")
		if len(fields) != 4 {
			continue
		}
		when, err := time.Parse(time.RFC3339, fields[3])
		if err != nil {
			continue
		}
		commits = append(commits, Commit{fields[0], fields[1], fields[2], when})
	}
	return commits, nil
}

type limitedBuffer struct{ data string }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if len(b.data)+len(p) > 64*1024 {
		return 0, errors.New("Git output limit exceeded")
	}
	b.data += string(p)
	return len(p), nil
}

type Watcher struct {
	SyncStatusFile string
	Published      *Published
	path           string
	refreshMu      sync.Mutex
	mu             sync.RWMutex
	onChange       func(prev, next Snapshot)
	current        Snapshot
	commits        []Commit
	gitOK          bool
	nextGit        time.Time
}

func NewWatcher(path string) *Watcher { return &Watcher{path: path} }

func (w *Watcher) SetOnChange(fn func(prev, next Snapshot)) {
	w.mu.Lock()
	w.onChange = fn
	w.mu.Unlock()
}

// Snapshot values are immutable after publication; callers must not modify slices/maps.
func (w *Watcher) Snapshot() Snapshot { w.mu.RLock(); defer w.mu.RUnlock(); return w.current }
func (w *Watcher) Refresh(ctx context.Context) {
	w.refreshMu.Lock()
	defer w.refreshMu.Unlock()

	var fresh Snapshot
	var err error
	if w.Published != nil {
		fresh, err = w.Published.Read(ctx)
	} else {
		fresh, err = Read(w.path)
		fresh.Source = "workspace"
	}
	if err != nil {
		fresh = w.Snapshot()
		fresh.Available = false
		fresh.CheckedAt = time.Now().UTC()
		fresh.Warnings = []string{err.Error() + ". Showing the last readable snapshot."}
	} else if w.Published == nil && time.Now().After(w.nextGit) {
		commits, gitErr := readCommits(ctx, w.path)
		w.gitOK = gitErr == nil
		if gitErr == nil {
			w.commits = commits
		}
		w.nextGit = time.Now().Add(10 * time.Second)
	}
	warnings := make([]string, len(fresh.Warnings))
	copy(warnings, fresh.Warnings)
	fresh.Warnings = warnings
	var syncWarning string
	if w.Published == nil {
		commitsCopy := make([]Commit, len(w.commits))
		copy(commitsCopy, w.commits)
		fresh.Commits, fresh.GitAvailable = commitsCopy, w.gitOK
		fresh.SyncState, syncWarning = readSyncStatus(w.SyncStatusFile)
	} else {
		fresh.Source = "published"
		fresh.SyncState = "current"
		if !fresh.Available {
			fresh.SyncState = "unavailable"
		}
		fresh.CheckoutSyncState, _ = readSyncStatus(w.SyncStatusFile)
		// A checkout fast-forward may restore claimability without a new push.
		head, headErr := runGit(ctx, w.path, "rev-parse", "--verify", "HEAD^{commit}")
		fresh.CheckoutBehind = headErr != nil || strings.TrimSpace(head) != fresh.PublishedCommit
	}
	if syncWarning != "" {
		fresh.Warnings = append(fresh.Warnings, syncWarning)
	}
	if w.Published == nil && !w.gitOK {
		fresh.Warnings = append(fresh.Warnings, "Git activity is unavailable; task files are still followed.")
	}
	encoded, _ := json.Marshal(struct {
		Tasks           []Task
		Commits         []Commit
		Warnings        []string
		Available       bool
		SyncState       string
		Source          string
		PublishedCommit string
		Directory       string
	}{fresh.Tasks, fresh.Commits, fresh.Warnings, fresh.Available, fresh.SyncState, fresh.Source, fresh.PublishedCommit, fresh.DirectoryRevision()})
	sum := sha256.Sum256(encoded)
	fresh.Revision = hex.EncodeToString(sum[:8])
	w.mu.Lock()
	prev := w.current
	w.current = fresh
	cb := w.onChange
	w.mu.Unlock()
	if cb != nil && prev.Revision != "" && (prev.Revision != fresh.Revision || prev.CheckoutBehind != fresh.CheckoutBehind) {
		cb(prev, fresh)
	}
}
func (w *Watcher) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.Refresh(ctx)
		}
	}
}
