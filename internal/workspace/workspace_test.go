package workspace

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func fixture(id string) string {
	return "---\nid: \"" + id + "\"\ntitle: \"A live task\"\narea: \"code\"\nsystem: \"demo\"\nowner: \"alex\"\ncreated: \"2026-12-13\"\nupdated: \"2026-12-13\"\n---\n" + "## Outcome\nShip it\n## Context\nContext\n## Scope\nScope\n## Approach\nBuild\n## Completion checks\nVerify\n## Handoff\n<!-- hidden -->\nWorking\n## Result\n\n## Evidence\n"
}
func workspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, s := range States {
		if err := os.MkdirAll(filepath.Join(dir, "tasks", s), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
func TestReadAndFollow(t *testing.T) {
	dir := workspace(t)
	name := filepath.Join(dir, "tasks", "active", "live.md")
	if err := os.WriteFile(name, []byte(fixture("live")), 0600); err != nil {
		t.Fatal(err)
	}
	w := NewWatcher(dir)
	w.Refresh(context.Background())
	first := w.Snapshot()
	if !first.Available || len(first.Tasks) != 1 || first.Tasks[0].Sections["Handoff"] != "Working" {
		t.Fatalf("bad snapshot: %+v", first)
	}
	if err := os.Rename(name, filepath.Join(dir, "tasks", "done", "live.md")); err != nil {
		t.Fatal(err)
	}
	w.Refresh(context.Background())
	second := w.Snapshot()
	if second.Tasks[0].State != "done" || first.Revision == second.Revision {
		t.Fatal("move was not followed")
	}
	if err := os.RemoveAll(filepath.Join(dir, "tasks")); err != nil {
		t.Fatal(err)
	}
	w.Refresh(context.Background())
	last := w.Snapshot()
	if last.Available || len(last.Tasks) != 1 || !last.LastSuccess.Equal(second.LastSuccess) {
		t.Fatal("last good snapshot was lost")
	}
}
func TestRejectMalformedAndSymlink(t *testing.T) {
	dir := workspace(t)
	outside := filepath.Join(t.TempDir(), "private.md")
	os.WriteFile(outside, []byte(fixture("secret")), 0600)
	if err := os.Symlink(outside, filepath.Join(dir, "tasks", "ready", "secret.md")); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "tasks", "ready", "bad.md"), []byte("bad"), 0600)
	snap, err := Read(dir)
	if err != nil || len(snap.Tasks) != 0 || len(snap.Warnings) != 2 {
		t.Fatalf("unexpected result: %+v %v", snap, err)
	}
	for _, bad := range []string{strings.Replace(fixture("live"), "owner: \"alex\"", "owner: null", 1), strings.Replace(fixture("live"), "created: \"2026-12-13\"", "created: \"invalid\"", 1), fixture("wrong")} {
		if _, err := Parse([]byte(bad), "active", "live.md"); err == nil {
			t.Fatal("accepted invalid task")
		}
	}
}

func TestMissingStagesAreEmpty(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "tasks", "active")
	if err := os.MkdirAll(active, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(active, "live.md"), []byte(fixture("live")), 0600); err != nil {
		t.Fatal(err)
	}
	snap, err := Read(dir)
	if err != nil || !snap.Available || len(snap.Tasks) != 1 || len(snap.Warnings) != 0 {
		t.Fatalf("missing empty stages reported an outage: %+v %v", snap, err)
	}
	if err := os.RemoveAll(active); err != nil {
		t.Fatal(err)
	}
	snap, err = Read(dir)
	if err != nil || !snap.Available || len(snap.Tasks) != 0 {
		t.Fatalf("empty task root reported an outage: %+v %v", snap, err)
	}
}

func TestInvalidStageIsNotAnEmptyQueue(t *testing.T) {
	for _, kind := range []string{"file", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			dir := workspace(t)
			ready := filepath.Join(dir, "tasks", "ready")
			if err := os.Remove(ready); err != nil {
				t.Fatal(err)
			}
			var err error
			if kind == "file" {
				err = os.WriteFile(ready, []byte("invalid"), 0600)
			} else {
				err = os.Symlink(t.TempDir(), ready)
			}
			if err != nil {
				t.Fatal(err)
			}
			if snap, err := Read(dir); err == nil || snap.Available {
				t.Fatal("invalid stage was treated as an empty queue")
			}
		})
	}
}

