package web

import (
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
	"github.com/labstack/echo/v4"
)

func canPublishChange(perms auth.Permissions, ch workspace.PendingTaskChange) bool {
	if perms.User.Disabled {
		return false
	}
	if perms.User.IsAdmin {
		return true
	}
	if ch.Unknown || ch.IsDelete {
		return false
	}
	if ch.IsCreate {
		if !perms.CanEditTasks(ch.NewSystem) {
			return false
		}
		if ch.NewState != "inbox" && !perms.CanMoveTasks(ch.NewSystem) {
			return false
		}
		if ch.NewOwner != "" && (ch.NewState != "active" || ch.NewOwner != perms.User.Username) {
			return false
		}
		return true
	}
	if !perms.CanViewProject(ch.OldSystem) || !perms.CanViewProject(ch.NewSystem) {
		return false
	}
	if ch.NewSystem != ch.OldSystem {
		if !perms.CanEditTasks(ch.OldSystem) || !perms.CanEditTasks(ch.NewSystem) {
			return false
		}
		if ch.IsMove && (!perms.CanMoveTasks(ch.OldSystem) || !perms.CanMoveTasks(ch.NewSystem)) {
			return false
		}
	}
	if ch.IsContentEdit {
		if !perms.CanEditTasks(ch.OldSystem) || !perms.CanEditTasks(ch.NewSystem) {
			return false
		}
	}
	if ch.IsMove {
		if !perms.CanMoveTasks(ch.OldSystem) || !perms.CanMoveTasks(ch.NewSystem) {
			return false
		}
	}
	if !ch.IsContentEdit && !ch.IsMove {
		if !perms.CanEditTasks(ch.OldSystem) && !perms.CanMoveTasks(ch.OldSystem) {
			return false
		}
	}
	if ch.OldState == "active" && (ch.IsMove || ch.NewOwner != ch.OldOwner) {
		if !perms.CanTransferActiveClaim(ch.OldOwner) {
			return false
		}
	}
	if ch.NewOwner != ch.OldOwner {
		if ch.NewState == "active" {
			if ch.NewOwner != perms.User.Username {
				return false
			}
		} else if ch.NewOwner != "" {
			return false
		}
	}
	return true
}

func publishAuthorizer(perms auth.Permissions) workspace.PublishAuthorizer {
	return func(changes []workspace.PendingTaskChange) error {
		if perms.User.Disabled {
			return workspace.ErrPublishForbidden
		}
		if perms.User.IsAdmin {
			return nil
		}
		for _, ch := range changes {
			if !canPublishChange(perms, ch) {
				return workspace.ErrPublishForbidden
			}
		}
		return nil
	}
}

func canViewPendingChange(perms auth.Permissions, ch workspace.PendingTaskChange) bool {
	if perms.User.Disabled {
		return false
	}
	if perms.User.IsAdmin {
		return true
	}
	if ch.Unknown {
		return false
	}
	systems := ch.Systems()
	if len(systems) == 0 {
		return false
	}
	for _, sys := range systems {
		if !perms.CanViewProject(sys) {
			return false
		}
	}
	return true
}

func filterPublishStatus(st workspace.PublishStatus, perms auth.Permissions) workspace.PublishStatus {
	out := workspace.PublishStatus{
		PublishedMode:  st.PublishedMode,
		TasksWritable:  st.TasksWritable,
		CheckoutBehind: st.CheckoutBehind,
		PendingFiles:   []string{},
	}
	if !st.PublishedMode {
		return out
	}
	if perms.User.IsAdmin || perms.CanEditInstructions() {
		out.UnrelatedEdits = st.UnrelatedEdits
	}
	visible := []workspace.PendingTaskChange{}
	fileSet := map[string]bool{}
	for _, ch := range st.Changes {
		if !canViewPendingChange(perms, ch) {
			continue
		}
		visible = append(visible, ch)
		for _, f := range ch.Files {
			fileSet[f] = true
		}
	}
	for f := range fileSet {
		out.PendingFiles = append(out.PendingFiles, f)
	}
	sort.Strings(out.PendingFiles)
	out.PendingCount = len(visible)
	// The server publishes the whole batch, even when only some paths are visible.
	out.CanPublish = st.CanPublish && len(visible) > 0 && publishAuthorizer(perms)(st.Changes) == nil
	return out
}

