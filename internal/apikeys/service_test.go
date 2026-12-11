package apikeys

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/martinsuchenak/skopos/internal/auth"
)

func seedWorkspace(t *testing.T, s *Storage, id string) {
	t.Helper()
	if _, err := s.db.ExecContext(context.Background(),
		`INSERT INTO workspaces (id, name, git_url, created_at) VALUES (?, '', '', ?)`, id, formatTime(timeNowUTC())); err != nil {
		t.Fatal(err)
	}
}

func TestServiceCreateValidation(t *testing.T) {
	st := testStorage(t)
	svc := NewService(st)
	ctx := context.Background()
	seedWorkspace(t, st, "ws-a")

	for _, tc := range []struct {
		name  string
		input CreateInput
	}{
		{"missing name", CreateInput{Workspaces: []string{"ws-a"}}},
		{"no scope", CreateInput{Name: "x"}},
		{"star mixed with list", CreateInput{Name: "x", Workspaces: []string{"*", "ws-a"}}},
		{"unknown workspace", CreateInput{Name: "x", Workspaces: []string{"nope"}}},
		{"name too long", CreateInput{Name: strings.Repeat("n", 101), Workspaces: []string{"ws-a"}}},
		{"a worker key with approver", CreateInput{Name: "x", Workspaces: []string{"ws-a"}, Worker: true, Approver: true}},
		{"a worker key with admin", CreateInput{Name: "x", Workspaces: []string{"ws-a"}, Worker: true, Admin: true}},
	} {
		if _, err := svc.Create(ctx, tc.input); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: expected ErrInvalidInput, got %v", tc.name, err)
		}
	}
}

