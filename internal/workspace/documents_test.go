package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func editorFixture(t *testing.T) *Documents {
	t.Helper()
	dir := workspace(t)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Original\n"), 0644)
	os.WriteFile(filepath.Join(dir, "secret.md"), []byte("not tracked"), 0600)
	os.WriteFile(filepath.Join(dir, "tasks", "active", "test.md"), []byte(fixture("test")), 0644)
	for _, args := range [][]string{{"init", "-q"}, {"add", "README.md", "tasks"}} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
	return &Documents{Workspace: dir, BackupDir: t.TempDir(), LockFile: filepath.Join(t.TempDir(), "workspace.lock")}
}
func TestDocumentSaveBackupAndConflict(t *testing.T) {
	d := editorFixture(t)
	ctx := context.Background()
	doc, err := d.Read(ctx, "README.md")
	if err != nil {
		t.Fatal(err)
	}
	saved, err := d.Save(ctx, doc.Path, doc.Revision, "# Edited\n")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Revision == doc.Revision {
		t.Fatal("revision unchanged")
	}
	backups, _ := os.ReadDir(d.BackupDir)
	if len(backups) != 1 {
		t.Fatal("backup missing")
	}
	b, _ := os.ReadFile(filepath.Join(d.BackupDir, backups[0].Name()))
	var backup struct{ Path, Content string }
	if json.Unmarshal(b, &backup) != nil || backup.Content != doc.Content || backup.Path != doc.Path {
		t.Fatal("backup is incorrect")
	}
	if _, err = d.Save(ctx, doc.Path, doc.Revision, "# Stale\n"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict: %v", err)
	}
	actual, _ := d.Read(ctx, doc.Path)
	if actual.Content != "# Edited\n" {
		t.Fatal("stale save replaced content")
	}
	info, _ := os.Stat(filepath.Join(d.Workspace, doc.Path))
	if info.Mode().Perm() != 0644 {
		t.Fatal("mode changed")
	}
}
func TestDocumentsRejectPathsAndBusyWriters(t *testing.T) {
	d := editorFixture(t)
	ctx := context.Background()
	for _, name := range []string{"../secret.md", "/etc/passwd", "secret.md", ".git/config", "tasks/../README.md"} {
		if _, err := d.Read(ctx, name); err == nil {
			t.Fatalf("allowed %s", name)
		}
	}
	outside := filepath.Join(t.TempDir(), "secret.md")
	os.WriteFile(outside, []byte("private"), 0600)
	os.Symlink(outside, filepath.Join(d.Workspace, "alias.md"))
	exec.Command("git", "-C", d.Workspace, "add", "alias.md").Run()
	if _, err := d.Read(ctx, "alias.md"); err == nil {
		t.Fatal("symlink allowed")
	}
	doc, _ := d.Read(ctx, "README.md")
	for _, lockPath := range []string{d.LockFile, filepath.Join(d.Workspace, ".projengine.lock")} {
		lock, err := acquireLock(lockPath)
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.Save(ctx, doc.Path, doc.Revision, "changed")
		releaseLock(lock)
		if !errors.Is(err, ErrBusy) {
			t.Fatalf("lock not respected: %v", err)
		}
	}
}

func TestAgentRecordsStayReadableButCannotBeSaved(t *testing.T) {
	d := editorFixture(t)
	ctx := context.Background()
	for _, name := range []string{"HANDOFF.md", "history/project.md", "systems/server.md", "runbooks/incident.md", ".agents/skills/tool/SKILL.md", "notes.md"} {
		os.MkdirAll(filepath.Dir(filepath.Join(d.Workspace, name)), 0700)
		os.WriteFile(filepath.Join(d.Workspace, name), []byte("# Agent record\n"), 0644)
		if err := exec.Command("git", "-C", d.Workspace, "add", "--", name).Run(); err != nil {
			t.Fatal(err)
		}
	}
	list, err := d.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range list {
		if doc.Path == "README.md" {
			if !doc.Editable || doc.Section != GuidanceSection {
				t.Fatal("overview not editable")
			}
			continue
		}
		current, err := d.Read(ctx, doc.Path)
		if err != nil {
			t.Fatal(err)
		}
		if current.Editable || current.Section != RecordsSection {
			t.Fatalf("record editable: %s", doc.Path)
		}
		if _, err := d.Save(ctx, current.Path, current.Revision, "changed"); !errors.Is(err, ErrReadOnly) {
			t.Fatalf("save not denied for %s: %v", doc.Path, err)
		}
		after, _ := d.Read(ctx, doc.Path)
		if after.Content != current.Content {
			t.Fatalf("record changed: %s", doc.Path)
		}
	}
	backups, _ := os.ReadDir(d.BackupDir)
	if len(backups) != 0 {
		t.Fatal("denied saves created backups")
	}
}
func TestGuidanceIncludesOnlyCanonicalInputsAndRules(t *testing.T) {
	for _, name := range []string{"preferences.md", "AGENTS.md", "START_HERE.md", "README.md", "workflows/capture.md", "workflows/execute.md", "workflows/verify.md", "runbooks/git-sync.md", "templates/task.md"} {
		doc := DescribeDocument(name)
		if !doc.Editable || doc.Section != GuidanceSection || doc.Summary == "" {
			t.Fatalf("guidance missing: %s", name)
		}
	}
	for _, name := range []string{"history/AGENTS.md", "tasks/done/AGENTS.md", "HANDOFF.md", "workflows/generated.md", "rules-from-agent.md"} {
		if DescribeDocument(name).Editable {
			t.Fatalf("unexpected editable file: %s", name)
		}
	}
}

func TestAdditionalGuidanceAndExistingQueueLock(t *testing.T) {
	d := editorFixture(t)
	ctx := context.Background()
	name := "TEAM_RULES.md"
	os.WriteFile(filepath.Join(d.Workspace, name), []byte("# Team rules\n"), 0644)
	if err := exec.Command("git", "-C", d.Workspace, "add", name).Run(); err != nil {
		t.Fatal(err)
	}
	doc, err := d.Read(ctx, name)
	if err != nil || doc.Editable {
		t.Fatal("unknown guidance was editable by default")
	}
	d.ExtraGuidance = []string{name, "tasks/active/test.md"}
	d.QueueLockFile = filepath.Join(t.TempDir(), "existing.lock")
	doc, err = d.Read(ctx, name)
	if err != nil || !doc.Editable || d.Describe("tasks/active/test.md").Editable {
		t.Fatal("guidance policy incorrect")
	}
	lock, err := acquireLock(d.QueueLockFile)
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Save(ctx, name, doc.Revision, "# Edited rules\n")
	releaseLock(lock)
	if !errors.Is(err, ErrBusy) {
		t.Fatal("existing queue lock ignored")
	}
	if _, err = d.Save(ctx, name, doc.Revision, "# Edited rules\n"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(d.Workspace, ".projengine.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected default queue lock")
	}
	for _, invalid := range []string{"../rules.md", "tasks/active/test.md", "/rules.md", "rules.txt", ".git/rules.md"} {
		if ValidateGuidanceFile(invalid) == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
}
