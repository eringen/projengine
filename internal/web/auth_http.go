package web

import (
	"bytes"
	"errors"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
	"github.com/eringen/pubengine"
	"github.com/labstack/echo/v4"
)

const (
	sessionCookieName = "projengine_session"
	sessionTTL        = 7 * 24 * time.Hour
)

type LoginPage struct {
	CSRF         string
	Next         string
	ErrorMessage string
	Username     string
	Configured   bool
}

func sameOriginRequest(r *http.Request, publicOrigin *url.URL) bool {
	rawOrigin := r.Header.Get("Origin")
	if rawOrigin == "" {
		return false
	}
	origin, err := url.Parse(rawOrigin)
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	expectedHost := r.Host
	if publicOrigin != nil {
		scheme = publicOrigin.Scheme
		expectedHost = publicOrigin.Host
	}
	if err != nil || origin.Host != expectedHost || origin.Scheme != scheme || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
		return false
	}
	return true
}

func safeNext(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.ContainsAny(raw, "\r\n\\") {
		return "/"
	}
	if strings.HasPrefix(raw, "/login") || strings.HasPrefix(raw, "/logout") {
		return "/"
	}
	return raw
}

func csrfToken(c echo.Context) string {
	return pubengine.CsrfToken(c)
}

func setSessionCookie(c echo.Context, token string, secure bool) {
	c.SetCookie(&http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionTTL.Seconds()),
	})
}

