package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

var (
	ErrNothingToPublish = errors.New("no pending task changes to publish")
	ErrPublishConflict  = errors.New("published branch moved ahead; sync the workspace before publishing")
	ErrPublishDisabled  = errors.New("publishing requires a configured published repository and writable tasks")
)

type PublishStatus struct {
	PublishedMode  bool     `json:"publishedMode"`
	TasksWritable  bool     `json:"tasksWritable"`
	PendingFiles   []string `json:"pendingFiles"`
	PendingCount   int      `json:"pendingCount"`
	CheckoutBehind bool     `json:"checkoutBehind"`
	UnrelatedEdits bool     `json:"unrelatedEdits"`
}

type PublishResult struct {
	Commit string   `json:"commit"`
	Files  []string `json:"files"`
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

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (d *Documents) PublishStatus(ctx context.Context, published *Published) PublishStatus {
	st := PublishStatus{
		PublishedMode: published != nil,
		TasksWritable: d != nil && d.TasksWritable(),
		PendingFiles:  []string{},
	}
	if d == nil || published == nil {
		return st
	}
	out, err := runGit(ctx, d.Workspace, "status", "--porcelain=v1", "-uall")
	if err == nil {
		for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
			if len(line) < 4 {
				continue
			}
			file := strings.TrimSpace(line[3:])
			if idx := strings.Index(file, " -> "); idx >= 0 {
				file = file[idx+4:]
			}
			if strings.HasPrefix(file, "tasks/") {
				st.PendingFiles = append(st.PendingFiles, file)
			} else if file != ".projengine.lock" {
				st.UnrelatedEdits = true
			}
		}
		st.PendingCount = len(st.PendingFiles)
	}
	pubHead, err1 := runGit(ctx, published.repo, "rev-parse", "--verify", "--end-of-options", published.ref+"^{commit}")
	chkHead, err2 := runGit(ctx, d.Workspace, "rev-parse", "--verify", "HEAD^{commit}")
	if err1 == nil && err2 == nil && strings.TrimSpace(pubHead) != strings.TrimSpace(chkHead) {
		st.CheckoutBehind = true
	}
	return st
}

// PublishTasks stages and commits only pending changes under tasks/, preserving
// unrelated local drafts, and pushes cleanly to the published repository without
// force-pushing. If push is rejected, the temporary commit is rolled back via
// mixed reset so local task edits remain intact for recovery.
func (d *Documents) PublishTasks(ctx context.Context, published *Published, actorName, actorEmail, message string) (PublishResult, error) {
	if d == nil || published == nil || !d.TasksWritable() {
		return PublishResult{}, ErrPublishDisabled
	}
	unlock, err := d.acquireBothLocks()
	if err != nil {
		return PublishResult{}, err
	}
	defer unlock()

	st := d.PublishStatus(ctx, published)
	if st.PendingCount == 0 {
		return PublishResult{}, ErrNothingToPublish
	}
	if st.CheckoutBehind {
		return PublishResult{}, ErrPublishConflict
	}

	prevHeadOut, err := runGit(ctx, d.Workspace, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return PublishResult{}, errors.New("workspace checkout has no valid HEAD commit")
	}
	prevHead := strings.TrimSpace(prevHeadOut)

	if strings.TrimSpace(actorName) == "" {
		actorName = "ProjEngine"
	}
	if strings.TrimSpace(actorEmail) == "" {
		actorEmail = actorName + "@projengine.local"
	}
	if strings.TrimSpace(message) == "" {
		message = fmt.Sprintf("update %d task change(s)", st.PendingCount)
	}

	// Stage only tasks/ so unrelated drafts elsewhere in the checkout stay untouched.
	if out, err := runGit(ctx, d.Workspace, "add", "-A", "--", "tasks"); err != nil {
		return PublishResult{}, fmt.Errorf("stage task changes: %s", strings.TrimSpace(out))
	}
	if out, err := runGit(ctx, d.Workspace,
		"-c", "commit.gpgsign=false",
		"-c", "user.name="+actorName,
		"-c", "user.email="+actorEmail,
		"commit", "-m", message, "--", "tasks"); err != nil {
		_, _ = runGit(ctx, d.Workspace, "reset", "--mixed", "--", "tasks")
		return PublishResult{}, fmt.Errorf("commit task changes: %s", strings.TrimSpace(out))
	}

	newHeadOut, err := runGit(ctx, d.Workspace, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		_, _ = runGit(ctx, d.Workspace, "reset", "--mixed", prevHead)
		return PublishResult{}, errors.New("could not read created commit")
	}
	newHead := strings.TrimSpace(newHeadOut)

	if _, err := runGit(ctx, d.Workspace, "push", "--no-verify", published.repo, "HEAD:"+published.ref); err != nil {
		// Roll back only the unpushed commit; keep all local task edits and unrelated drafts.
		_, _ = runGit(ctx, d.Workspace, "reset", "--mixed", prevHead)
		return PublishResult{}, ErrPublishConflict
	}
	return PublishResult{Commit: newHead, Files: st.PendingFiles}, nil
}
