package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var (
	ErrNothingToPublish = errors.New("no pending task changes to publish")
	ErrPublishConflict  = errors.New("published branch moved ahead; sync the workspace before publishing")
	ErrPublishDisabled  = errors.New("publishing requires a configured published repository and writable tasks")
	ErrPublishForbidden = errors.New("cannot publish: the working checkout contains pending task changes you are not authorized to publish")
)

type PendingTaskChange struct {
	ID            string   `json:"id,omitempty"`
	Files         []string `json:"files"`
	OldState      string   `json:"oldState,omitempty"`
	NewState      string   `json:"newState,omitempty"`
	OldSystem     string   `json:"oldSystem,omitempty"`
	NewSystem     string   `json:"newSystem,omitempty"`
	OldOwner      string   `json:"oldOwner,omitempty"`
	NewOwner      string   `json:"newOwner,omitempty"`
	IsCreate      bool     `json:"isCreate,omitempty"`
	IsDelete      bool     `json:"isDelete,omitempty"`
	IsMove        bool     `json:"isMove,omitempty"`
	IsContentEdit bool     `json:"isContentEdit,omitempty"`
	Unknown       bool     `json:"unknown,omitempty"`
}

func (c PendingTaskChange) Systems() []string {
	out := []string{}
	if c.OldSystem != "" {
		out = append(out, c.OldSystem)
	}
	if c.NewSystem != "" && c.NewSystem != c.OldSystem {
		out = append(out, c.NewSystem)
	}
	return out
}

type PublishAuthorizer func(changes []PendingTaskChange) error

type PublishStatus struct {
	PublishedMode  bool                `json:"publishedMode"`
	TasksWritable  bool                `json:"tasksWritable"`
	CanPublish     bool                `json:"canPublish"`
	PendingFiles   []string            `json:"pendingFiles"`
	PendingCount   int                 `json:"pendingCount"`
	CheckoutBehind bool                `json:"checkoutBehind"`
	UnrelatedEdits bool                `json:"unrelatedEdits"`
	Changes        []PendingTaskChange `json:"-"`
}

type PublishResult struct {
	Commit     string   `json:"commit"`
	Files      []string `json:"files"`
	Systems    []string `json:"-"`
	HasUnknown bool     `json:"-"`
}

func (p *Published) Repo() string {
	if p == nil {
		return ""
	}
	return p.repo
}

func (p *Published) Ref() string {
	if p == nil {
		return ""
	}
	return p.ref
}

func runGitEnv(ctx context.Context, dir string, extraEnv []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)...)
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1")
	cmd.Env = append(env, extraEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	return runGitEnv(ctx, dir, nil, args...)
}

func runGitBytes(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1")
	return cmd.Output()
}

func parsePorcelainZ(raw []byte) (taskPaths []string, unrelated bool) {
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if strings.HasPrefix(p, "tasks/") {
			if !seen[p] {
				seen[p] = true
				taskPaths = append(taskPaths, p)
			}
		} else if p != ".projengine.lock" {
			unrelated = true
		}
	}
	parts := bytes.Split(raw, []byte{0})
	for i := 0; i < len(parts); i++ {
		entry := string(parts[i])
		if len(entry) < 4 {
			continue
		}
		x, y := entry[0], entry[1]
		file := entry[3:]
		add(file)
		if (x == 'R' || x == 'C' || y == 'R' || y == 'C') && i+1 < len(parts) {
			i++
			add(string(parts[i]))
		}
	}
	sort.Strings(taskPaths)
	return taskPaths, unrelated
}

func parseTaskPath(p string) (state, id string, ok bool) {
	parts := strings.Split(p, "/")
	if len(parts) != 3 || parts[0] != "tasks" || !ValidState(parts[1]) || !strings.HasSuffix(parts[2], ".md") {
		return "", "", false
	}
	id = strings.TrimSuffix(parts[2], ".md")
	if !slug.MatchString(id) {
		return "", "", false
	}
	return parts[1], id, true
}

