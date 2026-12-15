package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func graphTask(t *testing.T, id, state string) Task {
	t.Helper()
	v, err := Parse([]byte(fixture(id)), state, id+".md")
	if err != nil {
		t.Fatal(err)
	}
	v.Sections["Result"] = "complete"
	v.Sections["Evidence"] = "checked"
	return v
}

func TestClaimAndReopen(t *testing.T) {
	guide, search := graphTask(t, "guide", "ready"), graphTask(t, "search", "done")
	guide.BlockedBy = []string{"search"}
	active := guide
	active.State = "active"
	if err := validateEdit([]Task{guide, search}, guide, active); err != nil {
		t.Fatal(err)
	}
	reopened := search
	reopened.State = "inbox"
	if err := validateEdit([]Task{active, search}, search, reopened); err != nil {
		t.Fatal(err)
	}
	if err := validateEdit([]Task{guide, reopened}, guide, active); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "search") {
		t.Fatalf("stale claim: %v", err)
	}
	active.UnblockOwner, active.UnblockAction = "alex", "check"
	guide.UnblockOwner, guide.UnblockAction = "alex", "check"
	if err := validateEdit([]Task{active, reopened}, active, guide); err != nil {
		t.Fatal(err)
	}
	if err := validateEdit([]Task{guide, search}, guide, active); err == nil {
		t.Fatal("claimed while waiting")
	}
	closed := active
	closed.State = "done"
	if err := validateEdit([]Task{active, search}, active, closed); err == nil {
		t.Fatal("closed while waiting")
	}
}

func TestGraphBoundaries(t *testing.T) {
	a, b := graphTask(t, "a", "ready"), graphTask(t, "b", "inbox")
	for _, parent := range []bool{true, false} {
		link := func(task Task, id string) Task {
			if parent {
				task.Parent = id
			} else {
				task.BlockedBy = []string{id}
			}
			return task
		}
		linked := link(a, b.ID)
		tasks := []Task{linked, b}
		for _, next := range []Task{link(b, "a"), link(b, "b")} {
			if err := validateEdit(tasks, b, next); err == nil {
				t.Fatal("accepted cycle")
			}
		}
		other := b
		other.System = "else"
		missing := validateEdit([]Task{a}, a, linked)
		hidden := validateEdit([]Task{a, other}, a, linked)
		if missing == nil || hidden == nil || missing.Error() != hidden.Error() {
			t.Fatal("link leaked project")
		}
		if err := validateEdit(tasks, b, other); err == nil {
			t.Fatal("moved linked target")
		}
		moved := linked
		moved.System = "else"
		if err := validateCandidate(IndexTasks(tasks), IndexTasks([]Task{moved, other})); err == nil {
			t.Fatal("moved both linked tasks")
		}
	}
	a.Parent = "b"
	active := a
	active.State = "active"
	if err := validateEdit([]Task{a, b}, a, active); err != nil {
		t.Fatalf("parent blocked claim: %v", err)
	}
}

func TestRejectInvalidPendingTree(t *testing.T) {
	_, bare, dir, pub := publishedFixture(t)
	_, docs := setupTaskWorkspace(t)
	docs.Workspace = dir
	orig := fixtureGit(t, bare, "rev-parse", "main")
	for _, bad := range []struct{ path, extra string }{
		{"active", ""}, {"ready", "blocked_by: [\"absent\"]\n"}, {"done", "unblock_owner: \"alex\"\nunblock_action: \"check\"\n"},
	} {
		path := "tasks/" + bad.path + "/other.md"
		putFixture(t, dir, path, strings.Replace(fixture("other"), "---\n", "---\n"+bad.extra, 1))
		if _, err := docs.PublishTasks(t.Context(), pub, "tester", "test@example.invalid", "try invalid", nil); !errors.Is(err, ErrValidation) {
			t.Fatalf("accepted %s or wrong error: %v", path, err)
		}
		if got := fixtureGit(t, bare, "rev-parse", "main"); got != orig {
			t.Fatal("invalid tree reached remote")
		}
		if err := os.Remove(filepath.Join(dir, path)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPublishedPrerequisiteConflictLeavesNoDraft(t *testing.T) {
	writer, _, checkout, pub := publishedFixture(t)
	_, docs := setupTaskWorkspace(t)
	docs.Workspace = checkout
	docs.AutoPublishKey = "never-used"
	body := strings.ReplaceAll(fixture("guide"), "demo", "docs")
	putFixture(t, writer, "tasks/ready/guide.md", strings.Replace(body, "---\n", "---\nblocked_by: [\"search\"]\n", 1))
	prerequisite := strings.NewReplacer("demo", "docs", "## Result\n", "## Result\nOK\n", "## Evidence\n", "## Evidence\nOK\n").Replace(fixture("search"))
	putFixture(t, writer, "tasks/done/search.md", prerequisite)
	publishFixture(t, writer, "complete search")
	fixtureGit(t, checkout, "pull", "--ff-only")
	guide, err := docs.ReadTask("guide")
	if err != nil {
		t.Fatal(err)
	}
	// The folder changes, but neither file's bytes change.
	putFixture(t, writer, "tasks/inbox/search.md", prerequisite)
	fixtureGit(t, writer, "rm", "tasks/done/search.md")
	publishFixture(t, writer, "reopen search")
	input := TaskUpdateInput{ID: "guide", ExpectedState: "ready", ExpectedRevision: guide.Revision, TargetState: "active", ActorUsername: "alex", Publish: docs.AutoPublisher(t.Context(), pub, "alex", "alex@example.invalid", nil)}
	check := func() {
		t.Helper()
		if _, err := docs.UpdateTask(input, nil); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "search") {
			t.Fatalf("wrong error: %v", err)
		}
		if rec, err := docs.ReadTask("guide"); err != nil || rec.Path != guide.Path || rec.Raw != guide.Raw {
			t.Fatal("conflict left a local claim")
		}
	}
	check()
	fixtureGit(t, checkout, "pull", "--ff-only")
	// A local draft closing search cannot make the signed single-task claim valid.
	putFixture(t, checkout, "tasks/done/search.md", prerequisite)
	if err := os.Remove(filepath.Join(checkout, "tasks/inbox/search.md")); err != nil {
		t.Fatal(err)
	}
	check()
}
