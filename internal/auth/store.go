package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrInvalidUsername = errors.New("username must be lowercase letters, digits, dots, underscores, or hyphens")
	ErrInvalidTeam     = errors.New("team name is required")
	ErrInvalidProject  = errors.New("project name is invalid")
	ErrDuplicate       = errors.New("record already exists")
	ErrNotFound        = errors.New("record not found")
	ErrUnauthorized    = errors.New("invalid username or password")
	ErrLastAdmin       = errors.New("cannot remove or disable the last active admin")

	usernameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	projectRE  = regexp.MustCompile(`^(?:\*|[a-z0-9]+(?:-[a-z0-9]+)*)$`)
)

type User struct {
	ID                  int64
	Username            string
	DisplayName         string
	IsAdmin             bool
	CanEditInstructions bool
	Disabled            bool
	CreatedAt           string
	UpdatedAt           string
}

type ProjectGrant struct {
	Project      string
	CanView      bool
	CanEditTasks bool
	CanMoveTasks bool
}

type Team struct {
	ID          int64
	Name        string
	Description string
	CreatedAt   string
	Members     []User
	Grants      []ProjectGrant
}

type Session struct {
	TokenHash  string
	UserID     int64
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastSeenAt time.Time
}

type Permissions struct {
	User         User
	AllProjects  bool
	AllEditTasks bool
	AllMoveTasks bool
	Projects     map[string]ProjectGrant
}

func (p Permissions) CanViewProject(system string) bool {
	if p.User.Disabled {
		return false
	}
	if p.User.IsAdmin || p.AllProjects {
		return true
	}
	return p.Projects[system].CanView
}

func (p Permissions) CanEditTasks(system string) bool {
	if p.User.Disabled {
		return false
	}
	if p.User.IsAdmin || p.AllEditTasks {
		return true
	}
	return p.Projects[system].CanEditTasks
}

func (p Permissions) CanMoveTasks(system string) bool {
	if p.User.Disabled {
		return false
	}
	if p.User.IsAdmin || p.AllMoveTasks {
		return true
	}
	return p.Projects[system].CanMoveTasks
}

func (p Permissions) CanCreateAnyTask() bool {
	if p.User.Disabled {
		return false
	}
	if p.User.IsAdmin || p.AllEditTasks {
		return true
	}
	for _, g := range p.Projects {
		if g.CanEditTasks {
			return true
		}
	}
	return false
}

func (p Permissions) CanMoveAnyTask() bool {
	if p.User.Disabled {
		return false
	}
	if p.User.IsAdmin || p.AllMoveTasks {
		return true
	}
	for _, g := range p.Projects {
		if g.CanMoveTasks {
			return true
		}
	}
	return false
}

func (p Permissions) CanEditInstructions() bool {
	return !p.User.Disabled && (p.User.IsAdmin || p.User.CanEditInstructions)
}

func (p Permissions) CanManageTeams() bool {
	return !p.User.Disabled && p.User.IsAdmin
}

func (p Permissions) CanTransferActiveClaim(currentOwner string) bool {
	if p.User.Disabled {
		return false
	}
	if p.User.IsAdmin {
		return true
	}
	return currentOwner != "" && currentOwner == p.User.Username
}

