package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

type Token struct {
	ID, UserID      int64
	Project         string
	Create, Handoff bool
	Expires         int64
}

func (t Token) Actor() string  { return "token:" + strconv.FormatInt(t.ID, 10) }
func (t Token) Expiry() string { return time.Unix(t.Expires, 0).UTC().Format(time.DateOnly) }

func (s *Store) Mint(ctx context.Context, p Permissions, project string, create, handoff bool) (string, Token, error) {
	if project == "*" || !projectRE.MatchString(project) || !p.CanViewProject(project) || ((create || handoff) && !p.CanEditTasks(project)) {
		return "", Token{}, ErrUnauthorized
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", Token{}, err
	}
	key := "pe_" + hex.EncodeToString(raw[:])
	t := Token{UserID: p.User.ID, Project: project, Create: create, Handoff: handoff, Expires: time.Now().Add(30 * 24 * time.Hour).Unix()}
	result, err := s.db.ExecContext(ctx, "INSERT INTO api_tokens(user_id,digest,project,can_create,can_handoff,expires) VALUES(?,?,?,?,?,?)", t.UserID, hashToken(key), project, create, handoff, t.Expires)
	if err != nil {
		return "", Token{}, err
	}
	t.ID, err = result.LastInsertId()
	return key, t, err
}

func (s *Store) Tokens(ctx context.Context, user int64) ([]Token, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,project,can_create,can_handoff,expires FROM api_tokens WHERE user_id=? AND expires>? ORDER BY id DESC", user, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Token
	for rows.Next() {
		t := Token{UserID: user}
		if err := rows.Scan(&t.ID, &t.Project, &t.Create, &t.Handoff, &t.Expires); err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

func (s *Store) Revoke(ctx context.Context, user, id int64) error {
	r, err := s.db.ExecContext(ctx, "DELETE FROM api_tokens WHERE user_id=? AND id=?", user, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// LookupToken deliberately drops admin and wildcard permissions. Re-evaluate
// both the token and user grants at the point of use, including writer locks.
func (s *Store) LookupToken(ctx context.Context, key string) (Permissions, Token, error) {
	var t Token
	denied := Permissions{}
	if len(key) != 67 || !strings.HasPrefix(key, "pe_") {
		return denied, t, ErrUnauthorized
	}
	err := s.db.QueryRowContext(ctx, "SELECT id,user_id,project,can_create,can_handoff,expires FROM api_tokens WHERE digest=? AND expires>?", hashToken(key), time.Now().Unix()).Scan(&t.ID, &t.UserID, &t.Project, &t.Create, &t.Handoff, &t.Expires)
	if err != nil {
		return denied, Token{}, ErrUnauthorized
	}
	user, err := s.GetUser(ctx, t.UserID)
	if err != nil || user.Disabled {
		return denied, Token{}, ErrUnauthorized
	}
	live, err := s.PermissionsForUser(ctx, user)
	if err != nil || !live.CanViewProject(t.Project) {
		return denied, Token{}, ErrUnauthorized
	}
	edit := live.CanEditTasks(t.Project)
	t.Create = t.Create && edit
	t.Handoff = t.Handoff && edit
	user.IsAdmin, user.CanEditInstructions = false, false
	grant := ProjectGrant{Project: t.Project, CanView: true, CanEditTasks: t.Create || t.Handoff}
	return Permissions{User: user, Projects: map[string]ProjectGrant{t.Project: grant}}, t, nil
}
