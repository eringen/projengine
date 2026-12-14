package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
	"github.com/labstack/echo/v4"
)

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
			if check.TargetState == "active" {
				if check.TargetOwner != perms.User.Username {
					return workspace.ErrForbidden
				}
			} else if check.TargetOwner != "" {
				return workspace.ErrForbidden
			}
		}
		return nil
	}
}

func taskErrorStatus(err error) int {
	switch {
	case errors.Is(err, workspace.ErrForbidden), errors.Is(err, workspace.ErrTasksReadOnly), errors.Is(err, workspace.ErrReadOnly):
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

func mountTasks(e *echo.Echo, watcher *workspace.Watcher, docs *workspace.Documents, store *auth.Store, hub *WSHub) {
	// Fetch full task record + raw sections for editing.
	e.GET("/api/tasks/", func(c echo.Context) error {
		perms, _, _, ok := authenticateRequest(c, store)
		if !ok {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Sign in required"})
		}
		if docs == nil {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "Task editing is unavailable"})
		}
		id := strings.TrimSpace(c.QueryParam("id"))
		rec, err := docs.ReadTask(id)
		if err != nil {
			return c.JSON(taskErrorStatus(err), map[string]string{"error": err.Error()})
		}
		if !perms.CanViewProject(rec.Task.System) {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "Task not found"})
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
			"canTransferOwner":   perms.User.IsAdmin,
			"allowedTransitions": transitions,
			"editableProjects":   perms.EditableProjects(knownProjects),
			"isAdmin":            perms.User.IsAdmin,
			"actor":              perms.User.Username,
		})
	})

	// Create a new task in inbox with an auto-generated unique ID.
	e.POST("/api/tasks/", func(c echo.Context) error {
		perms, _, _, ok := authenticateRequest(c, store)
		if !ok {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Sign in required"})
		}
		if docs == nil {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "Task creation is disabled"})
		}
		if err := c.Request().ParseForm(); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "Invalid form"})
		}
		sections := map[string]string{}
		for _, name := range workspace.SectionNames {
			sections[name] = c.FormValue("section_" + name)
		}
		rec, err := docs.CreateTask(workspace.TaskCreateInput{
			Title:         c.FormValue("title"),
			Area:          c.FormValue("area"),
			System:        c.FormValue("system"),
			Sections:      sections,
			ActorUsername: perms.User.Username,
		}, func(system string) error {
			if !perms.CanEditTasks(system) {
				return workspace.ErrForbidden
			}
			return nil
		})
		if err != nil {
			return c.JSON(taskErrorStatus(err), map[string]string{"error": err.Error()})
		}
		watcher.Refresh(c.Request().Context())
		pub := docs.PublishStatus(c.Request().Context(), watcher.Published)
		return c.JSON(http.StatusCreated, map[string]any{
			"id":            rec.Task.ID,
			"state":         rec.State,
			"revision":      rec.Revision,
			"task":          rec.Task,
			"publishStatus": pub,
		})
	})

	// Edit fields/sections (and optionally change state) on an existing task.
	e.POST("/api/tasks/edit/", func(c echo.Context) error {
		perms, _, _, ok := authenticateRequest(c, store)
		if !ok {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Sign in required"})
		}
		if docs == nil {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "Task editing is disabled"})
		}
		if err := c.Request().ParseForm(); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "Invalid form"})
		}
		input := workspace.TaskUpdateInput{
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
			v := c.FormValue("system")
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
		rec, err := docs.UpdateTask(input, taskAuthorizer(perms))
		if err != nil {
			return c.JSON(taskErrorStatus(err), map[string]string{"error": err.Error()})
		}
		watcher.Refresh(c.Request().Context())
		pub := docs.PublishStatus(c.Request().Context(), watcher.Published)
		return c.JSON(http.StatusOK, map[string]any{
			"id":            rec.Task.ID,
			"state":         rec.State,
			"revision":      rec.Revision,
			"task":          rec.Task,
			"publishStatus": pub,
		})
	})

	// Move a card between columns (drag-and-drop or keyboard/mobile control).
	e.POST("/api/tasks/move/", func(c echo.Context) error {
		perms, _, _, ok := authenticateRequest(c, store)
		if !ok {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Sign in required"})
		}
		if docs == nil {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "Card moves are disabled"})
		}
		if err := c.Request().ParseForm(); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "Invalid form"})
		}
		input := workspace.TaskUpdateInput{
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
		rec, err := docs.UpdateTask(input, taskAuthorizer(perms))
		if err != nil {
			return c.JSON(taskErrorStatus(err), map[string]string{"error": err.Error()})
		}
		watcher.Refresh(c.Request().Context())
		pub := docs.PublishStatus(c.Request().Context(), watcher.Published)
		return c.JSON(http.StatusOK, map[string]any{
			"id":            rec.Task.ID,
			"state":         rec.State,
			"revision":      rec.Revision,
			"task":          rec.Task,
			"publishStatus": pub,
		})
	})

	// Explicit Publish for --published-repo mode.
	e.POST("/api/publish/", func(c echo.Context) error {
		perms, _, _, ok := authenticateRequest(c, store)
		if !ok {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Sign in required"})
		}
		if !perms.User.IsAdmin && !perms.CanCreateAnyTask() && !perms.CanMoveAnyTask() && !perms.CanEditInstructions() {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "You do not have permission to publish changes"})
		}
		if docs == nil || watcher.Published == nil {
			return c.JSON(http.StatusUnprocessableEntity, map[string]string{"error": workspace.ErrPublishDisabled.Error()})
		}
		res, err := docs.PublishTasks(c.Request().Context(), watcher.Published, perms.User.DisplayName, perms.User.Username+"@projengine.local", strings.TrimSpace(c.FormValue("message")))
		if err != nil {
			return c.JSON(taskErrorStatus(err), map[string]string{"error": err.Error()})
		}
		watcher.Refresh(c.Request().Context())
		hub.NotifyPublish()
		pub := docs.PublishStatus(c.Request().Context(), watcher.Published)
		return c.JSON(http.StatusOK, map[string]any{
			"commit":        res.Commit,
			"files":         res.Files,
			"publishStatus": pub,
		})
	})
}