func (p Permissions) EditableProjects(known []string) []string {
	set := map[string]bool{}
	if p.User.IsAdmin || p.AllEditTasks {
		for _, name := range known {
			if name != "" {
				set[name] = true
			}
		}
	}
	for name, g := range p.Projects {
		if g.CanEditTasks && name != "*" {
			set[name] = true
		}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

type Store struct {
	db   *sql.DB
	path string
}

func Open(path string) (*Store, error) {
	dsn := ":memory:"
	if path != "" && path != ":memory:" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		dir := filepath.Dir(abs)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, fmt.Errorf("create auth db directory: %w", err)
		}
		_ = os.Chmod(dir, 0700)
		if info, err := os.Lstat(abs); err == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				return nil, errors.New("auth database must be a regular private file")
			}
			if info.Mode().Perm()&0077 != 0 {
				if err := os.Chmod(abs, 0600); err != nil {
					return nil, err
				}
			}
		} else if errors.Is(err, os.ErrNotExist) {
			f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0600)
			if err != nil {
				return nil, fmt.Errorf("create auth db file: %w", err)
			}
			f.Close()
		} else {
			return nil, err
		}
		path = abs
		dsn = "file:" + abs + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	} else {
		path = ":memory:"
		dsn = "file::memory:?cache=shared&_pragma=foreign_keys(1)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, path: path}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	if path != ":memory:" {
		_ = os.Chmod(path, 0600)
	}
	return s, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS users (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  username TEXT NOT NULL UNIQUE,
  display_name TEXT NOT NULL,
  password_hash TEXT NOT NULL,
  is_admin INTEGER NOT NULL DEFAULT 0,
  can_edit_instructions INTEGER NOT NULL DEFAULT 0,
  disabled INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS api_tokens (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  digest TEXT NOT NULL UNIQUE, project TEXT NOT NULL,
  can_create INTEGER NOT NULL, can_handoff INTEGER NOT NULL, expires INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS audit (
  id INTEGER PRIMARY KEY, at INTEGER NOT NULL, actor TEXT NOT NULL,
  principal TEXT NOT NULL, action TEXT NOT NULL, project TEXT NOT NULL,
  task TEXT NOT NULL, detail TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS follows (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  workspace TEXT NOT NULL, subject TEXT NOT NULL,
  PRIMARY KEY(user_id,workspace,subject)
);
CREATE TABLE IF NOT EXISTS task_reads (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  task TEXT NOT NULL, version TEXT NOT NULL, PRIMARY KEY(user_id,task)
);
CREATE TABLE IF NOT EXISTS sessions (
  token_hash TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  last_seen_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE TABLE IF NOT EXISTS teams (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE,
  description TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS team_members (
  team_id INTEGER NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  PRIMARY KEY (team_id, user_id)
);
CREATE TABLE IF NOT EXISTS team_projects (
  team_id INTEGER NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
  project TEXT NOT NULL,
  can_view INTEGER NOT NULL DEFAULT 1,
  can_edit_tasks INTEGER NOT NULL DEFAULT 0,
  can_move_tasks INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (team_id, project)
);
`
	_, err := s.db.Exec(schema)
	return err
}

func normalizeUsername(u string) (string, error) {
	u = strings.ToLower(strings.TrimSpace(u))
	if !usernameRE.MatchString(u) {
		return "", ErrInvalidUsername
	}
	return u, nil
}

func (s *Store) UserCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE disabled = 0`).Scan(&n)
	return n, err
}

func (s *Store) EnsureBootstrapAdmin(ctx context.Context, username, password string) (User, error) {
	u, err := normalizeUsername(username)
	if err != nil {
		return User{}, err
	}
	if len(password) < 8 {
		return User{}, ErrWeakPassword
	}
	now := time.Now().UTC().Format(time.RFC3339)
	var id int64
	var existingHash string
	err = s.db.QueryRowContext(ctx, `SELECT id, password_hash FROM users WHERE username = ?`, u).Scan(&id, &existingHash)
	if errors.Is(err, sql.ErrNoRows) {
		hash, err := HashPassword(password)
		if err != nil {
			return User{}, err
		}
		res, err := s.db.ExecContext(ctx,
			`INSERT INTO users(username, display_name, password_hash, is_admin, can_edit_instructions, disabled, created_at, updated_at)
			 VALUES(?, ?, ?, 1, 1, 0, ?, ?)`,
			u, "Administrator", hash, now, now)
		if err != nil {
			return User{}, err
		}
		id, _ = res.LastInsertId()
		return s.GetUser(ctx, id)
	}
	if err != nil {
		return User{}, err
	}
	hash := existingHash
	if !VerifyPassword(password, existingHash) {
		hash, err = HashPassword(password)
		if err != nil {
			return User{}, err
		}
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE users SET password_hash = ?, is_admin = 1, can_edit_instructions = 1, disabled = 0, updated_at = ? WHERE id = ?`,
		hash, now, id)
	if err != nil {
		return User{}, err
	}
	return s.GetUser(ctx, id)
}

func scanUser(row interface{ Scan(dest ...any) error }) (User, error) {
	var u User
	var isAdmin, canEdit, disabled int
	err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &isAdmin, &canEdit, &disabled, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, ErrNotFound
		}
		return User{}, err
	}
	u.IsAdmin = isAdmin != 0
	u.CanEditInstructions = canEdit != 0
	u.Disabled = disabled != 0
	return u, nil
}

func (s *Store) GetUser(ctx context.Context, id int64) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx,
		`SELECT id, username, display_name, is_admin, can_edit_instructions, disabled, created_at, updated_at FROM users WHERE id = ?`, id))
}

func (s *Store) GetUserByUsername(ctx context.Context, username string) (User, error) {
	u, err := normalizeUsername(username)
	if err != nil {
		return User{}, ErrNotFound
	}
	return scanUser(s.db.QueryRowContext(ctx,
		`SELECT id, username, display_name, is_admin, can_edit_instructions, disabled, created_at, updated_at FROM users WHERE username = ?`, u))
}

func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, username, display_name, is_admin, can_edit_instructions, disabled, created_at, updated_at FROM users ORDER BY is_admin DESC, username ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) CreateUser(ctx context.Context, username, displayName, password string, isAdmin, canEditInstructions bool) (User, error) {
	u, err := normalizeUsername(username)
	if err != nil {
		return User{}, err
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = u
	}
	hash, err := HashPassword(password)
	if err != nil {
		return User{}, err
	}
	if isAdmin {
		canEditInstructions = true
	}
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users(username, display_name, password_hash, is_admin, can_edit_instructions, disabled, created_at, updated_at)
		 VALUES(?, ?, ?, ?, ?, 0, ?, ?)`,
		u, displayName, hash, boolInt(isAdmin), boolInt(canEditInstructions), now, now)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return User{}, ErrDuplicate
		}
		return User{}, err
	}
	id, _ := res.LastInsertId()
	return s.GetUser(ctx, id)
}

func (s *Store) UpdateUser(ctx context.Context, id int64, displayName string, isAdmin, canEditInstructions, disabled bool) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	var curAdmin, curDisabled int
	var curUsername, curDisplay string
	err = tx.QueryRowContext(ctx, `SELECT username, display_name, is_admin, disabled FROM users WHERE id = ?`, id).
		Scan(&curUsername, &curDisplay, &curAdmin, &curDisabled)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	if curAdmin != 0 && curDisabled == 0 && (!isAdmin || disabled) {
		var activeAdmins int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE is_admin = 1 AND disabled = 0`).Scan(&activeAdmins); err != nil {
			return User{}, err
		}
		if activeAdmins <= 1 {
			return User{}, ErrLastAdmin
		}
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = curDisplay
	}
	if isAdmin {
		canEditInstructions = true
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := tx.ExecContext(ctx,
		`UPDATE users SET display_name = ?, is_admin = ?, can_edit_instructions = ?, disabled = ?, updated_at = ? WHERE id = ?`,
		displayName, boolInt(isAdmin), boolInt(canEditInstructions), boolInt(disabled), now, id); err != nil {
		return User{}, err
	}
	if disabled {
		if _, err := tx.ExecContext(ctx, "DELETE FROM api_tokens WHERE user_id=?", id); err != nil {
			return User{}, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
			return User{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return s.GetUser(ctx, id)
}

func (s *Store) ResetPassword(ctx context.Context, id int64, newPassword string) error {
	hash, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`, hash, now, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM api_tokens WHERE user_id=?", id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var curAdmin, curDisabled int
	err = tx.QueryRowContext(ctx, `SELECT is_admin, disabled FROM users WHERE id = ?`, id).Scan(&curAdmin, &curDisabled)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if curAdmin != 0 && curDisabled == 0 {
		var activeAdmins int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE is_admin = 1 AND disabled = 0`).Scan(&activeAdmins); err != nil {
			return err
		}
		if activeAdmins <= 1 {
			return ErrLastAdmin
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Authenticate(ctx context.Context, username, password string) (User, error) {
	u, err := normalizeUsername(username)
	if err != nil {
		_ = VerifyPassword(password, dummyHash)
		return User{}, ErrUnauthorized
	}
	var user User
	var hash string
	var isAdmin, canEdit, disabled int
	err = s.db.QueryRowContext(ctx,
		`SELECT id, username, display_name, password_hash, is_admin, can_edit_instructions, disabled, created_at, updated_at
		 FROM users WHERE username = ?`, u).
		Scan(&user.ID, &user.Username, &user.DisplayName, &hash, &isAdmin, &canEdit, &disabled, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		_ = VerifyPassword(password, dummyHash)
		return User{}, ErrUnauthorized
	}
	if !VerifyPassword(password, hash) || disabled != 0 {
		return User{}, ErrUnauthorized
	}
	user.IsAdmin = isAdmin != 0
	user.CanEditInstructions = canEdit != 0
	user.Disabled = false
	return user, nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *Store) CreateSession(ctx context.Context, userID int64, ttl time.Duration) (string, Session, error) {
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", Session{}, err
	}
	token := hex.EncodeToString(raw[:])
	now := time.Now().UTC()
	exp := now.Add(ttl)
	th := hashToken(token)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions(token_hash, user_id, created_at, expires_at, last_seen_at) VALUES(?, ?, ?, ?, ?)`,
		th, userID, now.Format(time.RFC3339), exp.Format(time.RFC3339), now.Format(time.RFC3339))
	if err != nil {
		return "", Session{}, err
	}
	return token, Session{TokenHash: th, UserID: userID, CreatedAt: now, ExpiresAt: exp, LastSeenAt: now}, nil
}

func (s *Store) LookupSession(ctx context.Context, token string) (Permissions, Session, error) {
	if strings.TrimSpace(token) == "" {
		return Permissions{}, Session{}, ErrUnauthorized
	}
	th := hashToken(token)
	var u User
	var isAdmin, canEdit, disabled int
	var createdStr, expStr, seenStr string
	err := s.db.QueryRowContext(ctx,
		`SELECT u.id, u.username, u.display_name, u.is_admin, u.can_edit_instructions, u.disabled, u.created_at, u.updated_at,
		        s.created_at, s.expires_at, s.last_seen_at
		 FROM sessions s JOIN users u ON u.id = s.user_id
		 WHERE s.token_hash = ?`, th).
		Scan(&u.ID, &u.Username, &u.DisplayName, &isAdmin, &canEdit, &disabled, &u.CreatedAt, &u.UpdatedAt, &createdStr, &expStr, &seenStr)
	if err != nil {
		return Permissions{}, Session{}, ErrUnauthorized
	}
	exp, err := time.Parse(time.RFC3339, expStr)
	if err != nil || time.Now().UTC().After(exp) || disabled != 0 {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, th)
		return Permissions{}, Session{}, ErrUnauthorized
	}
	u.IsAdmin = isAdmin != 0
	u.CanEditInstructions = canEdit != 0
	u.Disabled = false
	perms, err := s.PermissionsForUser(ctx, u)
	if err != nil {
		return Permissions{}, Session{}, err
	}
	created, _ := time.Parse(time.RFC3339, createdStr)
	seen, _ := time.Parse(time.RFC3339, seenStr)
	return perms, Session{TokenHash: th, UserID: u.ID, CreatedAt: created, ExpiresAt: exp, LastSeenAt: seen}, nil
}

