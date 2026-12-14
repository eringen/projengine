package workspace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestAutoPublishGuardsAndSignedRetry(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("requires OpenSSH")
	}
	_, bare, dir, pub := publishedFixture(t)
	key := filepath.Join(t.TempDir(), "web")
	for _, file := range []string{key, key + "-other"} {
		if err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", file).Run(); err != nil {
			t.Fatal(err)
		}
	}
	docs := &Documents{Workspace: dir, LockFile: filepath.Join(t.TempDir(), "workspace.lock"), BackupDir: t.TempDir(), AutoPublishKey: key}
	initial := fixtureGit(t, dir, "rev-parse", "HEAD")
	allow := func([]PendingTaskChange) error { return nil }
	save := func(title string, auth PublishAuthorizer) TaskRecord {
		t.Helper()
		r, err := docs.CreateTask(TaskCreateInput{Title: title, Area: "code", System: "demo", Publish: docs.AutoPublisher(t.Context(), pub, "Tester", "tester@example.invalid", auth)}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := docs.ReadTask(r.Task.ID); err != nil {
			t.Fatal(err)
		}
		return r
	}
	blocked := save("Permission revoked", func([]PendingTaskChange) error { return ErrPublishForbidden })
	if !errors.Is(blocked.PublishErr, ErrPublishForbidden) {
		t.Fatal(blocked.PublishErr)
	}
	changed, err := docs.UpdateTask(TaskUpdateInput{ID: blocked.Task.ID, ExpectedRevision: blocked.Revision, ExpectedState: blocked.State, Title: ptr("Different author"), Publish: docs.AutoPublisher(t.Context(), pub, "Another", "another@example.invalid", allow)}, nil)
	if err != nil || !errors.Is(changed.PublishErr, ErrPublishConflict) {
		t.Fatalf("co-opted an existing draft: %v %v", err, changed.PublishErr)
	}
	original, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	other, err := os.ReadFile(key + "-other.pub")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key+".pub", other, 0600); err != nil {
		t.Fatal(err)
	}
	if r := save("Wrong public key", allow); r.PublishErr == nil || r.PublishedCommit != "" {
		t.Fatal("unverified commit accepted")
	}
	if fixtureGit(t, bare, "rev-parse", "main") != initial || fixtureGit(t, dir, "rev-parse", "HEAD") != initial {
		t.Fatal("failed publish moved refs")
	}
	if err := os.WriteFile(key+".pub", original, 0600); err != nil {
		t.Fatal(err)
	}
	result, err := docs.PublishTasks(t.Context(), pub, "Tester", "tester@example.invalid", "Review drafts", allow)
	if err != nil || len(result.Files) != 2 {
		t.Fatalf("retry: %v %v", err, result)
	}
	putFixture(t, filepath.Dir(key), "allowed", "projengine@projengine.local "+string(original))
	fixtureGit(t, bare, "-c", "gpg.ssh.allowedSignersFile="+filepath.Join(filepath.Dir(key), "allowed"), "verify-commit", result.Commit)
	if st := docs.PublishStatus(t.Context(), pub); st.PendingCount != 0 || st.CheckoutBehind {
		t.Fatalf("after retry: %+v", st)
	}
}
