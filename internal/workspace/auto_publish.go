package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Both callbacks run under the writer locks. Preflight errors leave no draft.
// A signing or push failure after a successful write is a separate warning.
type TaskPublisher struct {
	check func(old, next Task) error
	save  func(previousPath string, previous []byte, saved TaskRecord) (string, error)
}

// AutoPublisher selects only the task this request wrote. A pre-existing draft
// of that same task must be reviewed explicitly, even for an administrator.
func (d *Documents) AutoPublisher(ctx context.Context, pub *Published, name, email string, authorize PublishAuthorizer) *TaskPublisher {
	if pub == nil {
		return nil
	}
	publisher := &TaskPublisher{}
	publisher.check = func(old, next Task) error {
		claim := next.State == "active" && old.State != "active"
		// In manual mode ordinary drafts can be saved while waiting for sync.
		// Only claims must be valid against both snapshots before writing.
		if d.AutoPublishKey == "" && !claim {
			return nil
		}
		snap, err := pub.Read(ctx)
		if err != nil {
			return ErrPublishConflict
		}
		// A local draft of another task cannot satisfy a published prerequisite.
		// Check the latest published state even when checkout sync is waiting.
		if old.ID != "" {
			original, ok := IndexTasks(snap.Tasks)[old.ID]
			if !ok || original.Revision != old.Revision || original.State != old.State {
				if claim {
					return ErrPublishConflict
				}
				// Explicit local edits may build on a previous draft. The save
				// callback still refuses to auto-publish another writer's draft.
				return nil
			}
		}
		if err := validateEdit(snap.Tasks, old, next); err != nil {
			return err
		}
		head, err := runGit(ctx, d.Workspace, "rev-parse", "HEAD^{commit}")
		if err != nil || strings.TrimSpace(head) != snap.PublishedCommit {
			return ErrPublishConflict
		}
		return nil
	}
	if d.AutoPublishKey == "" {
		return publisher
	}
	publisher.save = func(previousPath string, previous []byte, saved TaskRecord) (string, error) {
		if pub == nil || d.DisablePublish || authorize == nil {
			return "", ErrPublishDisabled
		}
		if previousPath != "" {
			original, err := runGitBytes(ctx, d.Workspace, "show", "--end-of-options", "HEAD:"+previousPath)
			if err != nil || !bytes.Equal(original, previous) {
				return "", ErrPublishConflict
			}
		}
		st := d.PublishStatus(ctx, pub)
		for _, change := range st.Changes {
			if change.ID != saved.Task.ID {
				continue
			}
			if change.Unknown || change.IsDelete || change.IsCreate != (previousPath == "") {
				return "", ErrPublishConflict
			}
			want := map[string]bool{saved.Path: true}
			message := "Create " + saved.Task.ID
			if previousPath != "" {
				want[previousPath] = true
				message = "Edit " + saved.Task.ID
				if previousPath != saved.Path {
					message = "Move " + saved.Task.ID + " to " + saved.State
				}
			}
			if len(change.Files) != len(want) {
				return "", ErrPublishConflict
			}
			for _, file := range change.Files {
				if !want[file] {
					return "", ErrPublishConflict
				}
			}
			st.Changes = []PendingTaskChange{change}
			st.PendingFiles = change.Files
			result, err := d.publishLocked(ctx, pub, name, email, message, authorize, st, &saved)
			return result.Commit, err
		}
		return "", ErrNothingToPublish
	}
	return publisher
}

func CheckPublishKey(key string) error {
	info, err := os.Lstat(key)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return errors.New("publication requires a private SSH key with mode 0600 or 0400")
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		return errors.New("publication requires ssh-keygen")
	}
	_, err = publishPublicKey(key)
	return err
}

func publishPublicKey(key string) (string, error) {
	b, err := os.ReadFile(key + ".pub")
	fields := strings.Fields(string(b))
	if err != nil || len(fields) < 2 || fields[0] != "ssh-ed25519" || bytes.ContainsAny(bytes.TrimSpace(b), "\r\n") {
		return "", errors.New("publication requires the matching .pub file for an Ed25519 key")
	}
	return fields[0] + " " + fields[1], nil
}

// Keep trust local to the operation. Never change the repository's usual
// signing identity or fall back to an unsigned commit if signing fails.
func (d *Documents) signTaskCommit(ctx context.Context, dir string, env []string, tree, parent, message string) (string, error) {
	key := d.AutoPublishKey
	if err := CheckPublishKey(key); err != nil {
		return "", err
	}
	public, err := publishPublicKey(key)
	if err != nil {
		return "", err
	}
	allowed := filepath.Join(dir, "allowed_signers")
	if err := os.WriteFile(allowed, []byte("projengine@projengine.local namespaces=\"git\" "+public+"\n"), 0600); err != nil {
		return "", errors.New("cannot prepare publication verification")
	}
	out, err := runGitEnv(ctx, d.Workspace, env, "-c", "gpg.format=ssh", "-c", "user.signingkey="+key, "commit-tree", "-S", tree, "-p", parent, "-m", message)
	signed := strings.TrimSpace(out)
	if err != nil || !objectID.MatchString(signed) {
		return "", errors.New("could not sign task commit")
	}
	if _, err := runGit(ctx, d.Workspace, "-c", "gpg.ssh.allowedSignersFile="+allowed, "verify-commit", signed); err != nil {
		return "", errors.New("could not verify task commit signature")
	}
	return signed, nil
}
