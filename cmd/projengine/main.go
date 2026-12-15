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

	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/web"
	"github.com/eringen/projengine/internal/workspace"
)

func main() {
	source := flag.String("workspace", "./examples/workspace", "Markdown workspace to follow")
	publishedRepo := flag.String("published-repo", "", "Local bare Git repository for published task views; editor still uses workspace")
	autoPublishKey := flag.String("auto-publish-key", "", "Automatically publish task saves with this private SSH signing key and its .pub file")
	apiTokens := flag.Bool("api-tokens", false, "Enable scoped personal API tokens")
	disablePublish := flag.Bool("disable-publish", false, "Keep local task editing but require external Git publication")
	publishedBranch := flag.String("published-branch", "main", "Branch to follow in the published repository")
	workspaceName := flag.String("workspace-name", "Workspace", "Display name for the workspace")
	showVersion := flag.Bool("version", false, "Print the version and exit")
	addr := flag.String("listen", "127.0.0.1:8092", "Private or loopback address")
	hosts := flag.String("hosts", "localhost,127.0.0.1", "Comma-separated allowed HTTP hostnames; listen IP is also allowed")
	publicOrigin := flag.String("public-origin", "", "HTTPS origin of a private reverse proxy; login and cookies use this origin")
	userHome, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	adminUser := flag.String("admin-user", "admin", "Bootstrap admin username when -admin-password-file is supplied")
	passwordFile := flag.String("admin-password-file", "", "Private bootstrap admin password file (mode 600)")
	sessionFile := flag.String("session-secret-file", "", "Private session signing secret file (mode 600)")
	authDB := flag.String("auth-db", filepath.Join(userHome, ".local/state/projengine/auth.db"), "Private SQLite database for users, teams, and sessions (outside workspace)")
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
		fmt.Println("ProjEngine 0.2.0")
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
	mustBeOutsideWorkspace := func(target, label string) string {
		abs, err := filepath.Abs(target)
		if err != nil {
			log.Fatal(err)
		}
		rel, err := filepath.Rel(path, abs)
		if err != nil || rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))) {
			log.Fatalf("%s must be outside the Workspace checkout", label)
		}
		return abs
	}
	if *autoPublishKey != "" {
		if *disablePublish || *publishedRepo == "" {
			log.Fatal("-auto-publish-key requires -published-repo and cannot be combined with -disable-publish")
		}
		*autoPublishKey = mustBeOutsideWorkspace(*autoPublishKey, "task signing key")
		if err := workspace.CheckPublishKey(*autoPublishKey); err != nil {
			log.Fatal(err)
		}
	}
	authDBPath := mustBeOutsideWorkspace(*authDB, "auth database")
	backup := mustBeOutsideWorkspace(*backupDir, "backups")
	lockPath := mustBeOutsideWorkspace(*workspaceLock, "workspace lock")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := auth.Open(authDBPath)
	if err != nil {
		log.Fatal("auth database: ", err)
	}
	defer store.Close()

	for _, dir := range []string{backup, filepath.Dir(lockPath)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			log.Fatal(err)
		}
	}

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
	allowed := []string{host}
	for _, h := range strings.Split(*hosts, ",") {
		if h = strings.TrimSpace(h); h != "" {
			allowed = append(allowed, h)
		}
	}
	cfg := web.Config{
		APITokens:     *apiTokens,
		Addr:          *addr,
		Hosts:         allowed,
		WorkspaceName: *workspaceName,
		PublicOrigin:  *publicOrigin,
		Auth:          store,
		Documents: &workspace.Documents{
			Workspace:      path,
			DisablePublish: *disablePublish,
			AutoPublishKey: *autoPublishKey,
			BackupDir:      backup,
			LockFile:       lockPath,
			QueueLockFile:  *queueLock,
			ExtraGuidance:  extraGuidance,
		},
	}
	if *passwordFile != "" || *sessionFile != "" {
		if *passwordFile != "" {
			cfg.AdminPassword, err = readSecret(*passwordFile)
			if err != nil {
				log.Fatal(err)
			}
			if _, err := store.EnsureBootstrapAdmin(ctx, *adminUser, cfg.AdminPassword); err != nil {
				log.Fatal("bootstrap admin: ", err)
			}
		}
		if *sessionFile != "" {
			cfg.SessionSecret, err = readSecret(*sessionFile)
			if err != nil {
				log.Fatal(err)
			}
		}
	}
	if count, err := store.UserCount(ctx); err != nil {
		log.Fatal("auth users: ", err)
	} else if count == 0 {
		log.Fatal("no ProjEngine users exist yet; run `python3 scripts/init-admin.py` and start with -admin-password-file and -session-secret-file to create the first admin")
	}
	app, err := web.New(cfg, watcher)
	if err != nil {
		log.Fatal(err)
	}
	go watcher.Run(ctx, time.Second)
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