func clearSessionCookie(c echo.Context, secure bool) {
	c.SetCookie(&http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

func authenticateRequest(c echo.Context, store *auth.Store) (auth.Permissions, auth.Session, string, bool) {
	if store == nil {
		return auth.Permissions{}, auth.Session{}, "", false
	}
	cookie, err := c.Cookie(sessionCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return auth.Permissions{}, auth.Session{}, "", false
	}
	perms, sess, err := store.LookupSession(c.Request().Context(), cookie.Value)
	if err != nil {
		return auth.Permissions{}, auth.Session{}, "", false
	}
	return perms, sess, cookie.Value, true
}

func remoteIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func wantsJSON(c echo.Context) bool {
	return strings.Contains(c.Request().Header.Get("Accept"), "application/json")
}

func renderLogin(c echo.Context, t *template.Template, status int, data LoginPage) error {
	var b bytes.Buffer
	if err := t.ExecuteTemplate(&b, "login", data); err != nil {
		return err
	}
	return c.HTMLBlob(status, b.Bytes())
}

func mountAuth(e *echo.Echo, t *template.Template, store *auth.Store, hub *WSHub, limiter *auth.RateLimiter, cookieSecure bool) {
	loginGet := func(c echo.Context) error {
		next := safeNext(c.QueryParam("next"))
		if _, _, _, ok := authenticateRequest(c, store); ok {
			return c.Redirect(http.StatusFound, next)
		}
		configured := false
		if store != nil {
			if n, err := store.UserCount(c.Request().Context()); err == nil && n > 0 {
				configured = true
			}
		}
		return renderLogin(c, t, http.StatusOK, LoginPage{
			CSRF:       csrfToken(c),
			Next:       next,
			Configured: configured,
		})
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		e.Add(method, "/login/", loginGet)
	}

	loginPost := func(defaultNext string) echo.HandlerFunc {
		return func(c echo.Context) error {
			next := safeNext(c.FormValue("next"))
			if c.FormValue("next") == "" && defaultNext != "" {
				next = defaultNext
			}
			if store == nil {
				return c.String(http.StatusServiceUnavailable, "Authentication store is not configured")
			}
			username := strings.TrimSpace(c.FormValue("username"))
			if username == "" && c.Path() == "/admin/login/" {
				username = "admin"
			}
			password := c.FormValue("password")
			ip := remoteIP(c.Request())
			if !limiter.Allow(ip, strings.ToLower(username)) {
				return renderLogin(c, t, http.StatusTooManyRequests, LoginPage{
					CSRF:         csrfToken(c),
					Next:         next,
					Username:     username,
					ErrorMessage: "Too many failed sign-in attempts. Wait a few minutes and try again.",
					Configured:   true,
				})
			}
			user, err := store.Authenticate(c.Request().Context(), username, password)
			if err != nil {
				limiter.RecordFailure(ip, strings.ToLower(username))
				return renderLogin(c, t, http.StatusUnauthorized, LoginPage{
					CSRF:         csrfToken(c),
					Next:         next,
					Username:     username,
					ErrorMessage: "Invalid username or password.",
					Configured:   true,
				})
			}
			limiter.RecordSuccess(ip, user.Username)
			token, _, err := store.CreateSession(c.Request().Context(), user.ID, sessionTTL)
			if err != nil {
				return c.String(http.StatusInternalServerError, "Could not create session")
			}
			setSessionCookie(c, token, cookieSecure)
			return c.Redirect(http.StatusSeeOther, next)
		}
	}
	e.POST("/login/", loginPost("/"))
	e.POST("/admin/login/", loginPost("/admin/"))

	logoutPost := func(c echo.Context) error {
		if _, sess, token, ok := authenticateRequest(c, store); ok {
			_ = store.DeleteSession(c.Request().Context(), token)
			hub.DisconnectSession(sess.TokenHash)
		}
		clearSessionCookie(c, cookieSecure)
		return c.Redirect(http.StatusSeeOther, "/login/")
	}
	e.POST("/logout/", logoutPost)
	e.POST("/admin/logout/", logoutPost)
}

func mountTeamAdmin(e *echo.Echo, store *auth.Store, hub *WSHub, watcher *workspace.Watcher) {
	// Account changes can reroute waits without changing any task blobs.
	notifyWaits := func(username string) {
		var projects []string
		for _, t := range watcher.Snapshot().Tasks {
			if username != "" && t.UnblockOwner == username && t.State != "done" {
				projects = append(projects, t.System)
			}
		}
		if len(projects) > 0 {
			hub.NotifyPublish(projects, false)
		}
	}
	memberChanged := func(c echo.Context, userID int64) {
		hub.RevalidateUser(userID)
		if user, err := store.GetUser(c.Request().Context(), userID); err == nil {
			notifyWaits(user.Username)
		}
	}
	requireAdmin := func(c echo.Context) (auth.Permissions, bool) {
		perms, _, _, ok := authenticateRequest(c, store)
		if !ok {
			if wantsJSON(c) {
				_ = refuse(c, http.StatusUnauthorized, "Sign in required")
			} else {
				_ = c.Redirect(http.StatusFound, "/login/?next="+url.QueryEscape(c.Request().URL.RequestURI()))
			}
			return auth.Permissions{}, false
		}
		if !perms.CanManageTeams() {
			if wantsJSON(c) {
				_ = refuse(c, http.StatusForbidden, "Admin access required")
			} else {
				_ = c.String(http.StatusForbidden, "Admin access required")
			}
			return auth.Permissions{}, false
		}
		c.Set("adminActor", perms.User.Username)
		return perms, true
	}

	reply := func(c echo.Context, status int, notice, errMsg string, extra map[string]any) error {
		if errMsg == "" && status < 400 {
			actor, _ := c.Get("adminActor").(string)
			audit(c, store, auth.Event{Actor: actor, Action: "admin", Detail: strings.Trim(c.Request().URL.Path, "/")})
		}
		if wantsJSON(c) {
			if errMsg != "" {
				return refuse(c, status, errMsg)
			}
			if extra == nil {
				extra = map[string]any{}
			}
			extra["ok"] = true
			extra["message"] = notice
			return c.JSON(status, extra)
		}
		q := url.Values{"section": {"team"}}
		if errMsg != "" {
			q.Set("error", errMsg)
		} else if notice != "" {
			q.Set("notice", notice)
		}
		return c.Redirect(http.StatusSeeOther, "/admin/?"+q.Encode())
	}

	errStatus := func(err error) int {
		switch {
		case errors.Is(err, auth.ErrNotFound):
			return http.StatusNotFound
		case errors.Is(err, auth.ErrDuplicate), errors.Is(err, auth.ErrLastAdmin):
			return http.StatusConflict
		default:
			return http.StatusUnprocessableEntity
		}
	}

	e.POST("/admin/users/create/", func(c echo.Context) error {
		if _, ok := requireAdmin(c); !ok {
			return nil
		}
		u, err := store.CreateUser(c.Request().Context(),
			c.FormValue("username"),
			c.FormValue("display_name"),
			c.FormValue("password"),
			c.FormValue("is_admin") == "1" || c.FormValue("is_admin") == "on",
			c.FormValue("can_edit_instructions") == "1" || c.FormValue("can_edit_instructions") == "on",
		)
		if err != nil {
			return reply(c, errStatus(err), "", err.Error(), nil)
		}
		notifyWaits(u.Username)
		return reply(c, http.StatusCreated, "Created user "+u.Username+".", "", map[string]any{"userId": u.ID, "username": u.Username})
	})

	e.POST("/admin/users/update/", func(c echo.Context) error {
		if _, ok := requireAdmin(c); !ok {
			return nil
		}
		id, err := strconv.ParseInt(c.FormValue("user_id"), 10, 64)
		if err != nil {
			return reply(c, http.StatusBadRequest, "", "Invalid user ID", nil)
		}
		u, err := store.UpdateUser(c.Request().Context(),
			id,
			c.FormValue("display_name"),
			c.FormValue("is_admin") == "1" || c.FormValue("is_admin") == "on",
			c.FormValue("can_edit_instructions") == "1" || c.FormValue("can_edit_instructions") == "on",
			c.FormValue("disabled") == "1" || c.FormValue("disabled") == "on",
		)
		if err != nil {
			return reply(c, errStatus(err), "", err.Error(), nil)
		}
		if u.Disabled {
			hub.DisconnectUser(u.ID)
		} else {
			hub.RevalidateUser(u.ID)
		}
		notifyWaits(u.Username)
		return reply(c, http.StatusOK, "Updated permissions for "+u.Username+".", "", map[string]any{"userId": u.ID})
	})

	e.POST("/admin/users/password/", func(c echo.Context) error {
		if _, ok := requireAdmin(c); !ok {
			return nil
		}
		id, err := strconv.ParseInt(c.FormValue("user_id"), 10, 64)
		if err != nil {
			return reply(c, http.StatusBadRequest, "", "Invalid user ID", nil)
		}
		if err := store.ResetPassword(c.Request().Context(), id, c.FormValue("password")); err != nil {
			return reply(c, errStatus(err), "", err.Error(), nil)
		}
		hub.DisconnectUser(id)
		return reply(c, http.StatusOK, "Password updated and active sessions revoked.", "", nil)
	})

	e.POST("/admin/users/delete/", func(c echo.Context) error {
		if _, ok := requireAdmin(c); !ok {
			return nil
		}
		id, err := strconv.ParseInt(c.FormValue("user_id"), 10, 64)
		if err != nil {
			return reply(c, http.StatusBadRequest, "", "Invalid user ID", nil)
		}
		old, _ := store.GetUser(c.Request().Context(), id)
		if err := store.DeleteUser(c.Request().Context(), id); err != nil {
			return reply(c, errStatus(err), "", err.Error(), nil)
		}
		hub.DisconnectUser(id)
		notifyWaits(old.Username)
		return reply(c, http.StatusOK, "User deleted.", "", nil)
	})

	e.POST("/admin/teams/create/", func(c echo.Context) error {
		if _, ok := requireAdmin(c); !ok {
			return nil
		}
		team, err := store.CreateTeam(c.Request().Context(), c.FormValue("name"), c.FormValue("description"))
		if err != nil {
			return reply(c, errStatus(err), "", err.Error(), nil)
		}
		return reply(c, http.StatusCreated, "Created team "+team.Name+".", "", map[string]any{"teamId": team.ID, "name": team.Name})
	})

	e.POST("/admin/teams/delete/", func(c echo.Context) error {
		if _, ok := requireAdmin(c); !ok {
			return nil
		}
		id, err := strconv.ParseInt(c.FormValue("team_id"), 10, 64)
		if err != nil {
			return reply(c, http.StatusBadRequest, "", "Invalid team ID", nil)
		}
		if err := store.DeleteTeam(c.Request().Context(), id); err != nil {
			return reply(c, errStatus(err), "", err.Error(), nil)
		}
		hub.RevalidateAll()
		return reply(c, http.StatusOK, "Team deleted.", "", nil)
	})

	e.POST("/admin/teams/member/", func(c echo.Context) error {
		if _, ok := requireAdmin(c); !ok {
			return nil
		}
		teamID, err1 := strconv.ParseInt(c.FormValue("team_id"), 10, 64)
		userID, err2 := strconv.ParseInt(c.FormValue("user_id"), 10, 64)
		if err1 != nil || err2 != nil {
			return reply(c, http.StatusBadRequest, "", "Invalid team or user ID", nil)
		}
		action := c.FormValue("action")
		if action == "remove" {
			if err := store.RemoveTeamMember(c.Request().Context(), teamID, userID); err != nil {
				return reply(c, errStatus(err), "", err.Error(), nil)
			}
			memberChanged(c, userID)
			return reply(c, http.StatusOK, "Removed team member.", "", nil)
		}
		if err := store.AddTeamMember(c.Request().Context(), teamID, userID); err != nil {
			return reply(c, errStatus(err), "", err.Error(), nil)
		}
		memberChanged(c, userID)
		return reply(c, http.StatusOK, "Added team member.", "", nil)
	})

	e.POST("/admin/teams/grant/", func(c echo.Context) error {
		if _, ok := requireAdmin(c); !ok {
			return nil
		}
		teamID, err := strconv.ParseInt(c.FormValue("team_id"), 10, 64)
		if err != nil {
			return reply(c, http.StatusBadRequest, "", "Invalid team ID", nil)
		}
		project := strings.TrimSpace(c.FormValue("project"))
		if c.FormValue("action") == "remove" {
			if err := store.RemoveTeamProjectGrant(c.Request().Context(), teamID, project); err != nil {
				return reply(c, errStatus(err), "", err.Error(), nil)
			}
			hub.RevalidateAll()
			return reply(c, http.StatusOK, "Removed project grant.", "", nil)
		}
		canView := c.FormValue("can_view") == "1" || c.FormValue("can_view") == "on"
		canEdit := c.FormValue("can_edit_tasks") == "1" || c.FormValue("can_edit_tasks") == "on"
		canMove := c.FormValue("can_move_tasks") == "1" || c.FormValue("can_move_tasks") == "on"
		if err := store.SetTeamProjectGrant(c.Request().Context(), teamID, project, canView, canEdit, canMove); err != nil {
			return reply(c, errStatus(err), "", err.Error(), nil)
		}
		hub.RevalidateAll()
		return reply(c, http.StatusOK, "Saved project grant for "+project+".", "", nil)
	})
}
