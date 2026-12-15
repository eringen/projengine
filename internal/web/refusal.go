package web

import (
	"strings"

	"github.com/labstack/echo/v4"
)

// Keep the original error for older clients and add guidance without exposing
// the identity of a task or project the caller cannot see.
func refuse(c echo.Context, status int, message string) error {
	path := c.Request().URL.Path
	lower := strings.ToLower(message)
	code, boundary, who, next := "invalid_input", "validation", "editor", "Correct the indicated fields and retry."
	switch {
	case status == 401:
		code, boundary, who, next = "sign_in", "session", "account holder", "Sign in again and reload the task."
	case status == 404:
		code, boundary, who, next = "unavailable", "visibility", "project administrator", "Check the reference and your project access."
	case strings.Contains(lower, "read-only") || strings.Contains(lower, "disabled. publish"):
		code, boundary, who, next = "read_only", "checkout", "workspace operator", "Check the writable checkout and sync settings, or publish through Git."
	case status == 403:
		grant := "edit tasks"
		switch {
		case strings.HasPrefix(path, "/admin/"):
			grant = "administrator or instruction editor"
		case strings.Contains(path, "move"):
			grant = "move tasks and claim ownership"
		case strings.Contains(path, "publish"):
			grant = "publish all pending changes"
		}
		code, boundary, who, next = "forbidden", grant, "administrator", "Ask an administrator to check access for this action."
	case strings.Contains(lower, "already has active task") || strings.Contains(lower, "already has an active task"):
		code, boundary, who, next = "project_busy", "one active task per project", "claim owner or administrator", "Finish the active task or return it to Ready."
	case strings.Contains(lower, "prerequisite") || strings.Contains(lower, "manual wait"):
		code, boundary, who, next = "blocked", "prerequisites", "project editor", "Review the current blockers and resolve them before retrying."
	case status == 409:
		code, boundary, who, next = "conflict", "current revision", "current editor", "Reload the latest version and reapply your changes."
	case status == 423:
		code, boundary, who, next = "busy", "workspace lock", "current writer", "Wait for the current write to finish and retry."
	case status >= 500:
		code, boundary, who, next = "unavailable", "workspace", "workspace operator", "Check storage and sync health before retrying."
	}
	return c.JSON(status, map[string]string{"error": message, "code": code, "boundary": boundary, "whoCanAct": who, "nextStep": next})
}
