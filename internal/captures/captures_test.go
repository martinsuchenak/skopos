package captures

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/db"
	_ "modernc.org/sqlite"
)

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "c.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.RunMigrations(conn); err != nil {
		t.Fatal(err)
	}
	return conn
}

func as(p *auth.Principal) context.Context { return auth.WithPrincipal(context.Background(), p) }

func person(name string, ws ...string) *auth.Principal {
	p := &auth.Principal{KeyID: "k-" + name, Person: name, Workspaces: map[string]struct{}{}}
	for _, w := range ws {
		p.Workspaces[w] = struct{}{}
	}
	return p
}

func TestMask(t *testing.T) {
	for _, tc := range []struct{ in, gone, kept string }{
		{"use ghp_ABCDEFGHIJKLMNOPQRSTUVWX12345 for it", "ghp_ABCDEF", "use"},
		{"export ANTHROPIC_API_KEY=sk-ant-api03-abcdefghijklmnopqrstuvwxyz", "abcdefghijkl", "ANTHROPIC_API_KEY="},
		{"curl -H 'Authorization: Bearer abcdef0123456789xyz' x", "abcdef0123456789xyz", "Bearer"},
		{"DB_PASSWORD=hunter2hunter2 go test", "hunter2", "DB_PASSWORD="},
		{`{"token": "s3cr3t-value"}`, "s3cr3t", `"token"`},
		{"postgres://app:pa55word@db:5432/x", "pa55word", "postgres://app:"},
		{"-----BEGIN RSA PRIVATE KEY-----\nMIIabc\n-----END RSA PRIVATE KEY-----", "MIIabc", ""},
		{"key AKIAABCDEFGHIJKLMNOP here", "AKIAABCDEFGHIJKLMNOP", "key"},
		{"random Xy7Qp2Lm9Rt4Vb8Nc3Kd6Fg1Hj5Sw0Ze token", "Xy7Qp2Lm9Rt4", "random"},
	} {
		got := Mask(tc.in)
		if strings.Contains(got, tc.gone) || !strings.Contains(got, Masked) || !strings.Contains(got, tc.kept) {
			t.Errorf("Mask(%q) = %q", tc.in, got)
		}
	}
	// What an operator writes about code stays.
	for _, keep := range []string{
		"no, use the service layer — see internal/runs/storage.go:120",
		"revert to commit 3a86acf0c43c57e2499c4220230d81c5d3e00aa1",
		"rename TestIntegrationMCPServersForRuns to something shorter",
		"set token_env to GITHUB_TOKEN in the push block",
		"the run 01a21b01-a540-7b1c-bc0a-6468cd05db88 failed",
	} {
		if got := Mask(keep); got != keep {
			t.Errorf("Mask(%q) = %q, want it unchanged", keep, got)
		}
	}
}

