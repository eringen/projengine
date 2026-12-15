package workspace

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

var (
	ErrForbidden     = errors.New("you do not have permission to perform this task action")
	ErrValidation    = errors.New("task validation failed")
	ErrTasksReadOnly = errors.New("task files are mounted read-only in this workspace")
)

type ValidationError struct {
	Message string
}

func (e ValidationError) Error() string { return e.Message }
func (e ValidationError) Is(target error) bool {
	return target == ErrValidation
}

type TaskRecord struct {
	PublishedCommit string
	PublishErr      error
	Task            Task
	State           string
	Path            string
	Revision        string
	Raw             string
	RawSections     map[string]string
}

type TaskCreateInput struct {
	Publish       TaskPublisher
	Title         string
	Area          string
	System        string
	Sections      map[string]string
	ActorUsername string
}

type TaskUpdateInput struct {
	Publish          TaskPublisher
	ID               string
	ExpectedState    string
	ExpectedRevision string
	TargetState      string
	Title            *string
	Area             *string
	System           *string
	Owner            *string
	Sections         map[string]string
	ActorUsername    string
}

type TaskAuthCheck struct {
	Stored        Task
	TargetState   string
	TargetSystem  string
	TargetOwner   string
	IsMove        bool
	IsEdit        bool
	IsOwnerChange bool
}

type TaskAuthorizer func(check TaskAuthCheck) error

func GenerateTaskID() (string, error) {
	ms := uint64(time.Now().UnixMilli())
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	rnd := binary.BigEndian.Uint64(buf[:]) % 2176782336 // 36^6
	ts := strconv.FormatUint(ms, 36)
	rs := strconv.FormatUint(rnd, 36)
	for len(rs) < 6 {
		rs = "0" + rs
	}
	return "tsk-" + ts + rs, nil
}

func AllowedTransition(from, to string) bool {
	if from == to {
		return true
	}
	switch from {
	case "inbox":
		return to == "ready"
	case "ready":
		return to == "inbox" || to == "active"
	case "active":
		return to == "inbox" || to == "ready" || to == "done"
	case "done":
		return to == "inbox"
	default:
		return false
	}
}

func ValidState(state string) bool {
	for _, s := range States {
		if s == state {
			return true
		}
	}
	return false
}

func ValidateTaskWorkflow(task Task, activeTasks []Task) error {
	if !slug.MatchString(task.ID) {
		return ValidationError{"invalid task ID"}
	}
	if strings.TrimSpace(task.Title) == "" {
		return ValidationError{"title is required"}
	}
	if strings.TrimSpace(task.Area) == "" {
		return ValidationError{"area is required"}
	}
	if strings.TrimSpace(task.System) == "" || !slug.MatchString(task.System) {
		return ValidationError{"project/system must be a lowercase hyphenated slug"}
	}
	if _, err := time.Parse("2006-01-02", task.Created); err != nil {
		return ValidationError{"invalid created date"}
	}
	if _, err := time.Parse("2006-01-02", task.Updated); err != nil {
		return ValidationError{"invalid updated date"}
	}
	if task.Updated < task.Created {
		return ValidationError{"updated date precedes created date"}
	}
	if !ValidState(task.State) {
		return ValidationError{"invalid task state"}
	}
	if task.State == "ready" || task.State == "active" || task.State == "done" {
		for _, name := range []string{"Outcome", "Approach", "Completion checks"} {
			if strings.TrimSpace(task.Sections[name]) == "" {
				return ValidationError{fmt.Sprintf("fill %s before moving to %s", name, task.State)}
			}
		}
	}
	if task.State == "active" {
		if strings.TrimSpace(task.Owner) == "" {
			return ValidationError{"active tasks require an owner"}
		}
		for _, other := range activeTasks {
			if other.ID != task.ID && other.System == task.System {
				return ValidationError{fmt.Sprintf("project %s already has active task %s", task.System, other.ID)}
			}
		}
	}
	if task.State == "done" {
		for _, name := range []string{"Result", "Evidence"} {
			if strings.TrimSpace(task.Sections[name]) == "" {
				return ValidationError{fmt.Sprintf("fill %s before closing as done", name)}
			}
		}
	}
	return nil
}

type bodySegment struct {
	heading     string // trimmed heading text after "## ", empty for preamble
	headingLine string // exact original heading line including newline
	content     string // exact raw content until next "## " heading
}

