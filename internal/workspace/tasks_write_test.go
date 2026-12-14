package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func ptr(s string) *string { return &s }

func setupTaskWorkspace(t *testing.T) (string, *Documents) {
	t.Helper()
	dir := t.TempDir()
	for _, st := range States {
		if err := os.MkdirAll(filepath.Join(dir, "tasks", st), 0755); err != nil {
			t.Fatal(err)
		}
	}
	docs := &Documents{
		Workspace: dir,
		BackupDir: t.TempDir(),
		LockFile:  filepath.Join(t.TempDir(), "workspace.lock"),
	}
	return dir, docs
}

func TestSurgicalMarkdownPreservationAndBackup(t *testing.T) {
	dir, docs := setupTaskWorkspace(t)
	today := time.Now().Format("2006-01-02")
	original := "---\n" +
		"id: \"keep-format\"\n" +
		"title: \"Original title\"\n" +
		"area: \"code\"\n" +
		"system: \"alpha\"\n" +
		"owner: \"\"\n" +
		"created: \"" + today + "\"\n" +
		"updated: \"" + today + "\"\n" +
		"---\n\n" +
		"## Outcome\n\n" +
		"<!-- preserve this comment -->\n" +
		"Keep   deliberate   spacing.\n\n" +
		"## Extra Notes\n\n" +
		"Do not drop custom headings.\n\n" +
		"## Context\n\nContext body.\n\n" +
		"## Scope\n\nScope body.\n\n" +
		"## Approach\n\nStep one.\n\n" +
		"## Completion checks\n\nCheck one.\n\n" +
		"## Handoff\n\n<!-- keep comment -->\n\n" +
		"## Result\n\n\n" +
		"## Evidence\n"
	path := filepath.Join(dir, "tasks", "inbox", "keep-format.md")
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	rec, err := docs.ReadTask("keep-format")
	if err != nil {
		t.Fatal(err)
	}
	// Pass unchanged raw sections along with a title-only edit (mirroring form submit).
	updated, err := docs.UpdateTask(TaskUpdateInput{
		ID:               "keep-format",
		ExpectedState:    "inbox",
		ExpectedRevision: rec.Revision,
		Title:            ptr("Updated title"),
		Sections:         rec.RawSections,
		ActorUsername:    "alice",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(original, `title: "Original title"`, `title: "Updated title"`, 1)
	if updated.Raw != want {
		t.Fatalf("markdown preservation failed.\ngot:\n%s\nwant:\n%s", updated.Raw, want)
	}
	backups, err := os.ReadDir(docs.BackupDir)
	if err != nil || len(backups) != 1 {
		t.Fatalf("expected 1 backup, got %d (%v)", len(backups), err)
	}
	rawBackup, _ := os.ReadFile(filepath.Join(docs.BackupDir, backups[0].Name()))
	var b struct{ Content string }
	if err := json.Unmarshal(rawBackup, &b); err != nil || b.Content != original {
		t.Fatalf("backup content mismatch: %v", err)
	}
}

func TestSameDayMoveConflictAndWorkflowRules(t *testing.T) {
	dir, docs := setupTaskWorkspace(t)
	// Create task with auto-generated unique ID.
	created, err := docs.CreateTask(TaskCreateInput{
		Title:  "Workflow test",
		Area:   "code",
		System: "alpha",
		Sections: map[string]string{
			"Outcome":           "Deliver feature",
			"Approach":          "<!-- comment only -->",
			"Completion checks": "Verify",
		},
		ActorUsername: "alice",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.Task.ID, "tsk-") {
		t.Fatalf("unexpected generated ID: %q", created.Task.ID)
	}

	// Comment-only Approach blocks inbox -> ready.
	if _, err := docs.UpdateTask(TaskUpdateInput{
		ID:               created.Task.ID,
		ExpectedState:    "inbox",
		ExpectedRevision: created.Revision,
		TargetState:      "ready",
	}, nil); !errors.Is(err, ErrValidation) {
		t.Fatalf("comment-only Approach allowed ready move: %v", err)
	}

	// Fill real Approach and move inbox -> ready.
	readyRec, err := docs.UpdateTask(TaskUpdateInput{
		ID:               created.Task.ID,
		ExpectedState:    "inbox",
		ExpectedRevision: created.Revision,
		TargetState:      "ready",
		Sections:         map[string]string{"Approach": "Build cleanly"},
	}, nil)
	if err != nil || readyRec.State != "ready" {
		t.Fatalf("move to ready failed: %v", err)
	}

	// Reproduce same-day move conflict: move ready -> inbox on same day leaves bytes identical
	// while changing column; stale edit referencing ready+same revision MUST return ErrConflict.
	movedBack, err := docs.UpdateTask(TaskUpdateInput{
		ID:               created.Task.ID,
		ExpectedState:    "ready",
		ExpectedRevision: readyRec.Revision,
		TargetState:      "inbox",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if movedBack.Revision != readyRec.Revision {
		t.Fatalf("expected identical bytes on same-day unowned move")
	}
	if _, err := docs.UpdateTask(TaskUpdateInput{
		ID:               created.Task.ID,
		ExpectedState:    "ready",
		ExpectedRevision: readyRec.Revision,
		Title:            ptr("Stale edit"),
	}, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale column edit did not return ErrConflict: %v", err)
	}

	// Move inbox -> ready -> active; verify single-active-per-system (including active system transfer).
	readyRec, err = docs.UpdateTask(TaskUpdateInput{
		ID:               created.Task.ID,
		ExpectedState:    "inbox",
		ExpectedRevision: movedBack.Revision,
		TargetState:      "ready",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	activeRec, err := docs.UpdateTask(TaskUpdateInput{
		ID:               created.Task.ID,
		ExpectedState:    "ready",
		ExpectedRevision: readyRec.Revision,
		TargetState:      "active",
		Owner:            ptr("alice"),
	}, nil)
	if err != nil || activeRec.Task.Owner != "alice" {
		t.Fatalf("claim active failed: %v", err)
	}

	// Second task on beta claimed active, then attempt transferring it into alpha must fail.
	second, err := docs.CreateTask(TaskCreateInput{
		Title:  "Second task",
		Area:   "code",
		System: "beta",
		Sections: map[string]string{
			"Outcome":           "O",
			"Approach":          "A",
			"Completion checks": "C",
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	secondReady, err := docs.UpdateTask(TaskUpdateInput{
		ID: second.Task.ID, ExpectedState: "inbox", ExpectedRevision: second.Revision, TargetState: "ready",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	secondActive, err := docs.UpdateTask(TaskUpdateInput{
		ID: second.Task.ID, ExpectedState: "ready", ExpectedRevision: secondReady.Revision, TargetState: "active", Owner: ptr("bob"),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := docs.UpdateTask(TaskUpdateInput{
		ID:               second.Task.ID,
		ExpectedState:    "active",
		ExpectedRevision: secondActive.Revision,
		System:           ptr("alpha"),
	}, nil); !errors.Is(err, ErrValidation) {
		t.Fatalf("cross-project active transfer allowed second active task on alpha: %v", err)
	}

	// Moving active -> done requires Result & Evidence; reopening done -> inbox clears owner.
	if _, err := docs.UpdateTask(TaskUpdateInput{
		ID:               activeRec.Task.ID,
		ExpectedState:    "active",
		ExpectedRevision: activeRec.Revision,
		TargetState:      "done",
	}, nil); !errors.Is(err, ErrValidation) {
		t.Fatalf("done allowed without Result/Evidence: %v", err)
	}
	doneRec, err := docs.UpdateTask(TaskUpdateInput{
		ID:               activeRec.Task.ID,
		ExpectedState:    "active",
		ExpectedRevision: activeRec.Revision,
		TargetState:      "done",
		Sections:         map[string]string{"Result": "Shipped", "Evidence": "Tests passed"},
	}, nil)
	if err != nil || doneRec.Task.Owner != "alice" {
		t.Fatalf("done transition failed or lost owner: %+v %v", doneRec.Task, err)
	}
	reopened, err := docs.UpdateTask(TaskUpdateInput{
		ID:               doneRec.Task.ID,
		ExpectedState:    "done",
		ExpectedRevision: doneRec.Revision,
		TargetState:      "inbox",
	}, nil)
	if err != nil || reopened.Task.Owner != "" {
		t.Fatalf("reopen did not clear owner: %+v %v", reopened.Task, err)
	}

	// Verify only a single file exists for each task ID.
	for _, id := range []string{created.Task.ID, second.Task.ID} {
		count := 0
		for _, st := range States {
			if _, err := os.Stat(filepath.Join(dir, "tasks", st, id+".md")); err == nil {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("expected exactly 1 file for %s, found %d", id, count)
		}
	}
}

func createTaskWithBusyDeadline(docs *Documents, input TaskCreateInput, timeout time.Duration) (TaskRecord, int, error) {
	deadline := time.Now().Add(timeout)
	retries := 0
	for {
		rec, err := docs.CreateTask(input, nil)
		if err == nil {
			return rec, retries, nil
		}
		if !errors.Is(err, ErrBusy) {
			return TaskRecord{}, retries, err
		}
		retries++
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return TaskRecord{}, retries, fmt.Errorf("lock-contention timeout after %v (%d ErrBusy retries): %w", timeout, retries, ErrBusy)
		}
		sleep := 5 * time.Millisecond
		if remaining < sleep {
			sleep = remaining
		}
		time.Sleep(sleep)
	}
}

func TestConcurrentAutoTaskIDsUnique(t *testing.T) {
	const workers = 12
	dir, docs := setupTaskWorkspace(t)
	var ready sync.WaitGroup
	var wg sync.WaitGroup
	start := make(chan struct{})
	ids := make(chan string, workers)

	ready.Add(workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			ready.Done()
			<-start
			rec, _, err := createTaskWithBusyDeadline(docs, TaskCreateInput{
				Title:  fmt.Sprintf("Concurrent %d", worker),
				Area:   "code",
				System: "demo",
			}, 5*time.Second)
			if err != nil {
				t.Errorf("worker %d failed: %v", worker, err)
				return
			}
			ids <- rec.Task.ID
		}(i)
	}
	ready.Wait()
	close(start)
	wg.Wait()
	close(ids)

	seen := map[string]bool{}
	for id := range ids {
		if !strings.HasPrefix(id, "tsk-") || !slug.MatchString(id) {
			t.Fatalf("invalid generated task ID: %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate concurrent ID: %s", id)
		}
		seen[id] = true
	}
	if len(seen) != workers {
		t.Fatalf("expected %d unique IDs, got %d", workers, len(seen))
	}

	entries, err := os.ReadDir(filepath.Join(dir, "tasks", "inbox"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != workers {
		t.Fatalf("expected %d task files in inbox, found %d", workers, len(entries))
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".md") {
			t.Fatalf("unexpected non-markdown file in inbox: %q", name)
		}
		id := strings.TrimSuffix(name, ".md")
		if !seen[id] {
			t.Fatalf("inbox file %q does not match any returned worker ID", name)
		}
		rec, err := docs.ReadTask(id)
		if err != nil || rec.Task.ID != id {
			t.Fatalf("could not read created task %s: %v", id, err)
		}
	}
}

func TestCreateTaskHeldLockBlocksAndBoundsRetry(t *testing.T) {
	dir, docs := setupTaskWorkspace(t)
	held, err := acquireLock(docs.LockFile)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseLock(held)

	// Direct CreateTask immediately rejects with ErrBusy while workspace lock is held.
	if _, err := docs.CreateTask(TaskCreateInput{Title: "Blocked", Area: "code", System: "demo"}, nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy under held workspace lock, got %v", err)
	}

	// Bounded retry helper exits promptly on lock timeout and creates zero files.
	start := time.Now()
	_, retries, err := createTaskWithBusyDeadline(docs, TaskCreateInput{Title: "Bounded", Area: "code", System: "demo"}, 40*time.Millisecond)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), "lock-contention timeout") {
		t.Fatalf("expected bounded ErrBusy timeout error, got %v", err)
	}
	if retries == 0 || elapsed > time.Second {
		t.Fatalf("unexpected retry behavior: retries=%d elapsed=%v", retries, elapsed)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "tasks", "inbox"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("blocked creates left unexpected files: %v %d", err, len(entries))
	}
}

func TestPublishTasksPreservesUnrelatedDraftsAndRecoversRejectedPush(t *testing.T) {
	dir, docs := setupTaskWorkspace(t)
	git := func(repo string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Base\n"), 0644); err != nil {
		t.Fatal(err)
	}
	git(dir, "init", "-q", "-b", "main")
	git(dir, "config", "user.name", "Test")
	git(dir, "config", "user.email", "test@example.invalid")
	git(dir, "config", "commit.gpgsign", "false")
	git(dir, "add", ".")
	git(dir, "commit", "-qm", "initial")

	bare := filepath.Join(t.TempDir(), "origin.git")
	git(dir, "clone", "--bare", "-q", dir, bare)

	pub, err := NewPublished(t.Context(), bare, "main")
	if err != nil {
		t.Fatal(err)
	}

	// Unrelated local draft in README.md must stay unstaged and preserved.
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Unrelated draft\n"), 0644); err != nil {
		t.Fatal(err)
	}
	rec, err := docs.CreateTask(TaskCreateInput{Title: "Publish me", Area: "code", System: "demo"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	st := docs.PublishStatus(t.Context(), pub)
	if st.PendingCount != 1 || !st.UnrelatedEdits || st.CheckoutBehind {
		t.Fatalf("unexpected publish status: %+v", st)
	}

	res, err := docs.PublishTasks(t.Context(), pub, "alice", "alice@example.invalid", "publish task", nil)
	if err != nil || res.Commit == "" {
		t.Fatalf("publish failed: %v", err)
	}
	// Published snapshot now contains the task while README.md keeps the unrelated draft.
	snap, err := pub.Read(t.Context())
	if err != nil || len(snap.Tasks) != 1 || snap.Tasks[0].ID != rec.Task.ID {
		t.Fatalf("published snapshot missing task: %+v %v", snap.Tasks, err)
	}
	readmeBytes, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	if string(readmeBytes) != "# Unrelated draft\n" {
		t.Fatalf("unrelated draft altered: %q", string(readmeBytes))
	}

	// Advance bare repo from another clone to simulate a rejected push.
	other := filepath.Join(t.TempDir(), "other")
	git(dir, "clone", "-q", bare, other)
	git(other, "config", "user.name", "Other")
	git(other, "config", "user.email", "other@example.invalid")
	git(other, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(other, "README.md"), []byte("# Remote change\n"), 0644); err != nil {
		t.Fatal(err)
	}
	git(other, "add", "README.md")
	git(other, "commit", "-qm", "remote advance")
	git(other, "push", "-q", "origin", "main")

	if _, err := docs.UpdateTask(TaskUpdateInput{
		ID: rec.Task.ID, ExpectedState: "inbox", ExpectedRevision: rec.Revision, Title: ptr("Local edit during divergence"),
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := docs.PublishTasks(t.Context(), pub, "alice", "alice@example.invalid", "should reject", nil); !errors.Is(err, ErrPublishConflict) {
		t.Fatalf("expected ErrPublishConflict on diverged branch, got %v", err)
	}
	// Local task edit and unrelated draft must still be preserved on disk.
	afterTask, err := docs.ReadTask(rec.Task.ID)
	if err != nil || afterTask.Task.Title != "Local edit during divergence" {
		t.Fatalf("local task edit lost after rejected push: %+v %v", afterTask.Task, err)
	}
	readmeBytes, _ = os.ReadFile(filepath.Join(dir, "README.md"))
	if string(readmeBytes) != "# Unrelated draft\n" {
		t.Fatalf("unrelated draft lost after rejected push")
	}
}

func TestPublishRollbackPreservesStagedAndUnstagedWork(t *testing.T) {
	dir, docs := setupTaskWorkspace(t)
	gitOut := func(repo string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".projengine.lock\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# HEAD version\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitOut(dir, "init", "-q", "-b", "main")
	gitOut(dir, "config", "user.name", "Test")
	gitOut(dir, "config", "user.email", "test@example.invalid")
	gitOut(dir, "config", "commit.gpgsign", "false")
	gitOut(dir, "add", ".")
	gitOut(dir, "commit", "-qm", "initial")

	bare := filepath.Join(t.TempDir(), "origin.git")
	gitOut(dir, "clone", "--bare", "-q", dir, bare)

	pub, err := NewPublished(t.Context(), bare, "main")
	if err != nil {
		t.Fatal(err)
	}

	// Three distinct README versions: HEAD ("# HEAD version"), index ("# Staged version"), working tree ("# Working version").
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Staged version\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitOut(dir, "add", "README.md")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Working version\n"), 0644); err != nil {
		t.Fatal(err)
	}

	rec, err := docs.CreateTask(TaskCreateInput{
		Title: "Rollback fixture", Area: "code", System: "alpha",
		Sections: map[string]string{"Outcome": "Keep staged work safe", "Approach": "Isolated index", "Completion checks": "Verify index blobs"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	recordState := func() (branch, head, indexStage, stagedReadme, workingReadme, remoteRef string) {
		branch = gitOut(dir, "symbolic-ref", "HEAD")
		head = gitOut(dir, "rev-parse", "HEAD")
		indexStage = gitOut(dir, "ls-files", "--stage")
		stagedReadme = gitOut(dir, "show", ":README.md")
		b, _ := os.ReadFile(filepath.Join(dir, "README.md"))
		workingReadme = string(b)
		remoteRef = gitOut(bare, "rev-parse", "refs/heads/main")
		return
	}

	origBranch, origHead, origStage, origStagedReadme, origWorkingReadme, origRemote := recordState()
	if origStagedReadme != "# Staged version" || origWorkingReadme != "# Working version\n" {
		t.Fatalf("fixture setup wrong: staged=%q working=%q", origStagedReadme, origWorkingReadme)
	}

	// 1. Force a REAL post-commit push rejection via bare repo pre-receive hook.
	hookPath := filepath.Join(bare, "hooks", "pre-receive")
	if err := os.WriteFile(hookPath, []byte("#!/bin/sh\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := docs.PublishTasks(t.Context(), pub, "alice", "alice@example.invalid", "rejected push", nil); !errors.Is(err, ErrPublishConflict) {
		t.Fatalf("expected ErrPublishConflict on pre-receive rejection, got %v", err)
	}
	b2, h2, s2, sr2, wr2, r2 := recordState()
	if b2 != origBranch || h2 != origHead || s2 != origStage || sr2 != origStagedReadme || wr2 != origWorkingReadme || r2 != origRemote {
		t.Fatalf("post-commit push rejection mutated state!\nbranch: %q vs %q\nhead: %q vs %q\nstage: %q vs %q\nstagedReadme: %q vs %q\nworking: %q vs %q\nremote: %q vs %q",
			b2, origBranch, h2, origHead, s2, origStage, sr2, origStagedReadme, wr2, origWorkingReadme, r2, origRemote)
	}
	if st := docs.PublishStatus(t.Context(), pub); st.PendingCount != 1 {
		t.Fatalf("pending task lost after rejection: %+v", st)
	}

	// 2. Commit failure (unwritable .git/objects) leaves all state intact.
	if os.Geteuid() != 0 {
		objDir := filepath.Join(dir, ".git", "objects")
		if err := os.Chmod(objDir, 0555); err == nil {
			// Also protect existing fanout subdirs if any.
			_, commitErr := docs.PublishTasks(t.Context(), pub, "alice", "alice@example.invalid", "commit fail", nil)
			_ = os.Chmod(objDir, 0755)
			if commitErr == nil {
				t.Fatal("expected error when .git/objects is unwritable")
			}
			b3, h3, s3, sr3, wr3, r3 := recordState()
			if b3 != origBranch || h3 != origHead || s3 != origStage || sr3 != origStagedReadme || wr3 != origWorkingReadme || r3 != origRemote {
				t.Fatalf("commit failure mutated checkout state")
			}
		}
	}

	// 3. Remove the pre-receive rejection -> retry succeeds cleanly, publishes ONLY tasks/,
	// and preserves BOTH the staged README blob in index AND the unstaged working README!
	if err := os.Remove(hookPath); err != nil {
		t.Fatal(err)
	}
	res, err := docs.PublishTasks(t.Context(), pub, "alice", "alice@example.invalid", "clean publish", nil)
	if err != nil {
		t.Fatalf("retry after removing rejection failed: %v", err)
	}
	if gitOut(bare, "rev-parse", "refs/heads/main") != res.Commit {
		t.Fatal("remote ref did not advance to published commit")
	}
	if gitOut(dir, "rev-parse", "HEAD") != res.Commit {
		t.Fatal("checkout HEAD did not advance to published commit")
	}
	if gitOut(dir, "symbolic-ref", "HEAD") != origBranch {
		t.Fatal("checkout branch changed")
	}
	committedFiles := gitOut(bare, "show", "--name-only", "--pretty=format:", res.Commit)
	wantFile := "tasks/inbox/" + rec.Task.ID + ".md"
	if committedFiles != wantFile {
		t.Fatalf("remote commit included unexpected files: got %q, want %q", committedFiles, wantFile)
	}
	if got := gitOut(bare, "show", res.Commit+":README.md"); got != "# HEAD version" {
		t.Fatalf("remote README changed: %q", got)
	}
	if got := gitOut(dir, "show", ":README.md"); got != "# Staged version" {
		t.Fatalf("staged README blob lost on successful publish: %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "README.md")); string(b) != "# Working version\n" {
		t.Fatalf("working README lost on successful publish: %q", string(b))
	}
	if st := docs.PublishStatus(t.Context(), pub); st.PendingCount != 0 {
		t.Fatalf("expected 0 pending tasks after clean publish, got %+v", st)
	}
}