func TestCaptureAndRead(t *testing.T) {
	s := NewService(testDB(t))
	ann := person("ann", "github.com/acme/app")
	c, err := s.Capture(as(ann), Input{WorkspaceID: "github.com/acme/app", Branch: "main", Agent: "claude-code", Prompt: "no, table-driven tests please", Context: strings.Repeat("x", MaxContext+10) + "the end"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Person != "ann" || c.KeyID != "k-ann" || !strings.HasSuffix(c.Context, "the end") || len(c.Context) > MaxContext+20 {
		t.Fatalf("capture = %+v", c)
	}
	if _, err := s.Capture(as(person("bob", "github.com/acme/app")), Input{Prompt: "always run task check"}); err != nil {
		t.Fatal(err)
	}

	// Each person reads their own; root anyone's.
	got, err := s.List(as(ann), Filter{})
	if err != nil || len(got) != 1 || got[0].ID != c.ID {
		t.Fatalf("ann's list = %+v, %v", got, err)
	}
	if _, err := s.List(as(ann), Filter{Person: "bob"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("ann reading bob's: %v", err)
	}
	root := &auth.Principal{Root: true}
	if got, err := s.List(as(root), Filter{Person: "bob"}); err != nil || len(got) != 1 {
		t.Fatalf("root reading bob's = %+v, %v", got, err)
	}

	// Someone else's capture reads as not found.
	if err := s.Delete(as(person("bob")), c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob deleting ann's: %v", err)
	}
	if err := s.Delete(as(ann), c.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Forget(as(root), "bob"); err != nil || n != 1 {
		t.Fatalf("forget = %d, %v", n, err)
	}
}

func TestCaptureRefusals(t *testing.T) {
	s := NewService(testDB(t))
	for name, tc := range map[string]struct {
		p   *auth.Principal
		in  Input
		err error
	}{
		"no principal":      {nil, Input{Prompt: "x"}, ErrNoPerson},
		"run token":         {&auth.Principal{KeyID: "run:1", Run: &auth.RunIdentity{ID: "1"}, Person: "ann"}, Input{Prompt: "x"}, ErrNoPerson},
		"worker key":        {&auth.Principal{KeyID: "w", Worker: true, Person: "ann"}, Input{Prompt: "x"}, ErrNoPerson},
		"key without one":   {&auth.Principal{KeyID: "k"}, Input{Prompt: "x"}, ErrNoPerson},
		"empty prompt":      {person("ann"), Input{Prompt: "  "}, ErrInvalidInput},
		"foreign workspace": {person("ann", "github.com/acme/app"), Input{Prompt: "x", WorkspaceID: "github.com/acme/other"}, ErrForbidden},
		"two-line branch":   {person("ann"), Input{Prompt: "x", Branch: "a\nb"}, ErrInvalidInput},
	} {
		if _, err := s.Capture(as(tc.p), tc.in); !errors.Is(err, tc.err) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.err)
		}
	}
	// Root without an owner records as root; with one, as the owner.
	c, err := s.Capture(as(&auth.Principal{Root: true}), Input{Prompt: "x"})
	if err != nil || c.Person != RootPerson {
		t.Fatalf("root = %+v, %v", c, err)
	}
	c, err = s.Capture(as(&auth.Principal{Root: true, Person: "ann"}), Input{Prompt: "x"})
	if err != nil || c.Person != "ann" {
		t.Fatalf("root with owner = %+v, %v", c, err)
	}
}

func TestPrune(t *testing.T) {
	conn := testDB(t)
	s := NewService(conn)
	now := time.Now()
	s.now = func() time.Time { return now.Add(-100 * 24 * time.Hour) }
	if _, err := s.Capture(as(person("ann")), Input{Prompt: "old"}); err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return now }
	if _, err := s.Capture(as(person("ann")), Input{Prompt: "new"}); err != nil {
		t.Fatal(err)
	}
	if n, err := Prune(context.Background(), conn, now.Add(-90*24*time.Hour)); err != nil || n != 1 {
		t.Fatalf("prune = %d, %v", n, err)
	}
	got, _ := s.List(as(person("ann")), Filter{})
	if len(got) != 1 || got[0].Prompt != "new" {
		t.Fatalf("left = %+v", got)
	}
}

// A credential the prompt's cut would run through is masked whole first.
func TestMaskBeforeCut(t *testing.T) {
	svc := NewService(testDB(t))
	token := "ghp_" + strings.Repeat("A1b2", 9)
	prompt := strings.Repeat("x", MaxPrompt-10) + " " + token
	c, err := svc.Capture(as(person("ann")), Input{Prompt: prompt, Context: token + " " + strings.Repeat("y", MaxContext)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.Prompt, "ghp_") || strings.Contains(c.Context, "A1b2") {
		t.Fatalf("a piece of the token survived the cut: %q … %q", c.Prompt[len(c.Prompt)-40:], c.Context[:40])
	}
}

// A prompt sent after its session keeps its own time (within 30 days) and
// is recorded once per source id.
func TestCaptureSourceAndTime(t *testing.T) {
	s := NewService(testDB(t))
	ann := person("ann")
	at := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Millisecond)
	c, err := s.Capture(as(ann), Input{Prompt: "no", SourceID: "opencode:m1", CapturedAt: at})
	if err != nil || !c.CapturedAt.Equal(at) {
		t.Fatalf("capture = %+v, %v", c, err)
	}
	if _, err := s.Capture(as(ann), Input{Prompt: "no", SourceID: "opencode:m1", CapturedAt: at}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("again: %v", err)
	}
	// Another person's prompt with the same id is theirs.
	if _, err := s.Capture(as(person("bob")), Input{Prompt: "no", SourceID: "opencode:m1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Capture(as(ann), Input{Prompt: "old", CapturedAt: time.Now().Add(-31 * 24 * time.Hour)}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("too old: %v", err)
	}
	if _, err := s.Capture(as(ann), Input{Prompt: "later", CapturedAt: time.Now().Add(time.Hour)}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("future: %v", err)
	}
}