func (s *Store) DeleteSession(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, hashToken(token))
	return err
}

func (s *Store) DeleteUserSessions(ctx context.Context, userID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

func (s *Store) PermissionsForUser(ctx context.Context, user User) (Permissions, error) {
	p := Permissions{User: user, Projects: map[string]ProjectGrant{}}
	if user.Disabled {
		return p, nil
	}
	if user.IsAdmin {
		p.AllProjects, p.AllEditTasks, p.AllMoveTasks = true, true, true
		return p, nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT tp.project, tp.can_view, tp.can_edit_tasks, tp.can_move_tasks
		 FROM team_members tm
		 JOIN team_projects tp ON tp.team_id = tm.team_id
		 WHERE tm.user_id = ?`, user.ID)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	for rows.Next() {
		var proj string
		var v, e, m int
		if err := rows.Scan(&proj, &v, &e, &m); err != nil {
			return p, err
		}
		canEdit := e != 0
		canMove := m != 0
		canView := v != 0 || canEdit || canMove
		if proj == "*" {
			p.AllProjects = p.AllProjects || canView
			p.AllEditTasks = p.AllEditTasks || canEdit
			p.AllMoveTasks = p.AllMoveTasks || canMove
			continue
		}
		cur := p.Projects[proj]
		cur.Project = proj
		cur.CanView = cur.CanView || canView
		cur.CanEditTasks = cur.CanEditTasks || canEdit
		cur.CanMoveTasks = cur.CanMoveTasks || canMove
		p.Projects[proj] = cur
	}
	return p, rows.Err()
}

func (s *Store) CreateTeam(ctx context.Context, name, description string) (Team, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return Team{}, ErrInvalidTeam
	}
	description = strings.TrimSpace(description)
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.ExecContext(ctx, `INSERT INTO teams(name, description, created_at) VALUES(?, ?, ?)`, name, description, now)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return Team{}, ErrDuplicate
		}
		return Team{}, err
	}
	id, _ := res.LastInsertId()
	return Team{ID: id, Name: name, Description: description, CreatedAt: now}, nil
}

func (s *Store) DeleteTeam(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM teams WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) AddTeamMember(ctx context.Context, teamID, userID int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO team_members(team_id, user_id) VALUES(?, ?)`, teamID, userID)
	return err
}

func (s *Store) RemoveTeamMember(ctx context.Context, teamID, userID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM team_members WHERE team_id = ? AND user_id = ?`, teamID, userID)
	return err
}

func (s *Store) SetTeamProjectGrant(ctx context.Context, teamID int64, project string, canView, canEditTasks, canMoveTasks bool) error {
	project = strings.TrimSpace(project)
	if !projectRE.MatchString(project) {
		return ErrInvalidProject
	}
	if !canView && !canEditTasks && !canMoveTasks {
		return s.RemoveTeamProjectGrant(ctx, teamID, project)
	}
	if canEditTasks || canMoveTasks {
		canView = true
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO team_projects(team_id, project, can_view, can_edit_tasks, can_move_tasks)
		 VALUES(?, ?, ?, ?, ?)
		 ON CONFLICT(team_id, project) DO UPDATE SET
		   can_view = excluded.can_view,
		   can_edit_tasks = excluded.can_edit_tasks,
		   can_move_tasks = excluded.can_move_tasks`,
		teamID, project, boolInt(canView), boolInt(canEditTasks), boolInt(canMoveTasks))
	return err
}

