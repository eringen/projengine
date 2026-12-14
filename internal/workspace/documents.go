package workspace

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

var (
	ErrReadOnly = errors.New("This document is an agent record and is read-only here")
	ErrDocument = errors.New("Markdown file is unavailable or not tracked")
	ErrConflict = errors.New("This file changed since you opened it. Your draft was not saved; compare with the current file before trying again")
	ErrBusy     = errors.New("An agent or another editor holds the workspace lock. Your draft is kept; try saving after their work finishes")
)

type Document struct {
	Title, Summary, Section string
	Editable                bool
	order                   int
	Path                    string
	Group                   string
	Size                    int64
	Modified                time.Time
	Content                 string
	Revision                string
}

type Documents struct {
	Workspace, BackupDir, LockFile, QueueLockFile string
	ExtraGuidance                                 []string
	DisablePublish                                bool
	AutoPublishKey                                string
}

func safeMarkdown(name string) bool {
	if name == "" || strings.ContainsAny(name, "\\\x00\r\n") || path.IsAbs(name) || path.Clean(name) != name || !strings.HasSuffix(name, ".md") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." || part == ".git" || part == "" {
			return false
		}
	}
	return true
}

// Every component must be real: even in-workspace symlink aliases are excluded.
func regularPath(root *os.Root, name string) (os.FileInfo, error) {
	if !safeMarkdown(name) {
		return nil, ErrDocument
	}
	parts := strings.Split(name, "/")
	var info os.FileInfo
	for i := range parts {
		var err error
		info, err = root.Lstat(path.Join(parts[:i+1]...))
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil, ErrDocument
		}
		if i < len(parts)-1 && !info.IsDir() {
			return nil, ErrDocument
		}
	}
	if !info.Mode().IsRegular() || info.Size() > maxTaskBytes {
		return nil, ErrDocument
	}
	return info, nil
}

func (d *Documents) List(ctx context.Context) ([]Document, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "--no-pager", "-C", d.Workspace, "ls-files", "-z", "--", "*.md")
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	out := &limitedBuffer{}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return nil, errors.New("Cannot list tracked Markdown files")
	}
	root, err := os.OpenRoot(d.Workspace)
	if err != nil {
		return nil, ErrDocument
	}
	defer root.Close()
	docs := []Document{}
	for _, name := range strings.Split(out.data, "\x00") {
		if name == "" {
			continue
		}
		info, err := regularPath(root, name)
		if err != nil {
			continue
		}
		doc := d.Describe(name)
		doc.Size = info.Size()
		doc.Modified = info.ModTime()
		docs = append(docs, doc)
		if len(docs) > 5000 {
			return nil, errors.New("Too many Markdown files")
		}
	}
	sort.Slice(docs, func(i, j int) bool {
		a, b := docs[i], docs[j]
		if a.order != b.order {
			return a.order < b.order
		}
		if a.Group != b.Group {
			return a.Group < b.Group
		}
		return a.Path < b.Path
	})
	return docs, nil
}

func (d *Documents) Read(ctx context.Context, name string) (Document, error) {
	if !safeMarkdown(name) {
		return Document{}, ErrDocument
	}
	docs, err := d.List(ctx)
	if err != nil {
		return Document{}, err
	}
	var doc Document
	found := false
	for _, item := range docs {
		if item.Path == name {
			doc = item
			found = true
			break
		}
	}
	if !found {
		return doc, ErrDocument
	}
	root, err := os.OpenRoot(d.Workspace)
	if err != nil {
		return doc, ErrDocument
	}
	defer root.Close()
	if _, err = regularPath(root, name); err != nil {
		return doc, err
	}
	file, err := root.Open(name)
	if err != nil {
		return doc, ErrDocument
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, maxTaskBytes+1))
	if err != nil || len(b) > maxTaskBytes || !utf8.Valid(b) || strings.ContainsRune(string(b), 0) {
		return doc, ErrDocument
	}
	doc.Content = string(b)
	doc.Revision = revision(b)
	return doc, nil
}
func revision(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }

func acquireLock(name string) (*os.File, error) {
	// Callers provision lock directories; never create arbitrary parents during a save.
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("Workspace lock is unavailable")
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, ErrBusy
	}
	return f, nil
}
func releaseLock(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }

func validateContent(content string) error {
	if len(content) > maxTaskBytes || !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return errors.New("Use UTF-8 Markdown up to 1 MiB")
	}
	return nil
}

// Save only replaces existing tracked human guidance and rules. It never commits, pushes, runs
// hooks, moves tasks, or starts an agent. Both workspace and queue locks are held.
func (d *Documents) Save(ctx context.Context, name, expected, content string) (Document, error) {
	if !safeMarkdown(name) {
		return Document{}, ErrDocument
	}
	if !d.Describe(name).Editable {
		return Document{}, ErrReadOnly
	}
	if err := validateContent(content); err != nil {
		return Document{}, err
	}
	lock, err := acquireLock(d.LockFile)
	if err != nil {
		return Document{}, err
	}
	defer releaseLock(lock)
	queuePath := d.QueueLockFile
	if queuePath == "" {
		queuePath = filepath.Join(d.Workspace, ".projengine.lock")
	}
	queue, err := acquireLock(queuePath)
	if err != nil {
		return Document{}, err
	}
	defer releaseLock(queue)

	original, err := d.Read(ctx, name)
	if err != nil {
		return Document{}, err
	}
	if expected == "" || expected != original.Revision {
		return Document{}, ErrConflict
	}
	if content == original.Content {
		return original, nil
	}
	if err := ctx.Err(); err != nil {
		return Document{}, err
	}
	root, err := os.OpenRoot(d.Workspace)
	if err != nil {
		return Document{}, ErrDocument
	}
	defer root.Close()
	info, err := regularPath(root, name)
	if err != nil {
		return Document{}, err
	}
	var id [12]byte
	if _, err = rand.Read(id[:]); err != nil {
		return Document{}, err
	}
	suffix := hex.EncodeToString(id[:])
	// Backups sit outside the repository, are private, and are retained on errors.
	backupRoot, err := os.OpenRoot(d.BackupDir)
	if err != nil {
		return Document{}, errors.New("Backup storage is unavailable; nothing was saved")
	}
	defer backupRoot.Close()
	backupName := time.Now().UTC().Format("20060102T150405.000000000") + "-" + suffix + ".json"
	backup, err := backupRoot.OpenFile(backupName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Document{}, errors.New("Cannot create backup; nothing was saved")
	}
	backupData := struct{ Path, Revision, Content string }{name, original.Revision, original.Content}
	if err = writeBackup(backup, backupData); err != nil {
		return Document{}, errors.New("Cannot finish backup; nothing was saved")
	}
	temp := path.Join(path.Dir(name), ".projengine-"+suffix+".tmp")
	f, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Document{}, errors.New("Cannot create replacement file")
	}
	defer root.Remove(temp)
	_, err = f.WriteString(content)
	if err == nil {
		err = f.Chmod(info.Mode().Perm())
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return Document{}, errors.New("Cannot write replacement; original file retained")
	}
	// Re-check after preparing the backup to catch writers which ignore locks.
	current, err := d.Read(ctx, name)
	if err != nil {
		return Document{}, err
	}
	if current.Revision != expected {
		return Document{}, ErrConflict
	}
	if err = root.Rename(temp, name); err != nil {
		return Document{}, errors.New("Cannot replace Markdown file")
	}
	dir, err := root.Open(path.Dir(name))
	if err == nil {
		_ = dir.Sync()
		dir.Close()
	}
	original.Content = content
	original.Revision = revision([]byte(content))
	original.Modified = time.Now()
	original.Size = int64(len(content))
	return original, nil
}
