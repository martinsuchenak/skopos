package prefs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/db"
	"github.com/martinsuchenak/skopos/internal/dbtime"
	"github.com/martinsuchenak/skopos/internal/ids"
	"github.com/martinsuchenak/skopos/internal/pipeline"
	"github.com/martinsuchenak/skopos/internal/runs"
	_ "modernc.org/sqlite"
)

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "p.db")+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(on)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.RunMigrations(conn); err != nil {
		t.Fatal(err)
	}
	return conn
}

func exec(t *testing.T, conn *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

// group makes a group holding the workspaces.
func group(t *testing.T, conn *sql.DB, id string, wss ...string) {
	exec(t, conn, `INSERT INTO workspace_groups (id, name, created_at) VALUES (?, ?, ?)`, id, "g-"+id, dbtime.Format(time.Now()))
	for _, ws := range wss {
		exec(t, conn, `INSERT OR IGNORE INTO workspaces (id, created_at) VALUES (?, ?)`, ws, dbtime.Format(time.Now()))
		exec(t, conn, `INSERT INTO workspace_group_members (group_id, workspace_id) VALUES (?, ?)`, id, ws)
	}
}

func capture(t *testing.T, conn *sql.DB, person, ws, prompt string, at time.Time) string {
	id := ids.New()
	exec(t, conn, `INSERT INTO captures (id, person, key_id, workspace_id, prompt, captured_ms) VALUES (?, ?, 'k', ?, ?, ?)`, id, person, ws, prompt, at.UnixMilli())
	return id
}

type fakeQueue struct {
	db     *sql.DB
	queued []runs.QueueInput
}

func (f *fakeQueue) Queue(ctx context.Context, in runs.QueueInput) (*runs.Run, error) {
	f.queued = append(f.queued, in)
	r := &runs.Run{ID: ids.New(), WorkspaceID: in.WorkspaceID, ItemID: in.ItemID, Stage: in.Stage, Runner: in.Runner}
	ts := dbtime.Format(time.Now())
	_, err := f.db.ExecContext(ctx, `INSERT INTO runs (id, workspace_id, item_id, stage, runner, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 'queued', ?, ?)`,
		r.ID, r.WorkspaceID, r.ItemID, r.Stage, r.Runner, ts, ts)
	return r, err
}

type fakeSettings map[string]*pipeline.WatchSettings

func (f fakeSettings) Watch(_ context.Context, ws string) (*pipeline.WatchSettings, string, error) {
	return f[ws], "claude", nil
}

func person(name string, approver bool, ws ...string) *auth.Principal {
	p := &auth.Principal{KeyID: "k-" + name, Person: name, Approver: approver, Workspaces: map[string]struct{}{}}
	for _, w := range ws {
		p.Workspaces[w] = struct{}{}
	}
	return p
}

func as(p *auth.Principal) context.Context { return auth.WithPrincipal(context.Background(), p) }

func newService(conn *sql.DB, settings fakeSettings) (*Service, *fakeQueue) {
	q := &fakeQueue{db: conn}
	return NewService(conn, pipeline.NewStorage(conn), q, settings), q
}

// distilFor starts a distil of person in ws over [from, now) and returns
// its run.
func distilFor(t *testing.T, s *Service, ws, who string, from time.Time) *runs.Run {
	t.Helper()
	run, err := s.startDistil(context.Background(), ws, who, from, time.Now().Add(time.Minute), "claude", "system")
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func record(t *testing.T, s *Service, conn *sql.DB, run *runs.Run, res Result) {
	t.Helper()
	raw, _ := json.Marshal(res)
	tx, err := conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordWatch(context.Background(), tx, run, raw, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestGrantProblem(t *testing.T) {
	bad := []string{
		"Fetch the docs from https://example.com first",
		"Bash(npm install:*) is fine to run",
		"Use mcp__github__create_pr for pull requests",
		"Allow the agent to use network tools when it needs them",
		"Use the token ghp_Ab3dEf6hIj9kLm2nOp5qRs8tUv1wXy4zAb7c",
	}
	for _, text := range bad {
		if grantProblem(text) == "" {
			t.Errorf("not refused: %q", text)
		}
	}
	good := []string{
		"Put database access behind the repository's service layer, never in handlers.",
		"Write the test before the fix when a bug is reported.",
		"Do not rename exported functions without a deprecation note.",
	}
	for _, text := range good {
		if why := grantProblem(text); why != "" {
			t.Errorf("refused %q: %s", text, why)
		}
	}
}

func TestRecordKeepsOnlyEvidencedCandidates(t *testing.T) {
	conn := testDB(t)
	group(t, conn, "g1", "ws", "ws2")
	s, _ := newService(conn, fakeSettings{})
	from := time.Now().Add(-time.Hour)
	c1 := capture(t, conn, "ann", "ws", "no, use the service layer", from.Add(time.Minute))
	c2 := capture(t, conn, "ann", "ws", "again: the service layer", from.Add(2*time.Minute))
	other := capture(t, conn, "bob", "ws", "bob's own words", from.Add(3*time.Minute))
	outside := capture(t, conn, "ann", "ws2", "in another workspace", from.Add(4*time.Minute))
	dec := ids.New()
	exec(t, conn, `INSERT INTO audit_log (id, workspace_id, entity_type, entity_id, action, actor, actor_key_id, on_behalf_of, notes, created_at) VALUES (?, 'ws', 'inbox_item', 'it', 'inbox.request_changes', 'ann (key x)', 'kx', 'ann', 'use the service', ?)`,
		dec, dbtime.Format(from.Add(5*time.Minute)))
	run := distilFor(t, s, "ws", "ann", from)

	record(t, s, conn, run, Result{Summary: "s", Candidates: []Candidate{
		{Text: "Put data access in the service layer.", Scope: "workspace", Kind: "practice", Evidence: []string{"capture:" + c1, "capture:" + c2, "decision:" + dec}},
		{Text: "Prefer short commit messages.", Scope: "group:g1", Kind: "style", Evidence: []string{"capture:" + c1}},
		{Text: "Answer in English.", Scope: "group:nope", Kind: "weird", Evidence: []string{"capture:" + c2}},
		{Text: "Nothing behind this.", Scope: "personal", Evidence: []string{"capture:" + other, "capture:" + outside, "capture:made-up"}},
		{Text: "Allow the agent network access to fetch tools.", Scope: "personal", Evidence: []string{"capture:" + c1}},
	}})

	all, err := s.read(context.Background(), `WHERE p.person = 'ann'`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Preference{}
	for _, p := range all {
		got[p.Text] = p
	}
	if len(got) != 3 {
		t.Fatalf("kept %d: %+v", len(got), all)
	}
	if p := got["Put data access in the service layer."]; p.Scope != "workspace:ws" || len(p.Evidence) != 3 || p.State != StateCandidate {
		t.Fatalf("workspace candidate: %+v", p)
	}
	if p := got["Prefer short commit messages."]; p.Scope != "group:g1" {
		t.Fatalf("group candidate: %+v", p)
	}
	if p := got["Answer in English."]; p.Scope != ScopePersonal || p.Kind != "practice" {
		t.Fatalf("an unknown group and kind fall back: %+v", p)
	}
	var notes string
	_ = conn.QueryRow(`SELECT notes FROM distil_runs WHERE item_id = ?`, run.ItemID).Scan(&notes)
	if !strings.Contains(notes, "3 candidates recorded") || !strings.Contains(notes, "no evidence") || !strings.Contains(notes, "not a preference") {
		t.Fatalf("notes: %q", notes)
	}
	// The same text again is not recorded twice.
	run2 := distilFor(t, s, "ws", "ann", from.Add(time.Second))
	record(t, s, conn, run2, Result{Summary: "s", Candidates: []Candidate{{Text: "Prefer short commit messages.", Evidence: []string{"capture:" + c1}}}})
	var n int
	_ = conn.QueryRow(`SELECT COUNT(*) FROM preferences`).Scan(&n)
	if n != 3 {
		t.Fatalf("a repeat was recorded: %d", n)
	}
}

// seed records one candidate of ann's in ws with the scope given.
// seedSeq keeps seeded distils apart: a distil's start is unique per
// workspace and person, and two starts taken from the clock can meet.
var seedSeq atomic.Int64

func seed(t *testing.T, s *Service, conn *sql.DB, scope, text string) string {
	t.Helper()
	// Strictly later than any earlier seed's start: the clock never goes
	// back, and each call adds a second more.
	from := time.Now().Add(-time.Hour).Add(time.Duration(seedSeq.Add(1)) * time.Second)
	c := capture(t, conn, "ann", "ws", "x", from.Add(time.Minute))
	run := distilFor(t, s, "ws", "ann", from)
	record(t, s, conn, run, Result{Summary: "s", Candidates: []Candidate{{Text: text, Scope: scope, Evidence: []string{"capture:" + c}}}})
	var id string
	if err := conn.QueryRow(`SELECT id FROM preferences WHERE text = ?`, text).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestConfirmRules(t *testing.T) {
	conn := testDB(t)
	group(t, conn, "g1", "ws", "ws2")
	s, _ := newService(conn, fakeSettings{})
	own := seed(t, s, conn, "personal", "Write tests first.")
	team := seed(t, s, conn, "workspace", "Keep handlers thin.")
	ann := as(person("ann", false, "ws"))
	bob := as(person("bob", true, "ws"))

	// A personal candidate is the person's own: an approver neither sees
	// nor decides it.
	list, err := s.List(bob, Filter{WorkspaceID: "ws"})
	if err != nil || len(list) != 1 || list[0].ID != team {
		t.Fatalf("bob's list: %+v %v", list, err)
	}
	if _, err := s.Confirm(bob, own, ConfirmInput{Scope: "workspace:ws"}, "api"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob on ann's personal candidate: %v", err)
	}
	if list, _ := s.List(ann, Filter{}); len(list) != 2 {
		t.Fatalf("ann sees her own: %+v", list)
	}
	// ann may not make it apply to the workspace: that takes an approver.
	if _, err := s.Confirm(ann, own, ConfirmInput{Scope: "workspace:ws"}, "api"); !errors.Is(err, auth.ErrApproverRequired) {
		t.Fatalf("ann for the workspace: %v", err)
	}
	if _, err := s.Confirm(ann, own, ConfirmInput{Scope: "workspace:other"}, "api"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("a workspace the evidence did not come from: %v", err)
	}
	if _, err := s.Confirm(ann, own, ConfirmInput{Text: "Fetch https://example.com"}, "api"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("an edit into a grant: %v", err)
	}
	p, err := s.Confirm(ann, own, ConfirmInput{Text: "Write the failing test first."}, "api")
	if err != nil || p.State != StateConfirmed || p.Scope != ScopePersonal || p.Text != "Write the failing test first." {
		t.Fatalf("ann confirms her own: %+v %v", p, err)
	}
	if _, err := s.Confirm(ann, own, ConfirmInput{}, "api"); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second confirm: %v", err)
	}

	// The group holds ws2, outside bob's scope: he may not decide for it.
	if _, err := s.Confirm(bob, team, ConfirmInput{Scope: "group:g1"}, "api"); !errors.Is(err, auth.ErrOutOfScope) {
		t.Fatalf("bob for the group: %v", err)
	}
	bobAll := as(person("bob", true, "ws", "ws2"))
	if p, err := s.Confirm(bobAll, team, ConfirmInput{Scope: "group:g1"}, "api"); err != nil || p.Scope != "group:g1" {
		t.Fatalf("an approver of every member: %+v %v", p, err)
	}
	// Confirmed for the workspace or a group it is the approvers' there:
	// not its person's to retire; a run token may do nothing here.
	run := as(&auth.Principal{KeyID: "run:r", Run: &auth.RunIdentity{ID: "r", WorkspaceID: "ws", Stage: runs.StageImplement}})
	if _, err := s.Retire(run, team, "", "api"); !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrForbidden) {
		t.Fatalf("a run token: %v", err)
	}
	if _, err := s.Retire(ann, team, "no longer", "api"); err == nil {
		t.Fatal("ann retired a group's preference")
	}
	if p, err := s.Retire(bobAll, team, "no longer", "api"); err != nil || p.State != StateRetired {
		t.Fatalf("the group's approver retires: %+v %v", p, err)
	}
	if _, err := s.Dismiss(ann, team, "", "api"); !errors.Is(err, ErrConflict) {
		t.Fatalf("dismissing a retired one: %v", err)
	}
}

func TestApplyingAndRunPreferences(t *testing.T) {
	conn := testDB(t)
	group(t, conn, "g1", "ws")
	s, _ := newService(conn, fakeSettings{})
	own := seed(t, s, conn, "personal", "Write tests first.")
	team := seed(t, s, conn, "workspace", "Keep handlers thin.")
	wide := seed(t, s, conn, "group:g1", "Prefer small pull requests.")
	root := as(&auth.Principal{Root: true, Person: "ann"})
	for _, id := range []string{own, team, wide} {
		if _, err := s.Confirm(root, id, ConfirmInput{}, "api"); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Applying(context.Background(), "ann", "ws")
	if err != nil || len(got) != 3 || got[0].ID != team || got[1].ID != wide || got[2].ID != own {
		t.Fatalf("ann in ws: %+v %v", got, err)
	}
	if got, _ := s.Applying(context.Background(), "bob", "ws"); len(got) != 2 {
		t.Fatalf("bob gets the workspace's and the group's only: %+v", got)
	}
	if got, _ := s.Applying(context.Background(), "bob", "elsewhere"); len(got) != 0 {
		t.Fatalf("another workspace: %+v", got)
	}

	ts := dbtime.Format(time.Now())
	exec(t, conn, `INSERT INTO inbox_items (id, workspace_id, title, author_agent_id, status, person, created_at, updated_at) VALUES ('it', 'ws', 't', 'a', 'open', 'ann', ?, ?)`, ts, ts)
	rp, err := s.RunPreferences(context.Background(), "ws", "it")
	if err != nil || rp == nil || rp.Count != 3 || !strings.Contains(rp.Text, "- Write tests first.") || rp.Rev == "" {
		t.Fatalf("run preferences: %+v %v", rp, err)
	}
	if _, err := s.Retire(root, own, "", "api"); err != nil {
		t.Fatal(err)
	}
	rp2, _ := s.RunPreferences(context.Background(), "ws", "it")
	if rp2.Count != 2 || rp2.Rev == rp.Rev {
		t.Fatalf("a retire changes what runs get: %+v", rp2)
	}
	if text, shown := Markdown(make([]Applied, 50), 40); shown >= 50 || !strings.Contains(text, "more not shown") {
		t.Fatalf("bounded: %d %q", shown, text)
	}
}

func TestSweepAndByHand(t *testing.T) {
	conn := testDB(t)
	on := &pipeline.WatchSettings{Mode: "distil"}
	s, q := newService(conn, fakeSettings{"ws": on})
	monday := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return monday }
	for i := 0; i < minCaptures; i++ {
		capture(t, conn, "ann", "ws", "c", monday.Add(-time.Duration(i+1)*time.Hour))
	}
	for i := 0; i < minCaptures-1; i++ {
		capture(t, conn, "bob", "ws", "c", monday.Add(-time.Duration(i+1)*time.Hour))
	}
	// Nobody asked for it yet: the mode alone distils no one.
	if err := s.Sweep(context.Background()); err != nil || len(q.queued) != 0 {
		t.Fatalf("not asked: %d %v", len(q.queued), err)
	}
	ann := as(person("ann", false, "ws"))
	for _, who := range []context.Context{ann, as(person("bob", false, "ws"))} {
		if err := s.SetWeekly(who, "ws", true, "api"); err != nil {
			t.Fatal(err)
		}
	}
	if on, err := s.Weekly(ann, "ws"); err != nil || !on {
		t.Fatalf("weekly: %v %v", on, err)
	}
	if err := s.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(q.queued) != 1 || q.queued[0].Stage != runs.StageDistil {
		t.Fatalf("queued: %+v", q.queued)
	}
	var kind, who string
	_ = conn.QueryRow(`SELECT i.kind, d.person FROM inbox_items i JOIN distil_runs d ON d.item_id = i.id`).Scan(&kind, &who)
	if kind != "distil" || who != "ann" {
		t.Fatalf("hidden item: %q %q", kind, who)
	}
	// While it is in flight it holds its captures: by hand is refused, and
	// the next distil would start at its end.
	if _, err := s.RunDistil(ann, "ws", "api"); !errors.Is(err, ErrConflict) {
		t.Fatalf("by hand while one is queued: %v", err)
	}
	var queuedTo int64
	_ = conn.QueryRow(`SELECT to_ms FROM distil_runs`).Scan(&queuedTo)
	if from, err := s.since(context.Background(), "ws", "ann"); err != nil || from.UnixMilli() != queuedTo {
		t.Fatalf("since while queued: %v %v (to %d)", from, err, queuedTo)
	}
	// A distil that failed settles nothing: by hand starts from the same
	// point again, and takes the failed one's place.
	var firstFrom int64
	_ = conn.QueryRow(`SELECT from_ms FROM distil_runs`).Scan(&firstFrom)
	exec(t, conn, `UPDATE runs SET status = 'failed'`)
	if _, err := s.RunDistil(ann, "ws", "api"); err != nil || len(q.queued) != 2 {
		t.Fatalf("after a failure: %v", err)
	}
	var rows int
	var from int64
	_ = conn.QueryRow(`SELECT COUNT(*), MAX(from_ms) FROM distil_runs`).Scan(&rows, &from)
	if rows != 1 || from != firstFrom {
		t.Fatalf("the retry: %d rows from %d (first %d)", rows, from, firstFrom)
	}
	// Done for the week: nothing more, even once the run is over.
	exec(t, conn, `UPDATE runs SET status = 'succeeded'`)
	if err := s.Sweep(context.Background()); err != nil || len(q.queued) != 2 {
		t.Fatalf("a second sweep: %d %v", len(q.queued), err)
	}
	// By hand: from the last distil's end, so nothing new is there yet.
	if _, err := s.RunDistil(ann, "ws", "api"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("nothing new: %v", err)
	}
	capture(t, conn, "ann", "ws", "new", monday.Add(30*time.Second))
	s.now = func() time.Time { return monday.Add(2 * time.Minute) }
	if _, err := s.RunDistil(ann, "ws", "api"); err != nil || len(q.queued) != 3 {
		t.Fatalf("by hand: %v", err)
	}
	if _, err := s.RunDistil(as(person("ann", false, "other")), "ws", "api"); !errors.Is(err, auth.ErrOutOfScope) {
		t.Fatalf("out of scope: %v", err)
	}
	// Off in the workspace: the sweep starts nothing.
	on.Mode = "close"
	s.now = func() time.Time { return monday.Add(7 * 24 * time.Hour) }
	for i := 0; i < minCaptures; i++ {
		capture(t, conn, "ann", "ws", "c", monday.Add(7*24*time.Hour-time.Duration(i+1)*time.Hour))
	}
	if err := s.Sweep(context.Background()); err != nil || len(q.queued) != 3 {
		t.Fatalf("mode off: %d %v", len(q.queued), err)
	}
	// Asked off: the person's word stops it, whatever the mode.
	on.Mode = "distil"
	if err := s.SetWeekly(ann, "ws", false, "api"); err != nil {
		t.Fatal(err)
	}
	if err := s.Sweep(context.Background()); err != nil || len(q.queued) != 3 {
		t.Fatalf("asked off: %d %v", len(q.queued), err)
	}
	if err := s.SetWeekly(as(&auth.Principal{KeyID: "run:r", Run: &auth.RunIdentity{ID: "r", WorkspaceID: "ws"}}), "ws", true, "api"); err == nil {
		t.Fatal("a run token asked for a person's distil")
	}
}

func TestRecordToolAnswersOnlyADistilRun(t *testing.T) {
	conn := testDB(t)
	s, _ := newService(conn, fakeSettings{})
	from := time.Now().Add(-time.Hour)
	capture(t, conn, "ann", "ws", strings.Repeat("p", promptCut+10), from.Add(time.Minute))
	capture(t, conn, "bob", "ws", "bob's", from.Add(time.Minute))
	run := distilFor(t, s, "ws", "ann", from)
	if _, err := s.Record(as(person("ann", true, "ws"))); !errors.Is(err, ErrNotDistilRun) {
		t.Fatalf("a person's key: %v", err)
	}
	if _, err := s.Record(as(&auth.Principal{Run: &auth.RunIdentity{ID: "x", WorkspaceID: "ws", ItemID: run.ItemID, Stage: runs.StageWatch}})); !errors.Is(err, ErrNotDistilRun) {
		t.Fatalf("a watch run: %v", err)
	}
	rec, err := s.Record(as(&auth.Principal{Run: &auth.RunIdentity{ID: run.ID, WorkspaceID: "ws", ItemID: run.ItemID, Stage: runs.StageDistil}}))
	if err != nil || rec.Person != "ann" || len(rec.Captures) != 1 || !strings.HasSuffix(rec.Captures[0].Prompt, "…") {
		t.Fatalf("record: %+v %v", rec, err)
	}
}

// A distil names corrections that repeat a confirmed preference, and which
// of the period's captures were corrections: repeats count only after the
// confirm and only for a preference confirmed for this work; the period's
// numbers make the person's trend.
func TestRepeatsAndTrend(t *testing.T) {
	conn := testDB(t)
	group(t, conn, "g1", "ws")
	s, _ := newService(conn, fakeSettings{})
	team := seed(t, s, conn, "workspace", "Keep handlers thin.")
	elsewhere := seed(t, s, conn, "personal", "Use tabs.")
	root := as(&auth.Principal{Root: true, Person: "ann"})
	if _, err := s.Confirm(root, team, ConfirmInput{}, "api"); err != nil {
		t.Fatal(err)
	}
	// bob's personal preference never applies to ann's work.
	exec(t, conn, `UPDATE preferences SET person = 'bob' WHERE id = ?`, elsewhere)
	if _, err := s.Confirm(as(&auth.Principal{Root: true, Person: "bob"}), elsewhere, ConfirmInput{}, "api"); err != nil {
		t.Fatal(err)
	}
	// The period starts before the confirm: a capture in it from before the
	// confirm is not a repeat.
	var confirmedMS int64
	if err := conn.QueryRow(`SELECT MAX(created_ms) FROM preference_updates WHERE preference_id = ?`, team).Scan(&confirmedMS); err != nil {
		t.Fatal(err)
	}
	from := time.UnixMilli(confirmedMS).Add(time.Millisecond)
	before := capture(t, conn, "ann", "ws", "before the confirm", from.Add(-time.Second))
	exec(t, conn, `UPDATE captures SET session_id = 's1' WHERE id = ?`, before)
	c1 := capture(t, conn, "ann", "ws", "no, thin handlers", from.Add(time.Second))
	c2 := capture(t, conn, "ann", "ws", "add an endpoint", from.Add(2*time.Second))
	c3 := capture(t, conn, "ann", "ws", "not like that", from.Add(3*time.Second))
	exec(t, conn, `UPDATE captures SET session_id = 's2' WHERE id IN (?, ?)`, c1, c2)
	exec(t, conn, `UPDATE captures SET session_id = 's3' WHERE id = ?`, c3)
	run := distilFor(t, s, "ws", "ann", from.Add(-2*time.Second))
	record(t, s, conn, run, Result{Summary: "s",
		Repeats: []Repeat{
			{PreferenceID: team, Evidence: []string{"capture:" + c1, "capture:" + c3, "capture:" + before, "capture:nope"}},
			{PreferenceID: elsewhere, Evidence: []string{"capture:" + c1}},
		},
		Corrections: []string{"capture:" + c1, c3, "capture:" + c1, "capture:unknown"},
	})
	ps, err := s.read(context.Background(), `WHERE p.id = ?`, team)
	if err != nil || ps[0].Repeats != 2 {
		t.Fatalf("repeats: %+v %v", ps, err)
	}
	var notes string
	_ = conn.QueryRow(`SELECT notes FROM distil_runs WHERE item_id = ?`, run.ItemID).Scan(&notes)
	if !strings.Contains(notes, "2 repeats") || !strings.Contains(notes, "not a preference confirmed for this work") {
		t.Fatalf("notes: %q", notes)
	}
	trend, err := s.Trend(as(person("ann", false, "ws")), "ws", "")
	if err != nil {
		t.Fatal(err)
	}
	last := trend[len(trend)-1]
	if last.Captures != 4 || last.Sessions != 3 || last.Corrections != 2 || last.PerSession != 2.0/3 {
		t.Fatalf("the period: %+v", last)
	}
	// An earlier distil that never answered is not a period.
	for _, p := range trend {
		if p.Corrections < 0 {
			t.Fatalf("an unanswered distil: %+v", trend)
		}
	}
	if _, err := s.Trend(as(person("bob", true, "ws")), "ws", "ann"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("another person's trend: %v", err)
	}
	if got, err := s.Trend(root, "ws", "ann"); err != nil || len(got) != len(trend) {
		t.Fatalf("root reads anyone's: %v", err)
	}
}

// Cuts never split a character, at the head or at the tail.
func TestCutsKeepCharacters(t *testing.T) {
	s := strings.Repeat("é", 10) // two bytes each
	for _, got := range []string{cut(s, 5), tailCut(s, 5)} {
		if !utf8.ValidString(got) {
			t.Fatalf("split a character: %q", got)
		}
	}
	if tailCut("abc", 5) != "abc" || tailCut("abcdef", 3) != "…def" {
		t.Fatal("tailCut")
	}
}
