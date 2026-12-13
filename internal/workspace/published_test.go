package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture git %v: %s: %v", args, out, err)
	}
	return strings.TrimSpace(string(out))
}

func putFixture(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func publishedFixture(t *testing.T) (writer, repo, checkout string, source *Published) {
	t.Helper()
	writer = t.TempDir()
	fixtureGit(t, writer, "init", "-q", "-b", "main")
	// Fixture commits use a fictional identity, independent of contributor keys.
	for key, value := range map[string]string{"user.name": "Test fixture", "user.email": "fixture@example.invalid", "commit.gpgsign": "false"} {
		fixtureGit(t, writer, "config", key, value)
	}
	putFixture(t, writer, "tasks/active/live.md", fixture("live"))
	putFixture(t, writer, "README.md", "# Working guidance\n")
	fixtureGit(t, writer, "add", ".")
	fixtureGit(t, writer, "commit", "-qm", "initial fixture")
	repo = filepath.Join(t.TempDir(), "origin.git")
	fixtureGit(t, writer, "clone", "--bare", writer, repo)
	fixtureGit(t, writer, "remote", "add", "origin", repo)
	checkout = filepath.Join(t.TempDir(), "checkout")
	fixtureGit(t, writer, "clone", repo, checkout)
	var err error
	source, err = NewPublished(context.Background(), repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	return
}

func publishFixture(t *testing.T, writer, message string) string {
	t.Helper()
	fixtureGit(t, writer, "add", "-A")
	fixtureGit(t, writer, "commit", "-qm", message)
	fixtureGit(t, writer, "push", "-q", "origin", "main")
	return fixtureGit(t, writer, "rev-parse", "HEAD")
}

func TestPublishedChangesIgnoreWriterLockAndPreserveDrafts(t *testing.T) {
	writer, repo, checkout, source := publishedFixture(t)
	ctx := context.Background()
	state := t.TempDir()
	lockPath := filepath.Join(state, "workspace.lock")
	lock, err := acquireLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseLock(lock)
	initialHead := fixtureGit(t, checkout, "rev-parse", "HEAD")
	putFixture(t, checkout, "README.md", "# Local human draft\n")
	status, _ := json.Marshal(map[string]any{"state": "busy", "checkedAt": time.Now()})
	putFixture(t, state, "sync.json", string(status))
	w := NewWatcher(checkout)
	w.Published, w.SyncStatusFile = source, filepath.Join(state, "sync.json")
	w.Refresh(ctx)
	first := w.Snapshot()
	if !first.Available || first.SyncState != "current" || first.CheckoutSyncState != "busy" || len(first.Warnings) != 0 {
		t.Fatalf("unexpected initial state: %+v", first)
	}
	putFixture(t, writer, "tasks/inbox/new.md", fixture("new"))
	putFixture(t, writer, "tasks/active/live.md", strings.ReplaceAll(fixture("live"), "Working", "Published handoff"))
	commit := publishFixture(t, writer, "publish changes")
	w.Refresh(ctx)
	snap := w.Snapshot()
	if !snap.Available || len(snap.Tasks) != 2 || snap.PublishedCommit != commit || snap.Revision == first.Revision || snap.Tasks[0].Sections["Handoff"] != "Published handoff" || snap.Commits[0].Subject != "publish changes" {
		t.Fatalf("push did not arrive: %+v", snap)
	}
	if fixtureGit(t, checkout, "rev-parse", "HEAD") != initialHead {
		t.Fatal("reader changed checkout")
	}
	local, _ := os.ReadFile(filepath.Join(checkout, "README.md"))
	if string(local) != "# Local human draft\n" {
		t.Fatal("reader changed draft")
	}
	docs := &Documents{Workspace: checkout, LockFile: lockPath, BackupDir: t.TempDir()}
	doc, err := docs.Read(ctx, "README.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := docs.Save(ctx, doc.Path, doc.Revision, "changed"); !errors.Is(err, ErrBusy) {
		t.Fatalf("editor bypassed lock: %v", err)
	}
	fixtureGit(t, writer, "rm", "tasks/active/live.md", "tasks/inbox/new.md")
	commit = publishFixture(t, writer, "empty task queue")
	w.Refresh(ctx)
	if snap = w.Snapshot(); !snap.Available || len(snap.Tasks) != 0 || snap.PublishedCommit != commit {
		t.Fatalf("deletions not followed: %+v", snap)
	}
	// Loss of the published ref must not silently fall back to stale local tasks.
	fixtureGit(t, repo, "update-ref", "-d", "refs/heads/main")
	w.Refresh(ctx)
	if snap = w.Snapshot(); snap.Available || snap.SyncState != "unavailable" || snap.PublishedCommit != commit || len(snap.Tasks) != 0 {
		t.Fatalf("outage lost last snapshot: %+v", snap)
	}
	fixtureGit(t, repo, "update-ref", "refs/heads/main", commit)
	w.Refresh(ctx)
	if !w.Snapshot().Available || len(w.Snapshot().Warnings) != 0 {
		t.Fatal("source did not recover")
	}
}

func TestPublishedRejectsUnsafeEntriesAndConfiguration(t *testing.T) {
	writer, repo, _, source := publishedFixture(t)
	ctx := context.Background()
	if _, err := source.git(ctx, 1, "", "rev-parse", "--is-bare-repository"); err == nil {
		t.Fatal("Git subprocess bypassed output limit")
	}
	if _, err := NewPublished(ctx, writer, "main"); err == nil {
		t.Fatal("accepted non-bare source")
	}
	if _, err := NewPublished(ctx, repo, "main~1"); err == nil {
		t.Fatal("accepted revision expression as branch")
	}
	if err := os.Symlink("../../../README.md", filepath.Join(writer, "tasks/active/link.md")); err != nil {
		t.Fatal(err)
	}
	putFixture(t, writer, "tasks/active/oversize.md", strings.Repeat("x", maxTaskBytes+1))
	putFixture(t, writer, "tasks/active/invalid.md", "malformed task")
	publishFixture(t, writer, "unsafe fixture entries")
	snap, err := source.Read(ctx)
	if err != nil || len(snap.Tasks) != 1 || len(snap.Warnings) != 3 {
		t.Fatalf("unsafe entries accepted: %+v %v", snap, err)
	}
	fixtureGit(t, writer, "rm", "-r", "tasks/active")
	if err := os.MkdirAll(filepath.Join(writer, "tasks"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../README.md", filepath.Join(writer, "tasks/active")); err != nil {
		t.Fatal(err)
	}
	publishFixture(t, writer, "invalid task stage")
	if _, err := source.Read(ctx); err == nil {
		t.Fatal("accepted symlink task stage")
	}
}

func TestPublishedPinsBlobsAndActivityToOneCommit(t *testing.T) {
	writer, repo, _, source := publishedFixture(t)
	ctx := context.Background()
	// A replacement object must not substitute task content or activity for the
	// published commit. Moving the branch must advance both together.
	original := fixtureGit(t, writer, "rev-parse", "HEAD")
	putFixture(t, writer, "tasks/active/live.md", strings.ReplaceAll(fixture("live"), "Working", "New version"))
	replacement := publishFixture(t, writer, "new fixture")
	fixtureGit(t, repo, "update-ref", "refs/heads/main", original)
	fixtureGit(t, repo, "replace", original, replacement)
	snap, err := source.Read(ctx)
	if err != nil || snap.PublishedCommit != original || snap.Tasks[0].Sections["Handoff"] != "Working" || snap.Commits[0].Subject != "initial fixture" {
		t.Fatalf("replacement changed published content: %+v %v", snap, err)
	}
	fixtureGit(t, repo, "update-ref", "refs/heads/main", replacement)
	snap, err = source.Read(ctx)
	if err != nil || snap.Tasks[0].Sections["Handoff"] != "New version" || snap.Commits[0].Subject != "new fixture" {
		t.Fatalf("new commit not followed: %+v %v", snap, err)
	}
}