func TestWatcherConcurrentRefreshLocalAndPublished(t *testing.T) {
	gitRun := func(t *testing.T, repo string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	t.Run("local", func(t *testing.T) {
		dir := workspace(t)
		taskFile := filepath.Join(dir, "tasks", "active", "live.md")
		writeVer := func(v int) {
			content := strings.Replace(fixture("live"), "A live task", fmt.Sprintf("Task v%d", v), 1)
			tmp := taskFile + ".tmp"
			if err := os.WriteFile(tmp, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(tmp, taskFile); err != nil {
				t.Fatal(err)
			}
		}
		writeVer(0)
		gitRun(t, dir, "init", "-q", "-b", "main")
		gitRun(t, dir, "config", "user.name", "Test")
		gitRun(t, dir, "config", "user.email", "test@example.invalid")
		gitRun(t, dir, "config", "commit.gpgsign", "false")
		gitRun(t, dir, "add", ".")
		gitRun(t, dir, "commit", "-qm", "initial")

		w := NewWatcher(dir)
		var cbMu sync.Mutex
		var transitions [][2]string
		w.SetOnChange(func(prev, next Snapshot) {
			// Verify calling Snapshot() inside OnChange never deadlocks and matches next.
			cur := w.Snapshot()
			if cur.Revision != next.Revision {
				t.Errorf("Snapshot() inside OnChange returned %s, want %s", cur.Revision, next.Revision)
			}
			cbMu.Lock()
			transitions = append(transitions, [2]string{prev.Revision, next.Revision})
			cbMu.Unlock()
		})

		ctx := context.Background()
		w.Refresh(ctx)

		var wg sync.WaitGroup
		// Concurrent timer-like refreshes (including Git commit scan) + Snapshot readers.
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 6; j++ {
					w.Refresh(ctx)
					_ = w.Snapshot()
				}
			}()
		}
		// Sequential writes with immediate post-write refreshes overlapping the background scanners.
		wg.Add(1)
		go func() {
			defer wg.Done()
			for v := 1; v <= 6; v++ {
				writeVer(v)
				w.Refresh(ctx)
			}
		}()
		wg.Wait()

		// Final refresh must reflect the last write and transitions must form a contiguous chain.
		w.Refresh(ctx)
		final := w.Snapshot()
		if len(final.Tasks) != 1 || final.Tasks[0].Title != "Task v6" {
			t.Fatalf("final snapshot lost latest write: %+v", final.Tasks)
		}
		cbMu.Lock()
		defer cbMu.Unlock()
		if len(transitions) == 0 {
			t.Fatal("expected at least one OnChange transition")
		}
		for i := 1; i < len(transitions); i++ {
			if transitions[i][0] != transitions[i-1][1] {
				t.Fatalf("out-of-order transition %d: prev=%s != prior next=%s", i, transitions[i][0], transitions[i-1][1])
			}
		}
		if transitions[len(transitions)-1][1] != final.Revision {
			t.Fatalf("last transition %s != final revision %s", transitions[len(transitions)-1][1], final.Revision)
		}
	})

	t.Run("published", func(t *testing.T) {
		writer := workspace(t)
		taskFile := filepath.Join(writer, "tasks", "active", "live.md")
		writeAndPush := func(v int) string {
			content := strings.Replace(fixture("live"), "A live task", fmt.Sprintf("Published v%d", v), 1)
			if err := os.WriteFile(taskFile, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			gitRun(t, writer, "add", ".")
			gitRun(t, writer, "commit", "-qm", fmt.Sprintf("rev %d", v))
			return gitRun(t, writer, "rev-parse", "HEAD")
		}
		gitRun(t, writer, "init", "-q", "-b", "main")
		gitRun(t, writer, "config", "user.name", "Test")
		gitRun(t, writer, "config", "user.email", "test@example.invalid")
		gitRun(t, writer, "config", "commit.gpgsign", "false")
		writeAndPush(0)

		bare := filepath.Join(t.TempDir(), "origin.git")
		gitRun(t, writer, "clone", "--bare", "-q", writer, bare)
		gitRun(t, writer, "remote", "add", "origin", bare)

		pub, err := NewPublished(context.Background(), bare, "main")
		if err != nil {
			t.Fatal(err)
		}
		w := NewWatcher(writer)
		w.Published = pub

		var cbMu sync.Mutex
		var transitions [][2]string
		w.SetOnChange(func(prev, next Snapshot) {
			cur := w.Snapshot()
			if cur.Revision != next.Revision {
				t.Errorf("published OnChange Snapshot() mismatch: %s vs %s", cur.Revision, next.Revision)
			}
			cbMu.Lock()
			transitions = append(transitions, [2]string{prev.Revision, next.Revision})
			cbMu.Unlock()
		})

		ctx := context.Background()
		w.Refresh(ctx)

		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 6; j++ {
					w.Refresh(ctx)
					_, _ = pub.Read(ctx)
					_ = w.Snapshot()
				}
			}()
		}
		var lastCommit string
		wg.Add(1)
		go func() {
			defer wg.Done()
			for v := 1; v <= 3; v++ {
				lastCommit = writeAndPush(v)
				gitRun(t, writer, "push", "-q", "origin", "main")
				w.Refresh(ctx)
			}
		}()
		wg.Wait()

		w.Refresh(ctx)
		final := w.Snapshot()
		if final.PublishedCommit != lastCommit || len(final.Tasks) != 1 || final.Tasks[0].Title != "Published v3" {
			t.Fatalf("final published snapshot stale: commit=%s want=%s tasks=%+v", final.PublishedCommit, lastCommit, final.Tasks)
		}
		cbMu.Lock()
		defer cbMu.Unlock()
		for i := 1; i < len(transitions); i++ {
			if transitions[i][0] != transitions[i-1][1] {
				t.Fatalf("published out-of-order transition %d: prev=%s != prior next=%s", i, transitions[i][0], transitions[i-1][1])
			}
		}
	})
}