func taskAuthorizer(perms auth.Permissions) workspace.TaskAuthorizer {
	return func(check workspace.TaskAuthCheck) error {
		if !perms.CanViewProject(check.Stored.System) {
			return workspace.ErrForbidden
		}
		if check.IsEdit {
			if !perms.CanEditTasks(check.Stored.System) {
				return workspace.ErrForbidden
			}
			if check.TargetSystem != check.Stored.System && !perms.CanEditTasks(check.TargetSystem) {
				return workspace.ErrForbidden
			}
		}
		if check.IsMove {
			if !perms.CanMoveTasks(check.Stored.System) {
				return workspace.ErrForbidden
			}
			if check.TargetSystem != check.Stored.System && !perms.CanMoveTasks(check.TargetSystem) {
				return workspace.ErrForbidden
			}
		}
		// Never trust forged owner changes or unauthorized moves of another user's active claim.
		if check.Stored.State == "active" && (check.IsMove || check.TargetOwner != check.Stored.Owner) {
			if !perms.CanTransferActiveClaim(check.Stored.Owner) {
				return workspace.ErrForbidden
			}
		}
		if check.TargetOwner != check.Stored.Owner && !perms.User.IsAdmin {
			if !check.IsMove {
				return workspace.ErrForbidden
			}
			if check.TargetState == "active" {
				if check.TargetOwner != perms.User.Username {
					return workspace.ErrForbidden
				}
			} else if check.TargetState == "inbox" || check.TargetState == "ready" {
				if check.TargetOwner != "" {
					return workspace.ErrForbidden
				}
			} else {
				return workspace.ErrForbidden
			}
		}
		return nil
	}
}

func taskErrorStatus(err error) int {
	switch {
	case errors.Is(err, workspace.ErrForbidden), errors.Is(err, workspace.ErrPublishForbidden), errors.Is(err, workspace.ErrTasksReadOnly), errors.Is(err, workspace.ErrReadOnly):
		return http.StatusForbidden
	case errors.Is(err, workspace.ErrDocument):
		return http.StatusNotFound
	case errors.Is(err, workspace.ErrConflict), errors.Is(err, workspace.ErrPublishConflict):
		return http.StatusConflict
	case errors.Is(err, workspace.ErrBusy):
		return http.StatusLocked
	case errors.Is(err, workspace.ErrValidation), errors.Is(err, workspace.ErrNothingToPublish):
		return http.StatusUnprocessableEntity
	default:
		return http.StatusInternalServerError
	}
}

// Absent fields are untouched. A present, empty field removes the key.
func taskMetadata(c echo.Context) map[string]any {
	values := map[string]any{}
	for _, key := range workspace.OptionalFields {
		if !c.Request().PostForm.Has(key) {
			continue
		}
		value := strings.TrimSpace(c.FormValue(key))
		if key == "tags" || key == "blocked_by" {
			var items []string
			for _, v := range strings.Split(value, ",") {
				if item := strings.TrimSpace(v); item != "" {
					items = append(items, item)
				}
			}
			values[key] = items
		} else {
			values[key] = value
		}
	}
	return values
}