func TestServiceCreateAndLookup(t *testing.T) {
	st := testStorage(t)
	svc := NewService(st)
	ctx := context.Background()
	seedWorkspace(t, st, "ws-a")
	seedWorkspace(t, st, "ws-b")

	// "*" scope, deduped duplicates tolerated.
	result, err := svc.Create(ctx, CreateInput{Name: "all-key", Workspaces: []string{"*"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result.Secret, "sk_") || len(result.Secret) != 46 {
		t.Fatalf("unexpected secret shape: %q", result.Secret)
	}
	if result.Key.Prefix != result.Secret[:14] {
		t.Fatalf("prefix must be the secret head, got %q", result.Key.Prefix)
	}
	if !result.Key.AllWorkspaces {
		t.Fatal("expected all-workspaces scope")
	}

	scoped, err := svc.Create(ctx, CreateInput{Name: "ci", Workspaces: []string{"ws-a", "ws-a", "ws-b"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(scoped.Key.Workspaces) != 2 {
		t.Fatalf("duplicates must be deduped, got %v", scoped.Key.Workspaces)
	}

	// Both keys authenticate via the storage lookup path.
	info, err := st.LookupKey(ctx, hashOf(t, scoped.Secret))
	if err != nil || info == nil || info.ID != scoped.Key.ID || len(info.Workspaces) != 2 {
		t.Fatalf("lookup mismatch: %+v err %v", info, err)
	}
}

func TestServiceRevokeLifecycle(t *testing.T) {
	st := testStorage(t)
	svc := NewService(st)
	ctx := context.Background()
	seedWorkspace(t, st, "ws-a")

	result, err := svc.Create(ctx, CreateInput{Name: "temp", Workspaces: []string{"ws-a"}})
	if err != nil {
		t.Fatal(err)
	}

	keys, err := svc.List(ctx)
	if err != nil || len(keys) != 1 {
		t.Fatalf("list: %v %+v", err, keys)
	}

	if err := svc.Revoke(ctx, result.Key.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	// Revoked key no longer authenticates.
	if info, _ := st.LookupKey(ctx, hashOf(t, result.Secret)); info != nil {
		t.Fatal("revoked key must not resolve")
	}
	// Idempotent second revoke; unknown id -> ErrNotFound.
	if err := svc.Revoke(ctx, result.Key.ID); err != nil {
		t.Fatalf("second revoke must be a no-op: %v", err)
	}
	if err := svc.Revoke(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	// List still shows the revoked row (audit).
	keys, _ = svc.List(ctx)
	if len(keys) != 1 || keys[0].RevokedAt == nil {
		t.Fatalf("revoked key must remain listed: %+v", keys)
	}
}

func hashOf(t *testing.T, secret string) string {
	t.Helper()
	return HashKeyForTest(secret)
}

func TestServiceUpdateAndDelete(t *testing.T) {
	st := testStorage(t)
	svc := NewService(st)
	ctx := context.Background()
	seedWorkspace(t, st, "ws-a")
	seedWorkspace(t, st, "ws-b")

	created, err := svc.Create(ctx, CreateInput{Name: "orig", Workspaces: []string{"ws-a"}})
	if err != nil {
		t.Fatal(err)
	}

	// validation matrix
	newName := ""
	for _, tc := range []struct {
		name  string
		input UpdateInput
	}{
		{"empty name", UpdateInput{Name: &newName}},
		{"no scope", UpdateInput{Workspaces: []string{}}},
		{"star mixed", UpdateInput{Workspaces: []string{"*", "ws-a"}}},
		{"unknown workspace", UpdateInput{Workspaces: []string{"nope"}}},
	} {
		if _, err := svc.Update(ctx, created.Key.ID, tc.input); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: expected ErrInvalidInput, got %v", tc.name, err)
		}
	}

	// partial: rename only keeps scope
	rename := "renamed"
	key, err := svc.Update(ctx, created.Key.ID, UpdateInput{Name: &rename})
	if err != nil || key.Name != "renamed" || len(key.Workspaces) != 1 || key.Workspaces[0] != "ws-a" {
		t.Fatalf("rename: %+v %v", key, err)
	}

	// scope change takes effect immediately for the secret's hash
	key, err = svc.Update(ctx, created.Key.ID, UpdateInput{Workspaces: []string{"ws-b"}})
	if err != nil || key.AllWorkspaces || len(key.Workspaces) != 1 || key.Workspaces[0] != "ws-b" {
		t.Fatalf("rescope: %+v %v", key, err)
	}
	info, _ := st.LookupKey(ctx, hashOf(t, created.Secret))
	if info == nil || len(info.Workspaces) != 1 || info.Workspaces[0] != "ws-b" {
		t.Fatalf("lookup after rescope: %+v", info)
	}
	// widened to all
	key, err = svc.Update(ctx, created.Key.ID, UpdateInput{Workspaces: []string{"*"}})
	if err != nil || !key.AllWorkspaces {
		t.Fatalf("widen: %+v %v", key, err)
	}

	// revoked keys are frozen
	if err := svc.Revoke(ctx, created.Key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(ctx, created.Key.ID, UpdateInput{Name: &rename}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("revoked key must be frozen, got %v", err)
	}

	// hard delete removes the row entirely
	if err := svc.Delete(ctx, created.Key.ID); err != nil {
		t.Fatal(err)
	}
	keys, _ := svc.List(ctx)
	for _, k := range keys {
		if k.ID == created.Key.ID {
			t.Fatal("hard-deleted key still listed")
		}
	}
	if err := svc.Delete(ctx, created.Key.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

// A worker key: the flag is stored, reaches the principal a request is
// authenticated as, can be given to a key a worker already has, and never
// sits beside the approver or the admin permission.
func TestWorkerKeyFlag(t *testing.T) {
	st := testStorage(t)
	svc := NewService(st)
	ctx := context.Background()
	seedWorkspace(t, st, "ws-a")

	plain, err := svc.Create(ctx, CreateInput{Name: "worker-vm1", Workspaces: []string{"ws-a"}})
	if err != nil || plain.Key.Worker {
		t.Fatalf("a key is not a worker key unless asked: %+v %v", plain, err)
	}
	info, err := st.LookupKey(ctx, auth.HashKey(plain.Secret))
	if err != nil || info == nil || info.Worker {
		t.Fatalf("lookup of a plain key: %+v %v", info, err)
	}
	yes, no := true, false
	updated, err := svc.Update(ctx, plain.Key.ID, UpdateInput{Worker: &yes})
	if err != nil || !updated.Worker {
		t.Fatalf("marking a key a worker already has: %+v %v", updated, err)
	}
	if info, _ = st.LookupKey(ctx, auth.HashKey(plain.Secret)); info == nil || !info.Worker {
		t.Fatalf("the same secret now authenticates as a worker key: %+v", info)
	}
	if listed, _ := svc.List(ctx); len(listed) != 1 || !listed[0].Worker {
		t.Fatalf("the listing shows it: %+v", listed)
	}
	// Not together with approver or admin, whichever comes second.
	if _, err := svc.Update(ctx, plain.Key.ID, UpdateInput{Approver: &yes}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("approver on a worker key: %v", err)
	}
	if _, err := svc.Update(ctx, plain.Key.ID, UpdateInput{Admin: &yes}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("admin on a worker key: %v", err)
	}
	approver, err := svc.Create(ctx, CreateInput{Name: "alex", Workspaces: []string{"ws-a"}, Approver: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(ctx, approver.Key.ID, UpdateInput{Worker: &yes}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("worker on an approver key: %v", err)
	}
	// Swapping in one edit is fine.
	if k, err := svc.Update(ctx, approver.Key.ID, UpdateInput{Worker: &yes, Approver: &no}); err != nil || !k.Worker || k.Approver {
		t.Fatalf("approver off and worker on in one edit: %+v %v", k, err)
	}
	if k, err := svc.Update(ctx, plain.Key.ID, UpdateInput{Worker: &no}); err != nil || k.Worker {
		t.Fatalf("an ordinary key again: %+v %v", k, err)
	}
}

func TestKeyPerson(t *testing.T) {
	st := testStorage(t)
	svc := NewService(st)
	ctx := context.Background()
	seedWorkspace(t, st, "ws-a")

	k, err := svc.Create(ctx, CreateInput{Name: "laptop", Workspaces: []string{"ws-a"}, Person: "  Ann  "})
	if err != nil || k.Key.Person != "Ann" {
		t.Fatalf("create with a person: %+v %v", k, err)
	}
	if info, _ := st.LookupKey(ctx, auth.HashKey(k.Secret)); info == nil || info.Person != "Ann" {
		t.Fatalf("lookup carries the person: %+v", info)
	}
	other := "Bea"
	if u, err := svc.Update(ctx, k.Key.ID, UpdateInput{Person: &other}); err != nil || u.Person != "Bea" {
		t.Fatalf("change the person: %+v %v", u, err)
	}
	// Another edit leaves it alone; "" clears it.
	name := "laptop-2"
	if u, err := svc.Update(ctx, k.Key.ID, UpdateInput{Name: &name}); err != nil || u.Person != "Bea" {
		t.Fatalf("an unrelated edit: %+v %v", u, err)
	}
	none := ""
	if u, err := svc.Update(ctx, k.Key.ID, UpdateInput{Person: &none}); err != nil || u.Person != "" {
		t.Fatalf("clear the person: %+v %v", u, err)
	}
	if listed, _ := svc.List(ctx); len(listed) != 1 || listed[0].Person != "" {
		t.Fatalf("listing: %+v", listed)
	}
	bad := "two\nlines"
	if _, err := svc.Update(ctx, k.Key.ID, UpdateInput{Person: &bad}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("a two-line person: %v", err)
	}
	if _, err := svc.Create(ctx, CreateInput{Name: "x", Workspaces: []string{"ws-a"}, Person: strings.Repeat("a", MaxPersonLen+1)}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("a long person: %v", err)
	}
	if _, err := svc.Create(ctx, CreateInput{Name: "y", Workspaces: []string{"ws-a"}, Person: "Root"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("the reserved person root: %v", err)
	}
}
