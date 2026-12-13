package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(id string) string {
	return "---\nid: \"" + id + "\"\ntitle: \"A live task\"\narea: \"code\"\nsystem: \"follower\"\nowner: \"alex\"\ncreated: \"2026-12-13\"\nupdated: \"2026-12-13\"\n---\n" + "## Outcome\nShip it\n## Context\nContext\n## Scope\nScope\n## Approach\nBuild\n## Completion checks\nVerify\n## Handoff\n<!-- hidden -->\nWorking\n## Result\n\n## Evidence\n"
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