func mountTasks(e *echo.Echo, watcher *workspace.Watcher, docs *workspace.Documents, store *auth.Store, hub *WSHub) {
	// Always re-check the current session against the exact changes while
	// both writer locks are held, including on an explicit retry.
	liveAuthorizer := func(c echo.Context, token string) workspace.PublishAuthorizer {
		return func(changes []workspace.PendingTaskChange) error {
			fresh, _, err := store.LookupSession(c.Request().Context(), token)
			if err != nil {
				return workspace.ErrPublishForbidden
			}
			return publishAuthorizer(fresh)(changes)
		}
	}
	liveTaskAuthorizer := func(c echo.Context, token string) workspace.TaskAuthorizer {
		return func(check workspace.TaskAuthCheck) error {
			fresh, _, err := store.LookupSession(c.Request().Context(), token)
			if err != nil {
				return workspace.ErrForbidden
			}
			return taskAuthorizer(fresh)(check)
		}
	}
	publisher := func(c echo.Context, perms auth.Permissions, token string) *workspace.TaskPublisher {
		return docs.AutoPublisher(c.Request().Context(), watcher.Published, perms.User.DisplayName, perms.User.Username+"@projengine.local", liveAuthorizer(c, token))
	}
	saved := func(c echo.Context, code int, rec workspace.TaskRecord, perms auth.Permissions) error {
		action := "edit"
		if code == http.StatusCreated {
			action = "create"
		} else if rec.State != c.FormValue("expected_state") {
			action = "move"
		}
		event := auth.Event{Actor: perms.User.Username, Action: action, Project: rec.Task.System, Task: rec.Task.ID, Detail: rec.State}
		audit(c, store, event)
		if rec.PublishedCommit != "" {
			event.Action = "publish"
			audit(c, store, event)
		}
		watcher.Refresh(c.Request().Context())
		pub := filterPublishStatus(docs.PublishStatus(c.Request().Context(), watcher.Published), perms)
		result := map[string]any{
			"id": rec.Task.ID, "state": rec.State, "revision": rec.Revision,
			"task": rec.Task, "publishStatus": pub,
		}
		if rec.PublishedCommit != "" {
			result["commit"] = rec.PublishedCommit
		}
		if rec.PublishErr != nil {
			// Avoid returning Git output (which can contain private paths).
			result["publishWarning"] = "Saved locally. Automatic publication failed. Check the pending changes before retrying."
		}
		return c.JSON(code, result)
	}

	// Fetch full task record + raw sections for editing.
	e.GET("/api/tasks/", func(c echo.Context) error {
		perms, _, _, ok := authenticateRequest(c, store)
		if !ok {
			return refuse(c, http.StatusUnauthorized, "Sign in required")
		}
		if docs == nil {
			return refuse(c, http.StatusForbidden, "Task editing is unavailable")
		}
		id := strings.TrimSpace(c.QueryParam("id"))
		rec, err := docs.ReadTask(id)
		if err != nil {
			return refuse(c, taskErrorStatus(err), err.Error())
		}
		if !perms.CanViewProject(rec.Task.System) {
			return refuse(c, http.StatusNotFound, "Task not found")
		}
		transitions := []string{}
		for _, st := range workspace.States {
			if st != rec.State && workspace.AllowedTransition(rec.State, st) {
				transitions = append(transitions, st)
			}
		}
		knownProjects := []string{}
		seen := map[string]bool{}
		for _, t := range watcher.Snapshot().Tasks {
			if !seen[t.System] {
				seen[t.System] = true
				knownProjects = append(knownProjects, t.System)
			}
		}
		return c.JSON(http.StatusOK, map[string]any{
			"task":               rec.Task,
			"state":              rec.State,
			"revision":           rec.Revision,
			"rawSections":        rec.RawSections,
			"tasksWritable":      docs.TasksWritable(),
			"canEdit":            docs.TasksWritable() && perms.CanEditTasks(rec.Task.System),
			"canMove":            docs.TasksWritable() && perms.CanMoveTasks(rec.Task.System) && (rec.State != "active" || perms.CanTransferActiveClaim(rec.Task.Owner)),
			"profile":            deviceScope(docs, perms.User),
			"canTransferOwner":   perms.User.IsAdmin,
			"allowedTransitions": transitions,
			"editableProjects":   perms.EditableProjects(knownProjects),
			"isAdmin":            perms.User.IsAdmin,
			"actor":              perms.User.Username,
		})
	})

	// Create a new task in inbox with an auto-generated unique ID.
	e.POST("/api/tasks/", func(c echo.Context) error {
		perms, _, token, ok := authenticateRequest(c, store)
		if !ok {
			return refuse(c, http.StatusUnauthorized, "Sign in required")
		}
		if docs == nil {
			return refuse(c, http.StatusForbidden, "Task creation is disabled")
		}
		if err := c.Request().ParseForm(); err != nil {
			return refuse(c, http.StatusBadRequest, "Invalid form")
		}
		sections := map[string]string{}
		for _, name := range workspace.SectionNames {
			sections[name] = c.FormValue("section_" + name)
		}
		system, err := resolveSystem(watcher.Snapshot(), perms, c.FormValue("system"), c.FormValue("new_project") == "1")
		if err != nil {
			return refuse(c, 422, err.Error())
		}
		rec, err := docs.CreateTask(workspace.TaskCreateInput{
			Metadata:      taskMetadata(c),
			Publish:       publisher(c, perms, token),
			Title:         c.FormValue("title"),
			Area:          c.FormValue("area"),
			System:        system,
			Sections:      sections,
			ActorUsername: perms.User.Username,
		}, func(system string) error {
			fresh, _, err := store.LookupSession(c.Request().Context(), token)
			if err != nil || !fresh.CanEditTasks(system) {
				return workspace.ErrForbidden
			}
			return nil
		})
		if err != nil {
			return refuse(c, taskErrorStatus(err), err.Error())
		}
		return saved(c, http.StatusCreated, rec, perms)
	})

	// Edit fields/sections (and optionally change state) on an existing task.
	e.POST("/api/tasks/edit/", func(c echo.Context) error {
		perms, _, token, ok := authenticateRequest(c, store)
		if !ok {
			return refuse(c, http.StatusUnauthorized, "Sign in required")
		}
		if docs == nil {
			return refuse(c, http.StatusForbidden, "Task editing is disabled")
		}
		if err := c.Request().ParseForm(); err != nil {
			return refuse(c, http.StatusBadRequest, "Invalid form")
		}
		input := workspace.TaskUpdateInput{
			Metadata:         taskMetadata(c),
			Publish:          publisher(c, perms, token),
			ID:               strings.TrimSpace(c.FormValue("id")),
			ExpectedState:    strings.TrimSpace(c.FormValue("expected_state")),
			ExpectedRevision: strings.TrimSpace(c.FormValue("expected_revision")),
			TargetState:      strings.TrimSpace(c.FormValue("target_state")),
			Sections:         map[string]string{},
			ActorUsername:    perms.User.Username,
		}
		if c.Request().Form.Has("title") {
			v := c.FormValue("title")
			input.Title = &v
		}
		if c.Request().Form.Has("area") {
			v := c.FormValue("area")
			input.Area = &v
		}
		if c.Request().Form.Has("system") {
			v, err := resolveSystem(watcher.Snapshot(), perms, c.FormValue("system"), c.FormValue("new_project") == "1")
			if err != nil {
				return refuse(c, 422, err.Error())
			}
			input.System = &v
		}
		if c.Request().Form.Has("owner") {
			v := c.FormValue("owner")
			input.Owner = &v
		}
		for _, name := range workspace.SectionNames {
			key := "section_" + name
			if c.Request().Form.Has(key) {
				input.Sections[name] = c.FormValue(key)
			}
		}
		rec, err := docs.UpdateTask(input, liveTaskAuthorizer(c, token))
		if err != nil {
			return refuse(c, taskErrorStatus(err), err.Error())
		}
		return saved(c, http.StatusOK, rec, perms)
	})

	// Move a card between columns (drag-and-drop or keyboard/mobile control).
	e.POST("/api/tasks/move/", func(c echo.Context) error {
		perms, _, token, ok := authenticateRequest(c, store)
		if !ok {
			return refuse(c, http.StatusUnauthorized, "Sign in required")
		}
		if docs == nil {
			return refuse(c, http.StatusForbidden, "Card moves are disabled")
		}
		if err := c.Request().ParseForm(); err != nil {
			return refuse(c, http.StatusBadRequest, "Invalid form")
		}
		input := workspace.TaskUpdateInput{
			Publish:          publisher(c, perms, token),
			ID:               strings.TrimSpace(c.FormValue("id")),
			ExpectedState:    strings.TrimSpace(c.FormValue("expected_state")),
			ExpectedRevision: strings.TrimSpace(c.FormValue("expected_revision")),
			TargetState:      strings.TrimSpace(c.FormValue("target_state")),
			ActorUsername:    perms.User.Username,
		}
		if c.Request().Form.Has("owner") {
			v := c.FormValue("owner")
			input.Owner = &v
		}
		rec, err := docs.UpdateTask(input, liveTaskAuthorizer(c, token))
		if err != nil {
			return refuse(c, taskErrorStatus(err), err.Error())
		}
		return saved(c, http.StatusOK, rec, perms)
	})

	// Explicit Publish for --published-repo mode.
	e.POST("/api/publish/", func(c echo.Context) error {
		perms, _, token, ok := authenticateRequest(c, store)
		if !ok {
			return refuse(c, http.StatusUnauthorized, "Sign in required")
		}
		if !perms.User.IsAdmin && !perms.CanCreateAnyTask() && !perms.CanMoveAnyTask() {
			return refuse(c, http.StatusForbidden, "You do not have permission to publish task changes")
		}
		if docs != nil && docs.DisablePublish {
			return refuse(c, http.StatusForbidden, "Browser publication is disabled. Publish through Git.")
		}
		if docs == nil || watcher.Published == nil {
			return refuse(c, http.StatusUnprocessableEntity, workspace.ErrPublishDisabled.Error())
		}
		res, err := docs.PublishTasks(c.Request().Context(), watcher.Published, perms.User.DisplayName, perms.User.Username+"@projengine.local", strings.TrimSpace(c.FormValue("message")), liveAuthorizer(c, token))
		if err != nil {
			return refuse(c, taskErrorStatus(err), err.Error())
		}
		watcher.Refresh(c.Request().Context())
		for _, project := range res.Systems {
			audit(c, store, auth.Event{Actor: perms.User.Username, Action: "publish", Project: project})
		}
		hub.NotifyPublish(res.Systems, res.HasUnknown && len(res.Systems) == 0)
		pub := filterPublishStatus(docs.PublishStatus(c.Request().Context(), watcher.Published), perms)
		return c.JSON(http.StatusOK, map[string]any{
			"commit":        res.Commit,
			"files":         res.Files,
			"publishStatus": pub,
		})
	})
}
