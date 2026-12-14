package auth

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreAuthPermissionsAndLastAdmin(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "state", "auth.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	info, err := os.Stat(dbPath)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("auth db permissions not private: %v %o", err, info.Mode().Perm())
	}

	admin, err := store.EnsureBootstrapAdmin(ctx, "admin", "bootstrap-admin-secret-123456")
	if err != nil || !admin.IsAdmin || !admin.CanEditInstructions {
		t.Fatalf("bootstrap admin failed: %+v %v", admin, err)
	}
	// Last admin cannot be demoted, disabled, or deleted.
	if _, err := store.UpdateUser(ctx, admin.ID, "Admin", false, true, false); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("expected ErrLastAdmin on demote, got %v", err)
	}
	if _, err := store.UpdateUser(ctx, admin.ID, "Admin", true, true, true); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("expected ErrLastAdmin on disable, got %v", err)
	}
	if err := store.DeleteUser(ctx, admin.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("expected ErrLastAdmin on delete, got %v", err)
	}

	alice, err := store.CreateUser(ctx, "alice", "Alice", "alice-password-123", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Authenticate(ctx, "alice", "wrong-password"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("wrong password accepted: %v", err)
	}
	authed, err := store.Authenticate(ctx, "alice", "alice-password-123")
	if err != nil || authed.ID != alice.ID {
		t.Fatalf("valid auth failed: %v", err)
	}
	token, _, err := store.CreateSession(ctx, alice.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	// Multi-team union grants.
	t1, err := store.CreateTeam(ctx, "Core", "Core team")
	if err != nil {
		t.Fatal(err)
	}
	t2, err := store.CreateTeam(ctx, "Ops", "Ops team")
	if err != nil {
		t.Fatal(err)
	}
	_ = store.AddTeamMember(ctx, t1.ID, alice.ID)
	_ = store.AddTeamMember(ctx, t2.ID, alice.ID)
	_ = store.SetTeamProjectGrant(ctx, t1.ID, "demo", true, true, false)
	_ = store.SetTeamProjectGrant(ctx, t2.ID, "demo", true, false, true)
	_ = store.SetTeamProjectGrant(ctx, t2.ID, "infra", true, false, false)

	perms, _, err := store.LookupSession(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if !perms.CanViewProject("demo") || !perms.CanEditTasks("demo") || !perms.CanMoveTasks("demo") {
		t.Fatalf("multi-team union failed on demo: %+v", perms)
	}
	if !perms.CanViewProject("infra") || perms.CanEditTasks("infra") || perms.CanViewProject("secret") {
		t.Fatalf("project visibility scoping failed: %+v", perms)
	}
	if perms.CanEditInstructions() {
		t.Fatal("alice should not have instruction editing yet")
	}
	if !perms.CanTransferActiveClaim("alice") || perms.CanTransferActiveClaim("bob") {
		t.Fatal("active claim ownership check wrong")
	}

	// Grant and revoke instruction editing takes effect immediately on next session lookup.
	if _, err := store.UpdateUser(ctx, alice.ID, "Alice", false, true, false); err != nil {
		t.Fatal(err)
	}
	perms, _, err = store.LookupSession(ctx, token)
	if err != nil || !perms.CanEditInstructions() {
		t.Fatal("instruction grant did not take effect immediately")
	}
	if _, err := store.UpdateUser(ctx, alice.ID, "Alice", false, false, false); err != nil {
		t.Fatal(err)
	}
	perms, _, err = store.LookupSession(ctx, token)
	if err != nil || perms.CanEditInstructions() {
		t.Fatal("instruction revoke did not take effect immediately")
	}

	// Disabling user immediately invalidates session.
	if _, err := store.UpdateUser(ctx, alice.ID, "Alice", false, false, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.LookupSession(ctx, token); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("disabled user session remained valid: %v", err)
	}
}

func TestRateLimiter(t *testing.T) {
	rl := NewRateLimiter(time.Minute, 2, 4)
	if !rl.Allow("127.0.0.1", "alice") {
		t.Fatal("fresh pair blocked")
	}
	rl.RecordFailure("127.0.0.1", "alice")
	rl.RecordFailure("127.0.0.1", "alice")
	if rl.Allow("127.0.0.1", "alice") {
		t.Fatal("pair should be rate limited")
	}
	if !rl.Allow("127.0.0.1", "bob") {
		t.Fatal("different user should still be allowed within IP budget")
	}
	rl.RecordSuccess("127.0.0.1", "alice")
	if !rl.Allow("127.0.0.1", "alice") {
		t.Fatal("pair not cleared on success")
	}
}
