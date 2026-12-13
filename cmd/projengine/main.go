package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/eringen/projengine/internal/web"
	"github.com/eringen/projengine/internal/workspace"
)

func main() {
	source := flag.String("workspace", "./examples/workspace", "Markdown workspace to follow")
	publishedRepo := flag.String("published-repo", "", "Local bare Git repository for published task views; editor still uses workspace")
	publishedBranch := flag.String("published-branch", "main", "Branch to follow in the published repository")
	workspaceName := flag.String("workspace-name", "Workspace", "Display name for the workspace")
	showVersion := flag.Bool("version", false, "Print the version and exit")
	addr := flag.String("listen", "127.0.0.1:8092", "Private or loopback address")
	hosts := flag.String("hosts", "localhost,127.0.0.1", "Comma-separated allowed HTTP hostnames; listen IP is also allowed")
	publicOrigin := flag.String("public-origin", "", "HTTPS origin of a private reverse proxy; administration uses this origin and secure cookies")
	userHome, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	passwordFile := flag.String("admin-password-file", "", "Private admin password file; enables Markdown editing")
	sessionFile := flag.String("session-secret-file", "", "Private session signing secret file")
	backupDir := flag.String("backup-dir", filepath.Join(userHome, ".local/state/projengine/backups"), "Private backup directory outside Workspace")
	workspaceLock := flag.String("workspace-lock", filepath.Join(userHome, ".local/state/projengine/workspace.lock"), "Shared workspace lock")
	queueLock := flag.String("queue-lock", "", "Existing queue lock path; defaults to <workspace>/.projengine.lock")
	var extraGuidance []string
	flag.Func("extra-guidance", "Additional top-level guidance .md file; repeat for multiple files", func(name string) error {
		if err := workspace.ValidateGuidanceFile(name); err != nil {
			return err
		}
		extraGuidance = append(extraGuidance, name)
		return nil
	})
	syncStatus := flag.String("sync-status-file", "", "Optional status file from the separate Git sync service")
	flag.Parse()
	if *showVersion {
		fmt.Println("ProjEngine 0.1.3")
		return
	}
	host, err := web.ValidateAddress(*addr)
	if err != nil {
		log.Fatal(err)
	}
	path, err := filepath.Abs(*source)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	watcher := workspace.NewWatcher(path)
	watcher.SyncStatusFile = *syncStatus
	if *publishedRepo != "" {
		watcher.Published, err = workspace.NewPublished(ctx, *publishedRepo, *publishedBranch)
		if err != nil {
			log.Fatal(err)
		}
	}
	watcher.Refresh(ctx)
	if !watcher.Snapshot().Available {
		log.Fatal("Workspace source is unavailable: ", strings.Join(watcher.Snapshot().Warnings, "; "))
	}
	go watcher.Run(ctx, time.Second)
	allowed := []string{host}
	for _, h := range strings.Split(*hosts, ",") {
		if h = strings.TrimSpace(h); h != "" {
			allowed = append(allowed, h)
		}
	}
	cfg := web.Config{Addr: *addr, Hosts: allowed, WorkspaceName: *workspaceName, PublicOrigin: *publicOrigin}
	if *passwordFile != "" || *sessionFile != "" {
		cfg.AdminPassword, err = readSecret(*passwordFile)
		if err != nil {
			log.Fatal(err)
		}
		cfg.SessionSecret, err = readSecret(*sessionFile)
		if err != nil {
			log.Fatal(err)
		}
		backup, err := filepath.Abs(*backupDir)
		if err != nil {
			log.Fatal(err)
		}
		relative, err := filepath.Rel(path, backup)
		if err != nil || relative == "." || relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			log.Fatal("backups must be outside the Workspace checkout")
		}
		for _, dir := range []string{backup, filepath.Dir(*workspaceLock)} {
			if err := os.MkdirAll(dir, 0700); err != nil {
				log.Fatal(err)
			}
		}
		cfg.Documents = &workspace.Documents{Workspace: path, BackupDir: backup, LockFile: *workspaceLock, QueueLockFile: *queueLock, ExtraGuidance: extraGuidance}
	}
	app, err := web.New(cfg, watcher)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("ProjEngine listening on http://%s; following %s", *addr, path)
	if err := app.StartContext(ctx); err != nil {
		log.Fatal(err)
	}
}

func readSecret(name string) (string, error) {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 4096 {
		return "", fmt.Errorf("admin secret must be a private regular file (mode 600)")
	}
	b, err := os.ReadFile(name)
	if err != nil {
		return "", fmt.Errorf("cannot read admin secret file")
	}
	return strings.TrimSpace(string(b)), nil
}
