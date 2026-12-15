package auth

import (
	"path/filepath"
	"testing"
)

func TestScopedTokens(t *testing.T) {
	ctx := t.Context()
	s, err := Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	user, err := s.EnsureBootstrapAdmin(ctx, "admin", "fixture-password-long-enough")
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.PermissionsForUser(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Mint(ctx, p, "*", true, true); err == nil {
		t.Fatal("wildcard")
	}
	key, token, err := s.Mint(ctx, p, "demo", false, true)
	if err != nil {
		t.Fatal(err)
	}
	scoped, live, err := s.LookupToken(ctx, key)
	if err != nil || live.Create || !live.Handoff || scoped.CanViewProject("other") || scoped.CanManageTeams() || scoped.CanMoveTasks("demo") {
		t.Fatal(scoped, live, err)
	}
	if err = s.Revoke(ctx, user.ID+1, token.ID); err == nil {
		t.Fatal("revoked another user's token")
	}
	if err = s.Revoke(ctx, user.ID, token.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.LookupToken(ctx, key); err == nil {
		t.Fatal("revoked token still valid")
	}
}