func (s *Store) RemoveTeamProjectGrant(ctx context.Context, teamID int64, project string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM team_projects WHERE team_id = ? AND project = ?`, teamID, project)
	return err
}

func (s *Store) ListTeams(ctx context.Context) ([]Team, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, description, created_at FROM teams ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	teams := []Team{}
	index := map[int64]int{}
	for rows.Next() {
		var t Team
		if err := rows.Scan(&t.ID, &t.Name, &t.Description, &t.CreatedAt); err != nil {
			return nil, err
		}
		index[t.ID] = len(teams)
		teams = append(teams, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	mRows, err := s.db.QueryContext(ctx,
		`SELECT tm.team_id, u.id, u.username, u.display_name, u.is_admin, u.can_edit_instructions, u.disabled, u.created_at, u.updated_at
		 FROM team_members tm JOIN users u ON u.id = tm.user_id ORDER BY u.username ASC`)
	if err != nil {
		return nil, err
	}
	defer mRows.Close()
	for mRows.Next() {
		var tid int64
		var u User
		var isAdmin, canEdit, disabled int
		if err := mRows.Scan(&tid, &u.ID, &u.Username, &u.DisplayName, &isAdmin, &canEdit, &disabled, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, err
		}
		u.IsAdmin = isAdmin != 0
		u.CanEditInstructions = canEdit != 0
		u.Disabled = disabled != 0
		if idx, ok := index[tid]; ok {
			teams[idx].Members = append(teams[idx].Members, u)
		}
	}
	if err := mRows.Err(); err != nil {
		return nil, err
	}
	gRows, err := s.db.QueryContext(ctx,
		`SELECT team_id, project, can_view, can_edit_tasks, can_move_tasks FROM team_projects ORDER BY project ASC`)
	if err != nil {
		return nil, err
	}
	defer gRows.Close()
	for gRows.Next() {
		var tid int64
		var g ProjectGrant
		var v, e, m int
		if err := gRows.Scan(&tid, &g.Project, &v, &e, &m); err != nil {
			return nil, err
		}
		g.CanView, g.CanEditTasks, g.CanMoveTasks = v != 0, e != 0, m != 0
		if idx, ok := index[tid]; ok {
			teams[idx].Grants = append(teams[idx].Grants, g)
		}
	}
	return teams, gRows.Err()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