func taskContentEdited(headTask, workTask Task, headRaw, workRaw []byte) bool {
	if !headTask.TaskMetadata.equal(workTask.TaskMetadata) || headTask.Title != workTask.Title ||
		headTask.Area != workTask.Area ||
		headTask.System != workTask.System ||
		headTask.Created != workTask.Created {
		return true
	}
	headSecs := ExtractRawSections(headRaw)
	workSecs := ExtractRawSections(workRaw)
	for _, name := range SectionNames {
		if headSecs[name] != workSecs[name] {
			return true
		}
	}
	return false
}

func (d *Documents) inspectPendingTaskChanges(ctx context.Context, taskPaths []string) []PendingTaskChange {
	return d.inspectChanges(ctx, taskPaths, "HEAD", "")
}

func (d *Documents) inspectChanges(ctx context.Context, taskPaths []string, head, tree string) []PendingTaskChange {
	type parsedSide struct {
		path  string
		state string
		task  Task
		raw   []byte
	}
	headByID := map[string][]parsedSide{}
	workByID := map[string][]parsedSide{}
	changes := []PendingTaskChange{}

	root, rootErr := os.OpenRoot(d.Workspace)
	if rootErr == nil {
		defer root.Close()
	}

	for _, p := range taskPaths {
		state, id, ok := parseTaskPath(p)
		if !ok {
			changes = append(changes, PendingTaskChange{Files: []string{p}, Unknown: true})
			continue
		}
		var hasHead, hasWork bool
		var headSide, workSide parsedSide
		var unknown bool

		if hb, err := runGitBytes(ctx, d.Workspace, "show", "--end-of-options", head+":"+p); err == nil {
			hasHead = true
			if tk, err := Parse(hb, state, path.Base(p)); err == nil && tk.ID == id {
				headSide = parsedSide{path: p, state: state, task: tk, raw: hb}
			} else {
				unknown = true
			}
		}
		if tree != "" {
			if wb, err := runGitBytes(ctx, d.Workspace, "show", "--end-of-options", tree+":"+p); err == nil {
				hasWork = true
				if tk, err := Parse(wb, state, path.Base(p)); err == nil && tk.ID == id {
					workSide = parsedSide{path: p, state: state, task: tk, raw: wb}
				} else {
					unknown = true
				}
			}
		} else if rootErr == nil {
			if _, statErr := regularPath(root, p); statErr == nil {
				if wb, err := readRootFile(root, p); err == nil {
					hasWork = true
					if tk, err := Parse(wb, state, path.Base(p)); err == nil && tk.ID == id {
						workSide = parsedSide{path: p, state: state, task: tk, raw: wb}
					} else {
						unknown = true
					}
				} else {
					unknown = true
				}
			} else if _, lerr := root.Lstat(p); lerr == nil {
				// Symlink, directory, oversized, or non-regular entry under tasks/.
				unknown = true
			}
		} else {
			unknown = true
		}

		if unknown || (!hasHead && !hasWork) {
			changes = append(changes, PendingTaskChange{ID: id, Files: []string{p}, Unknown: true})
			continue
		}
		if hasHead {
			headByID[id] = append(headByID[id], headSide)
		}
		if hasWork {
			workByID[id] = append(workByID[id], workSide)
		}
	}

	allIDs := map[string]bool{}
	for id := range headByID {
		allIDs[id] = true
	}
	for id := range workByID {
		allIDs[id] = true
	}
	sortedIDs := make([]string, 0, len(allIDs))
	for id := range allIDs {
		sortedIDs = append(sortedIDs, id)
	}
	sort.Strings(sortedIDs)

	for _, id := range sortedIDs {
		heads := headByID[id]
		works := workByID[id]
		if len(heads) > 1 || len(works) > 1 {
			files := []string{}
			for _, s := range heads {
				files = append(files, s.path)
			}
			for _, s := range works {
				files = append(files, s.path)
			}
			sort.Strings(files)
			changes = append(changes, PendingTaskChange{ID: id, Files: files, Unknown: true})
			continue
		}
		switch {
		case len(heads) == 0 && len(works) == 1:
			w := works[0]
			changes = append(changes, PendingTaskChange{
				ID:        id,
				Files:     []string{w.path},
				NewState:  w.state,
				NewSystem: w.task.System,
				NewOwner:  w.task.Owner,
				IsCreate:  true,
			})
		case len(heads) == 1 && len(works) == 0:
			h := heads[0]
			changes = append(changes, PendingTaskChange{
				ID:        id,
				Files:     []string{h.path},
				OldState:  h.state,
				OldSystem: h.task.System,
				OldOwner:  h.task.Owner,
				IsDelete:  true,
			})
		case len(heads) == 1 && len(works) == 1:
			h, w := heads[0], works[0]
			files := []string{w.path}
			if h.path != w.path {
				files = []string{h.path, w.path}
				sort.Strings(files)
			}
			changes = append(changes, PendingTaskChange{
				ID:            id,
				Files:         files,
				OldState:      h.state,
				NewState:      w.state,
				OldSystem:     h.task.System,
				NewSystem:     w.task.System,
				OldOwner:      h.task.Owner,
				NewOwner:      w.task.Owner,
				IsMove:        h.state != w.state,
				IsContentEdit: taskContentEdited(h.task, w.task, h.raw, w.raw),
			})
		}
	}
	return changes
}