func splitFrontmatterAndBody(raw string) (eol, fm, body string, err error) {
	eol = "\n"
	if strings.Contains(raw, "\r\n") {
		eol = "\r\n"
	}
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	parts := strings.SplitN(norm, "---\n", 3)
	if len(parts) != 3 || parts[0] != "" {
		return "", "", "", errors.New("missing frontmatter")
	}
	return eol, parts[1], parts[2], nil
}

func splitBodySegments(body string) []bodySegment {
	lines := strings.SplitAfter(body, "\n")
	segs := []bodySegment{}
	cur := bodySegment{}
	var buf strings.Builder
	flush := func() {
		cur.content = buf.String()
		segs = append(segs, cur)
		buf.Reset()
	}
	for _, line := range lines {
		if line == "" {
			continue
		}
		trimmed := strings.TrimRight(line, "\n")
		if strings.HasPrefix(trimmed, "## ") {
			if len(segs) > 0 || buf.Len() > 0 || cur.headingLine != "" {
				flush()
			}
			cur = bodySegment{
				heading:     strings.TrimSpace(strings.TrimPrefix(trimmed, "## ")),
				headingLine: line,
			}
			continue
		}
		buf.WriteString(line)
	}
	flush()
	return segs
}

func ExtractRawSections(raw []byte) map[string]string {
	_, _, body, err := splitFrontmatterAndBody(string(raw))
	if err != nil {
		return map[string]string{}
	}
	out := map[string]string{}
	for _, seg := range splitBodySegments(body) {
		if seg.heading == "" {
			continue
		}
		if _, exists := out[seg.heading]; !exists {
			out[seg.heading] = strings.Trim(seg.content, "\n")
		}
	}
	return out
}

// PatchTaskMarkdown surgically updates only changed frontmatter fields and changed
// standard sections, preserving comments, extra headings, and deliberate spacing.
func PatchTaskMarkdown(raw []byte, fieldUpdates map[string]any, sectionUpdates map[string]string, bumpDate bool, today string) ([]byte, bool, error) {
	eol, fm, body, err := splitFrontmatterAndBody(string(raw))
	if err != nil {
		return nil, false, err
	}
	fmLines := strings.SplitAfter(fm, "\n")
	changed := false
	createdVal := ""
	updatedVal := ""
	updatedIdx := -1

	seen := map[string]bool{}
	for i, line := range fmLines {
		if line == "" {
			continue
		}
		hasNL := strings.HasSuffix(line, "\n")
		stripped := strings.TrimSuffix(line, "\n")
		key, val, ok := strings.Cut(stripped, ":")
		if !ok {
			continue
		}
		seen[key] = true
		if slices.Contains(OptionalFields, key) {
			if next, ok := fieldUpdates[key]; ok {
				line, err := optionalLine(key, next, strings.TrimSpace(val))
				if err != nil {
					return nil, false, err
				}
				if line != nil {
					fmLines[i] = *line
					changed = true
				}
			}
			continue
		}
		var current string
		_ = json.Unmarshal([]byte(strings.TrimSpace(val)), &current)
		if key == "created" {
			createdVal = current
		}
		if key == "updated" {
			updatedVal = current
			updatedIdx = i
		}
		if next, want := fieldUpdates[key]; want && next != current {
			enc, err := json.Marshal(next)
			if err != nil {
				return nil, false, err
			}
			replacement := key + ": " + string(enc)
			if hasNL {
				replacement += "\n"
			}
			fmLines[i] = replacement
			changed = true
			if key == "updated" {
				updatedVal, _ = next.(string)
			}
		}
	}

	for _, key := range OptionalFields {
		if next, ok := fieldUpdates[key]; ok && !seen[key] {
			line, err := optionalLine(key, next, "")
			if err != nil {
				return nil, false, err
			}
			if line != nil {
				fmLines = append(fmLines, *line)
				changed = true
			}
		}
	}
	segs := splitBodySegments(body)
	seenSection := map[string]bool{}
	for i := range segs {
		h := segs[i].heading
		if h == "" || seenSection[h] {
			continue
		}
		seenSection[h] = true
		next, want := sectionUpdates[h]
		if !want {
			continue
		}
		nextNorm := strings.ReplaceAll(next, "\r\n", "\n")
		curTrim := strings.Trim(segs[i].content, "\n")
		nextTrim := strings.Trim(nextNorm, "\n")
		if nextTrim == curTrim {
			continue
		}
		changed = true
		isLast := i == len(segs)-1
		if nextTrim == "" {
			if isLast {
				segs[i].content = ""
			} else {
				segs[i].content = "\n"
			}
		} else {
			if isLast {
				segs[i].content = "\n" + nextTrim + "\n"
			} else {
				segs[i].content = "\n" + nextTrim + "\n\n"
			}
		}
	}

	if (changed || bumpDate) && updatedIdx >= 0 && today != "" {
		targetDate := today
		if createdVal != "" && targetDate < createdVal {
			targetDate = createdVal
		}
		if updatedVal != targetDate {
			hasNL := strings.HasSuffix(fmLines[updatedIdx], "\n")
			enc, _ := json.Marshal(targetDate)
			replacement := "updated: " + string(enc)
			if hasNL {
				replacement += "\n"
			}
			fmLines[updatedIdx] = replacement
			changed = true
		}
	}

	if !changed {
		return raw, false, nil
	}

	var out strings.Builder
	out.WriteString("---\n")
	for _, l := range fmLines {
		out.WriteString(l)
	}
	out.WriteString("---\n")
	for _, seg := range segs {
		out.WriteString(seg.headingLine)
		out.WriteString(seg.content)
	}
	result := out.String()
	if eol == "\r\n" {
		result = strings.ReplaceAll(result, "\n", "\r\n")
	}
	return []byte(result), true, nil
}

