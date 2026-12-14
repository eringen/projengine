package workspace

import (
	"encoding/json"
	"errors"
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

func TestConcurrentAutoTaskIDsUnique(t *testing.T) {
	_, docs := setupTaskWorkspace(t)
	var wg sync.WaitGroup
	ids := make(chan string, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for retry := 0; retry < 20; retry++ {
				rec, err := docs.CreateTask(TaskCreateInput{Title: "Concurrent", Area: "code", System: "demo"}, nil)
				if errors.Is(err, ErrBusy) {
					time.Sleep(5 * time.Millisecond)
					continue
				}
				if err != nil {
					t.Errorf("create failed: %v", err)
					return
				}
				ids <- rec.Task.ID
				return
			}
			t.Errorf("timed out waiting for lock")
		}()
	}
	wg.Wait()
	close(ids)
	seen := map[string]bool{}
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate concurrent ID: %s", id)
		}
		seen[id] = true
	}
	if len(seen) != 12 {
		t.Fatalf("expected 12 unique IDs, got %d", len(seen))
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