func readRootFile(root *os.Root, name string) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, maxTaskBytes+1))
	if err != nil {
		return nil, err
	}
	if len(buf) > maxTaskBytes {
		return nil, ErrDocument
	}
	return buf, nil
}

func (d *Documents) pendingStatus(ctx context.Context, published bool) PublishStatus {
	st := PublishStatus{
		PublishedMode: published,
		TasksWritable: d != nil && d.TasksWritable(),
		PendingFiles:  []string{},
		Changes:       []PendingTaskChange{},
	}
	if d == nil || !published {
		return st
	}
	raw, err := runGitBytes(ctx, d.Workspace, "status", "--porcelain=v1", "-z", "-uall")
	if err == nil {
		taskPaths, unrelated := parsePorcelainZ(raw)
		st.UnrelatedEdits = unrelated
		st.PendingFiles = taskPaths
		if len(taskPaths) > 0 {
			st.Changes = d.inspectPendingTaskChanges(ctx, taskPaths)
			st.PendingCount = len(st.Changes)
		}
		st.CanPublish = !d.DisablePublish && st.TasksWritable && st.PendingCount > 0
	}
	return st
}

// ViewStatus uses the same checkout comparison as the visible snapshot.
// Inspect pending files on each read because drafts can change without a push.
func (d *Documents) ViewStatus(ctx context.Context, snapshot Snapshot) PublishStatus {
	st := d.pendingStatus(ctx, snapshot.Source == "published")
	st.CheckoutBehind = snapshot.CheckoutBehind
	return st
}

// PublishStatus rechecks both refs for write and publication decisions.
func (d *Documents) PublishStatus(ctx context.Context, published *Published) PublishStatus {
	st := d.pendingStatus(ctx, published != nil)
	if d == nil || published == nil {
		return st
	}
	pubHead, err1 := runGit(ctx, published.repo, "rev-parse", "--verify", "--end-of-options", published.ref+"^{commit}")
	chkHead, err2 := runGit(ctx, d.Workspace, "rev-parse", "--verify", "HEAD^{commit}")
	if err1 == nil && err2 == nil && strings.TrimSpace(pubHead) != strings.TrimSpace(chkHead) {
		st.CheckoutBehind = true
	}
	return st
}

// PublishTasks builds a candidate commit using an isolated temporary Git index
// containing HEAD plus only pending changes under tasks/, pushes it to the
// published repository before touching checkout HEAD or the user's real index,
// and only advances the checkout branch and tasks/ index entries once the push
// succeeds. On any failure, the original branch, staged index blobs, working
// files, and pending task edits remain completely untouched.
func (d *Documents) PublishTasks(ctx context.Context, published *Published, actorName, actorEmail, message string, authorize PublishAuthorizer) (PublishResult, error) {
	if d == nil || d.DisablePublish || published == nil || !d.TasksWritable() {
		return PublishResult{}, ErrPublishDisabled
	}
	unlock, err := d.acquireBothLocks()
	if err != nil {
		return PublishResult{}, err
	}
	defer unlock()

	return d.publishLocked(ctx, published, actorName, actorEmail, message, authorize, d.PublishStatus(ctx, published), nil)
}