func probeDirWritable(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	return unix.Access(dir, unix.W_OK) == nil
}

func (d *Documents) TasksWritable() bool {
	if d == nil || d.Workspace == "" {
		return false
	}
	tasksDir := filepath.Join(d.Workspace, "tasks")
	if !probeDirWritable(tasksDir) {
		return false
	}
	for _, st := range States {
		sub := filepath.Join(tasksDir, st)
		if _, err := os.Lstat(sub); err == nil {
			if !probeDirWritable(sub) {
				return false
			}
		}
	}
	return true
}

func (d *Documents) acquireBothLocks() (func(), error) {
	lock, err := acquireLock(d.LockFile)
	if err != nil {
		return nil, err
	}
	queuePath := d.QueueLockFile
	if queuePath == "" {
		queuePath = filepath.Join(d.Workspace, ".projengine.lock")
	}
	queue, err := acquireLock(queuePath)
	if err != nil {
		releaseLock(lock)
		return nil, err
	}
	return func() {
		releaseLock(queue)
		releaseLock(lock)
	}, nil
}

func (d *Documents) findTaskFile(root *os.Root, id string) (state, relPath string, data []byte, err error) {
	if !slug.MatchString(id) {
		return "", "", nil, ErrDocument
	}
	var matches []struct {
		state, rel string
		data       []byte
	}
	for _, st := range States {
		rel := path.Join("tasks", st, id+".md")
		info, err := root.Lstat(rel)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", "", nil, ErrDocument
		}
		f, err := root.Open(rel)
		if err != nil {
			return "", "", nil, ErrDocument
		}
		b, err := io.ReadAll(io.LimitReader(f, maxTaskBytes+1))
		f.Close()
		if err != nil || len(b) > maxTaskBytes || !utf8.Valid(b) || strings.ContainsRune(string(b), 0) {
			return "", "", nil, ErrDocument
		}
		matches = append(matches, struct {
			state, rel string
			data       []byte
		}{st, rel, b})
	}
	if len(matches) == 0 {
		return "", "", nil, ErrDocument
	}
	if len(matches) > 1 {
		return "", "", nil, ErrConflict
	}
	return matches[0].state, matches[0].rel, matches[0].data, nil
}

func (d *Documents) listActiveTasks(root *os.Root) ([]Task, error) {
	dir := filepath.Join("tasks", "active")
	info, err := root.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.IsDir() {
		return nil, errors.New("tasks/active is unavailable")
	}
	f, err := root.Open(dir)
	if err != nil {
		return nil, err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return nil, err
	}
	out := []Task{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".md") || !e.Type().IsRegular() {
			continue
		}
		file, err := root.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(file, maxTaskBytes+1))
		file.Close()
		if err != nil || len(b) > maxTaskBytes {
			continue
		}
		if t, err := Parse(b, "active", e.Name()); err == nil {
			out = append(out, t)
		}
	}
	return out, nil
}

func (d *Documents) ReadTask(id string) (TaskRecord, error) {
	root, err := os.OpenRoot(d.Workspace)
	if err != nil {
		return TaskRecord{}, ErrDocument
	}
	defer root.Close()
	state, rel, data, err := d.findTaskFile(root, id)
	if err != nil {
		return TaskRecord{}, err
	}
	task, err := Parse(data, state, id+".md")
	if err != nil {
		return TaskRecord{}, err
	}
	return TaskRecord{
		Task:        task,
		State:       state,
		Path:        rel,
		Revision:    revision(data),
		Raw:         string(data),
		RawSections: ExtractRawSections(data),
	}, nil
}

func (d *Documents) writeTaskBackup(relPath, state, rev string, raw []byte, actor string) error {
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	suffix := strconv.FormatInt(time.Now().UTC().UnixNano(), 36) + "-" + fmt.Sprintf("%x", id[:6])
	backupRoot, err := os.OpenRoot(d.BackupDir)
	if err != nil {
		return errors.New("Backup storage is unavailable; nothing was saved")
	}
	defer backupRoot.Close()
	backupName := time.Now().UTC().Format("20060102T150405.000000000") + "-" + suffix + ".json"
	backup, err := backupRoot.OpenFile(backupName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("Cannot create backup; nothing was saved")
	}
	payload := struct{ Path, State, Revision, Actor, Content string }{relPath, state, rev, actor, string(raw)}
	if err = writeBackup(backup, payload); err != nil {
		return errors.New("Cannot finish backup; nothing was saved")
	}
	return nil
}

func renderNewTaskMarkdown(id, title, area, system, today string, sections map[string]string) ([]byte, error) {
	enc := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b)
	}
	var out strings.Builder
	out.WriteString("---\n")
	out.WriteString("id: " + enc(id) + "\n")
	out.WriteString("title: " + enc(title) + "\n")
	out.WriteString("area: " + enc(area) + "\n")
	out.WriteString("system: " + enc(system) + "\n")
	out.WriteString("owner: \"\"\n")
	out.WriteString("created: " + enc(today) + "\n")
	out.WriteString("updated: " + enc(today) + "\n")
	out.WriteString("---\n")
	for _, name := range SectionNames {
		out.WriteString("\n## " + name + "\n")
		val := strings.Trim(strings.ReplaceAll(sections[name], "\r\n", "\n"), "\n")
		if val != "" {
			out.WriteString("\n" + val + "\n")
		}
	}
	return []byte(out.String()), nil
}

func (d *Documents) CreateTask(input TaskCreateInput, authorize func(system string) error) (TaskRecord, error) {
	if !d.TasksWritable() {
		return TaskRecord{}, ErrTasksReadOnly
	}
	input.Title = strings.TrimSpace(input.Title)
	input.Area = strings.TrimSpace(input.Area)
	if input.Area == "" {
		input.Area = "code"
	}
	input.System = strings.TrimSpace(input.System)
	if !slug.MatchString(input.System) {
		return TaskRecord{}, ValidationError{"project/system must be a lowercase hyphenated slug"}
	}
	if authorize != nil {
		if err := authorize(input.System); err != nil {
			return TaskRecord{}, err
		}
	}
	unlock, err := d.acquireBothLocks()
	if err != nil {
		return TaskRecord{}, err
	}
	defer unlock()

	root, err := os.OpenRoot(d.Workspace)
	if err != nil {
		return TaskRecord{}, ErrDocument
	}
	defer root.Close()

	var id string
	for attempt := 0; attempt < 8; attempt++ {
		cand, err := GenerateTaskID()
		if err != nil {
			return TaskRecord{}, err
		}
		if _, _, _, err := d.findTaskFile(root, cand); errors.Is(err, ErrDocument) {
			id = cand
			break
		}
	}
	if id == "" {
		return TaskRecord{}, errors.New("could not allocate unique task ID")
	}

	today := time.Now().Format("2006-01-02")
	raw, err := renderNewTaskMarkdown(id, input.Title, input.Area, input.System, today, input.Sections)
	if err != nil {
		return TaskRecord{}, err
	}
	if err := validateContent(string(raw)); err != nil {
		return TaskRecord{}, ValidationError{err.Error()}
	}
	task, err := Parse(raw, "inbox", id+".md")
	if err != nil {
		return TaskRecord{}, ValidationError{err.Error()}
	}
	if err := ValidateTaskWorkflow(task, nil); err != nil {
		return TaskRecord{}, err
	}

	inboxDir := filepath.Join(d.Workspace, "tasks", "inbox")
	if err := os.MkdirAll(inboxDir, 0755); err != nil {
		return TaskRecord{}, ErrTasksReadOnly
	}
	rel := path.Join("tasks", "inbox", id+".md")
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tmp := path.Join("tasks", "inbox", fmt.Sprintf(".projengine-%x.tmp", rnd[:]))
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return TaskRecord{}, ErrTasksReadOnly
	}
	defer root.Remove(tmp)
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return TaskRecord{}, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return TaskRecord{}, err
	}
	if err := f.Close(); err != nil {
		return TaskRecord{}, err
	}
	if _, err := root.Lstat(rel); err == nil {
		return TaskRecord{}, ErrConflict
	}
	if err := root.Rename(tmp, rel); err != nil {
		return TaskRecord{}, err
	}
	if dir, err := root.Open(path.Join("tasks", "inbox")); err == nil {
		_ = dir.Sync()
		dir.Close()
	}
	saved := TaskRecord{
		Task:        task,
		State:       "inbox",
		Path:        rel,
		Revision:    revision(raw),
		Raw:         string(raw),
		RawSections: ExtractRawSections(raw),
	}
	if input.Publish != nil {
		saved.PublishedCommit, saved.PublishErr = input.Publish("", nil, saved)
	}
	return saved, nil
}