func (d *Documents) publishLocked(ctx context.Context, published *Published, actorName, actorEmail, message string, authorize PublishAuthorizer, st PublishStatus, saved *TaskRecord) (PublishResult, error) {
	if len(st.Changes) == 0 {
		return PublishResult{}, ErrNothingToPublish
	}
	if authorize != nil {
		if err := authorize(st.Changes); err != nil {
			return PublishResult{}, err
		}
	}
	if st.CheckoutBehind {
		return PublishResult{}, ErrPublishConflict
	}

	prevHeadOut, err := runGit(ctx, d.Workspace, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return PublishResult{}, errors.New("workspace checkout has no valid HEAD commit")
	}
	prevHead := strings.TrimSpace(prevHeadOut)
	prevTreeOut, err := runGit(ctx, d.Workspace, "rev-parse", "--verify", "HEAD^{tree}")
	if err != nil {
		return PublishResult{}, errors.New("workspace checkout has no valid HEAD tree")
	}
	prevTree := strings.TrimSpace(prevTreeOut)
	headRefOut, headRefErr := runGit(ctx, d.Workspace, "symbolic-ref", "-q", "HEAD")
	headRef := strings.TrimSpace(headRefOut)
	paths := []string{"tasks"}
	if d.AutoPublishKey != "" {
		if headRefErr != nil || headRef != published.ref {
			return PublishResult{}, ErrPublishConflict
		}
		for _, change := range st.Changes {
			if change.Unknown || change.IsDelete {
				return PublishResult{}, ErrPublishForbidden
			}
		}
		paths = st.PendingFiles
		if len(paths) == 0 {
			return PublishResult{}, ErrNothingToPublish
		}
		if _, err := runGit(ctx, d.Workspace, append([]string{"diff", "--cached", "--quiet", "HEAD", "--"}, paths...)...); err != nil {
			return PublishResult{}, ErrPublishConflict
		}
	}

	if strings.TrimSpace(actorName) == "" {
		actorName = "ProjEngine"
	}
	if strings.TrimSpace(actorEmail) == "" {
		actorEmail = actorName + "@projengine.local"
	}
	if strings.TrimSpace(message) == "" {
		message = fmt.Sprintf("update %d task change(s)", len(st.Changes))
	}

	// Stage only tasks/ in an isolated temporary index so the user's real
	// .git/index (including any staged unrelated drafts) is never mutated.
	tmpDir, err := os.MkdirTemp("", "projengine-publish-")
	if err != nil {
		return PublishResult{}, fmt.Errorf("prepare publish index: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	tmpEnv := []string{"GIT_INDEX_FILE=" + filepath.Join(tmpDir, "index")}

	if out, err := runGitEnv(ctx, d.Workspace, tmpEnv, "read-tree", prevHead); err != nil {
		return PublishResult{}, fmt.Errorf("read HEAD tree: %s", strings.TrimSpace(out))
	}
	if out, err := runGitEnv(ctx, d.Workspace, tmpEnv, append([]string{"add", "-A", "--"}, paths...)...); err != nil {
		return PublishResult{}, fmt.Errorf("stage task changes: %s", strings.TrimSpace(out))
	}
	treeOut, err := runGitEnv(ctx, d.Workspace, tmpEnv, "write-tree")
	if err != nil {
		return PublishResult{}, fmt.Errorf("write task tree: %s", strings.TrimSpace(treeOut))
	}
	newTree := strings.TrimSpace(treeOut)
	if newTree == prevTree {
		return PublishResult{}, ErrNothingToPublish
	}

	// Pin authorization and graph checks to the exact staged content for both
	// signed single-task saves and explicit batch retries.
	changed, err := runGitBytes(ctx, d.Workspace, "diff-tree", "--no-renames", "--name-only", "-r", "-z", prevTree, newTree, "--", "tasks")
	if err != nil || len(changed) == 0 {
		return PublishResult{}, ErrPublishConflict
	}
	files := strings.Split(strings.TrimSuffix(string(changed), "\x00"), "\x00")
	changes := d.inspectChanges(ctx, files, prevTree, newTree)
	if authorize != nil {
		if err := authorize(changes); err != nil {
			return PublishResult{}, err
		}
	}
	for _, ch := range changes {
		if ch.Unknown || (d.AutoPublishKey != "" && ch.IsDelete) {
			return PublishResult{}, ErrPublishForbidden
		}
		if ch.IsMove && !AllowedTransition(ch.OldState, ch.NewState) {
			return PublishResult{}, ValidationError{"invalid task transition in pending changes"}
		}
	}
	gitSource := &Published{repo: d.Workspace}
	before, err := gitSource.readTaskTree(ctx, prevTree, Snapshot{})
	if err != nil {
		return PublishResult{}, ErrPublishConflict
	}
	after, err := gitSource.readTaskTree(ctx, newTree, Snapshot{})
	if err != nil || len(after.Warnings) > 0 {
		return PublishResult{}, ValidationError{"cannot publish an invalid or duplicate task"}
	}
	if err := validateCandidate(IndexTasks(before.Tasks), IndexTasks(after.Tasks)); err != nil {
		// Full-tree errors can involve a project invisible to this publisher.
		return PublishResult{}, ValidationError{"pending tasks violate workflow or dependency rules. Review the batch before publishing"}
	}
	if saved != nil {
		blob, err := runGitBytes(ctx, d.Workspace, "show", "--end-of-options", newTree+":"+saved.Path)
		if err != nil || string(blob) != saved.Raw {
			return PublishResult{}, ErrPublishConflict
		}
	}
	commitEnv := []string{
		"GIT_AUTHOR_NAME=" + actorName,
		"GIT_AUTHOR_EMAIL=" + actorEmail,
	}
	var newHead string
	if d.AutoPublishKey != "" {
		commitEnv = append(commitEnv, "GIT_COMMITTER_NAME=ProjEngine", "GIT_COMMITTER_EMAIL=projengine@projengine.local")
		newHead, err = d.signTaskCommit(ctx, tmpDir, commitEnv, newTree, prevHead, message)
		if err != nil {
			return PublishResult{}, err
		}
	} else {
		commitEnv = append(commitEnv, "GIT_COMMITTER_NAME="+actorName, "GIT_COMMITTER_EMAIL="+actorEmail)
		commitOut, err := runGitEnv(ctx, d.Workspace, commitEnv,
			"-c", "commit.gpgsign=false",
			"commit-tree", newTree, "-p", prevHead, "-m", message)
		if err != nil {
			return PublishResult{}, fmt.Errorf("create task commit: %s", strings.TrimSpace(commitOut))
		}
		newHead = strings.TrimSpace(commitOut)
	}

	// Push the candidate commit BEFORE advancing the checkout branch or touching
	// the user's index. A rejected push therefore requires zero rollback.
	if _, err := runGit(ctx, d.Workspace, "push", "--no-verify", published.repo, newHead+":"+published.ref); err != nil {
		return PublishResult{}, ErrPublishConflict
	}

	// Push succeeded: advance checkout HEAD atomically and sync ONLY tasks/ in
	// the real index, preserving all unrelated staged and unstaged changes.
	if headRefErr == nil && headRef != "" {
		if out, err := runGit(ctx, d.Workspace, "update-ref", headRef, newHead, prevHead); err != nil {
			return PublishResult{}, fmt.Errorf("published to remote (%s) but failed to advance %s: %s", newHead, headRef, strings.TrimSpace(out))
		}
	} else {
		if out, err := runGit(ctx, d.Workspace, "update-ref", "--no-deref", "HEAD", newHead, prevHead); err != nil {
			return PublishResult{}, fmt.Errorf("published to remote (%s) but failed to advance HEAD: %s", newHead, strings.TrimSpace(out))
		}
	}
	if out, err := runGit(ctx, d.Workspace, append([]string{"reset", "-q", "HEAD", "--"}, paths...)...); err != nil {
		return PublishResult{}, fmt.Errorf("published to remote (%s) but failed to sync tasks index: %s", newHead, strings.TrimSpace(out))
	}

	sysSet := map[string]bool{}
	hasUnknown := false
	for _, ch := range st.Changes {
		if ch.Unknown {
			hasUnknown = true
		}
		for _, sys := range ch.Systems() {
			sysSet[sys] = true
		}
	}
	systems := make([]string, 0, len(sysSet))
	for sys := range sysSet {
		systems = append(systems, sys)
	}
	sort.Strings(systems)
	return PublishResult{Commit: newHead, Files: st.PendingFiles, Systems: systems, HasUnknown: hasUnknown}, nil
}