func (d *Documents) UpdateTask(input TaskUpdateInput, authorize TaskAuthorizer) (TaskRecord, error) {
	if !d.TasksWritable() {
		return TaskRecord{}, ErrTasksReadOnly
	}
	unlock, err := d.acquireBothLocks()
	if err != nil {
		return TaskRecord{}, err
	}
	defer unlock()

	root, err := os.OpenRoot(d.Workspace)
	if err != nil {
		return TaskRecord{}, ErrDocument
	}
	defer root.Close()

	currentState, currentPath, raw, err := d.findTaskFile(root, input.ID)
	if err != nil {
		return TaskRecord{}, err
	}
	currentRev := revision(raw)
	if input.ExpectedState == "" || input.ExpectedRevision == "" || input.ExpectedState != currentState || input.ExpectedRevision != currentRev {
		return TaskRecord{}, ErrConflict
	}
	stored, err := Parse(raw, currentState, input.ID+".md")
	if err != nil {
		return TaskRecord{}, err
	}

	targetState := input.TargetState
	if targetState == "" {
		targetState = currentState
	}
	if !ValidState(targetState) {
		return TaskRecord{}, ValidationError{"invalid destination state"}
	}
	if !AllowedTransition(currentState, targetState) {
		return TaskRecord{}, ValidationError{fmt.Sprintf("invalid transition %s -> %s", currentState, targetState)}
	}
	isMove := targetState != currentState

	fieldUpdates := map[string]any{}
	targetSystem := stored.System
	if input.System != nil {
		s := strings.TrimSpace(*input.System)
		if s != stored.System {
			targetSystem = s
			fieldUpdates["system"] = s
		}
	}
	if input.Title != nil {
		t := strings.TrimSpace(*input.Title)
		if t != stored.Title {
			fieldUpdates["title"] = t
		}
	}
	if input.Area != nil {
		a := strings.TrimSpace(*input.Area)
		if a != stored.Area {
			fieldUpdates["area"] = a
		}
	}

	// Track explicit content/metadata edits separately from transition-required ownership updates.
	hasFieldEdit := len(fieldUpdates) > 0
	isExplicitOwnerEdit := false

	// Compute resulting owner according to transition & ownership rules.
	targetOwner := stored.Owner
	if isMove {
		switch targetState {
		case "active":
			if input.Owner != nil {
				targetOwner = strings.TrimSpace(*input.Owner)
				if targetOwner != strings.TrimSpace(input.ActorUsername) {
					isExplicitOwnerEdit = true
				}
			} else {
				targetOwner = strings.TrimSpace(input.ActorUsername)
			}
		case "done":
			if input.Owner != nil {
				nextOwner := strings.TrimSpace(*input.Owner)
				if nextOwner != stored.Owner {
					targetOwner = nextOwner
					isExplicitOwnerEdit = true
				}
			}
		default:
			// Exiting to inbox or ready always clears owner.
			targetOwner = ""
			if input.Owner != nil && strings.TrimSpace(*input.Owner) != "" {
				targetOwner = strings.TrimSpace(*input.Owner)
				isExplicitOwnerEdit = true
			}
		}
	} else if input.Owner != nil {
		nextOwner := strings.TrimSpace(*input.Owner)
		if nextOwner != stored.Owner {
			targetOwner = nextOwner
			isExplicitOwnerEdit = true
		}
	}
	if targetOwner != stored.Owner {
		fieldUpdates["owner"] = targetOwner
	}

	rawSections := ExtractRawSections(raw)
	hasSectionChange := false
	for name, val := range input.Sections {
		if strings.Trim(strings.ReplaceAll(val, "\r\n", "\n"), "\n") != rawSections[name] {
			hasSectionChange = true
			break
		}
	}
	isEdit := hasFieldEdit || hasSectionChange || isExplicitOwnerEdit
	isOwnerChange := targetOwner != stored.Owner || (currentState == "active" && isMove)

	if authorize != nil {
		if err := authorize(TaskAuthCheck{
			Stored:        stored,
			TargetState:   targetState,
			TargetSystem:  targetSystem,
			TargetOwner:   targetOwner,
			IsMove:        isMove,
			IsEdit:        isEdit,
			IsOwnerChange: isOwnerChange,
		}); err != nil {
			return TaskRecord{}, err
		}
	}

	today := time.Now().Format("2006-01-02")
	patched, contentChanged, err := PatchTaskMarkdown(raw, fieldUpdates, input.Sections, isMove, today)
	if err != nil {
		return TaskRecord{}, ValidationError{err.Error()}
	}
	if err := validateContent(string(patched)); err != nil {
		return TaskRecord{}, ValidationError{err.Error()}
	}
	nextTask, err := Parse(patched, targetState, input.ID+".md")
	if err != nil {
		return TaskRecord{}, ValidationError{err.Error()}
	}
	activePeers, err := d.listActiveTasks(root)
	if err != nil {
		return TaskRecord{}, err
	}
	if err := ValidateTaskWorkflow(nextTask, activePeers); err != nil {
		return TaskRecord{}, err
	}

	if !contentChanged && !isMove {
		return TaskRecord{
			Task:        stored,
			State:       currentState,
			Path:        currentPath,
			Revision:    currentRev,
			Raw:         string(raw),
			RawSections: rawSections,
		}, nil
	}

	targetPath := path.Join("tasks", targetState, input.ID+".md")
	if isMove {
		if _, err := root.Lstat(targetPath); err == nil {
			return TaskRecord{}, ErrConflict
		}
		if err := os.MkdirAll(filepath.Join(d.Workspace, "tasks", targetState), 0755); err != nil {
			return TaskRecord{}, ErrTasksReadOnly
		}
	}

	if err := d.writeTaskBackup(currentPath, currentState, currentRev, raw, input.ActorUsername); err != nil {
		return TaskRecord{}, err
	}

	if contentChanged {
		info, err := root.Lstat(currentPath)
		if err != nil {
			return TaskRecord{}, ErrDocument
		}
		var rnd [6]byte
		_, _ = rand.Read(rnd[:])
		tmp := path.Join("tasks", currentState, fmt.Sprintf(".projengine-%x.tmp", rnd[:]))
		f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return TaskRecord{}, ErrTasksReadOnly
		}
		defer root.Remove(tmp)
		_, err = f.Write(patched)
		if err == nil {
			err = f.Chmod(info.Mode().Perm())
		}
		if err == nil {
			err = f.Sync()
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return TaskRecord{}, errors.New("cannot write updated task; original retained")
		}
		// Re-check revision before replacing.
		if _, _, checkRaw, err := d.findTaskFile(root, input.ID); err != nil || revision(checkRaw) != currentRev {
			return TaskRecord{}, ErrConflict
		}
		if err := root.Rename(tmp, currentPath); err != nil {
			return TaskRecord{}, errors.New("cannot replace task file")
		}
	}

	if isMove {
		if err := root.Rename(currentPath, targetPath); err != nil {
			return TaskRecord{}, errors.New("cannot move task file")
		}
		if dir, err := root.Open(path.Join("tasks", targetState)); err == nil {
			_ = dir.Sync()
			dir.Close()
		}
	}
	if dir, err := root.Open(path.Join("tasks", currentState)); err == nil {
		_ = dir.Sync()
		dir.Close()
	}

	saved := TaskRecord{
		Task:        nextTask,
		State:       targetState,
		Path:        targetPath,
		Revision:    revision(patched),
		Raw:         string(patched),
		RawSections: ExtractRawSections(patched),
	}
	if input.Publish != nil {
		saved.PublishedCommit, saved.PublishErr = input.Publish(currentPath, raw, saved)
	}
	return saved, nil
}
