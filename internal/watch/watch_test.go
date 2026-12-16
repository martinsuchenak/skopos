package watch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/db"
	"github.com/martinsuchenak/skopos/internal/dbtime"
	"github.com/martinsuchenak/skopos/internal/ids"
	"github.com/martinsuchenak/skopos/internal/inbox"
	"github.com/martinsuchenak/skopos/internal/itemreport"
	"github.com/martinsuchenak/skopos/internal/pipeline"
	"github.com/martinsuchenak/skopos/internal/runs"
	_ "modernc.org/sqlite"
)

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "w.db")+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(on)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.RunMigrations(conn); err != nil {
		t.Fatal(err)
	}
	return conn
}

func addItem(t *testing.T, db *sql.DB, id, ws, status string) {
	t.Helper()
	ts := dbtime.Format(time.Now())
	if _, err := db.Exec(`INSERT INTO inbox_items (id, workspace_id, title, author_agent_id, status, created_at, updated_at) VALUES (?, ?, ?, 'a', ?, ?, ?)`,
		id, ws, "item "+id, status, ts, ts); err != nil {
		t.Fatal(err)
	}
}

func addRun(t *testing.T, db *sql.DB, id, ws, item, stage, status string, cost float64) {
	t.Helper()
	ts := dbtime.Format(time.Now())
	if _, err := db.Exec(`INSERT INTO runs (id, workspace_id, item_id, stage, status, cost_usd, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, ws, item, stage, status, cost, ts, ts); err != nil {
		t.Fatal(err)
	}
}

// fakes for the services the watcher calls.
type fakeItems struct {
	db      *sql.DB
	created []inbox.CreateInput
	fail    error
}

func (f *fakeItems) ReadItem(ctx context.Context, id string) (*inbox.Item, error) {
	var it inbox.Item
	var st string
	err := f.db.QueryRowContext(ctx, `SELECT id, workspace_id, title, status, kind FROM inbox_items WHERE id = ?`, id).Scan(&it.ID, &it.WorkspaceID, &it.Title, &st, &it.Kind)
	if err != nil {
		return nil, inbox.ErrNotFound
	}
	if err := auth.RequireWorkspaceQuiet(ctx, it.WorkspaceID); err != nil {
		return nil, inbox.ErrNotFound
	}
	it.Status = inbox.Status(st)
	return &it, nil
}

func (f *fakeItems) CreateItem(ctx context.Context, in inbox.CreateInput) (*inbox.Item, error) {
	if f.fail != nil {
		return nil, f.fail
	}
	f.created = append(f.created, in)
	id := ids.New()
	addItemNoT(f.db, id, in.WorkspaceID)
	return &inbox.Item{ID: id, WorkspaceID: in.WorkspaceID, Title: in.Title}, nil
}

func addItemNoT(db *sql.DB, id, ws string) {
	ts := dbtime.Format(time.Now())
	_, _ = db.Exec(`INSERT INTO inbox_items (id, workspace_id, title, author_agent_id, status, created_at, updated_at) VALUES (?, ?, 'x', 'watcher', 'open', ?, ?)`, id, ws, ts, ts)
}

type fakeQueue struct {
	db     *sql.DB
	queued []runs.QueueInput
	fail   error
}

func (f *fakeQueue) Queue(ctx context.Context, in runs.QueueInput) (*runs.Run, error) {
	if f.fail != nil {
		return nil, f.fail
	}
	var n int
	_ = f.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE item_id = ? AND stage = ? AND status IN ('queued','claimed','running','paused')`, in.ItemID, in.Stage).Scan(&n)
	if n > 0 {
		return nil, runs.ErrDuplicateActive
	}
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

func approver(ws ...string) *auth.Principal {
	p := &auth.Principal{KeyID: "k1", Approver: true, Workspaces: map[string]struct{}{}}
	for _, w := range ws {
		p.Workspaces[w] = struct{}{}
	}
	return p
}

func as(p *auth.Principal) context.Context { return auth.WithPrincipal(context.Background(), p) }

// record stores a result as a watch run of item would report it.
func record(t *testing.T, conn *sql.DB, run *runs.Run, res any) {
	t.Helper()
	raw, _ := json.Marshal(res)
	tx, err := conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := (Recorder{}).RecordWatch(context.Background(), tx, run, raw, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestCheckKeepsWhatItCan(t *testing.T) {
	conn := testDB(t)
	res := Result{
		Observations: []Observation{{Kind: "cost", Text: "Three retries on setup."}, {Kind: "nonsense", Text: "x"}, {Kind: "stop", Text: "  "}},
		Proposals: []Proposal{
			{Target: "repository", Name: "AGENTS.md", Change: "Run task check before pushing.", Why: "checks failed twice"},
			{Target: "config", Name: "check_timeout", Change: "20m"},
			{Target: "config", Name: "no_such_field", Change: "1"},
			{Target: "pipeline", Name: "watch.mode", Change: "off"},
			{Target: "elsewhere", Name: "x", Change: "y"},
			{Target: "brief", Name: "security", Change: "", Why: "empty"},
			{Target: "repository", Name: "AGENTS.md", Change: "z", SameAs: "not-a-proposal"},
		},
	}
	obs, props := check(context.Background(), conn, "ws", res)
	if len(props) != 3 {
		t.Fatalf("kept %d proposals, want 3: %+v", len(props), props)
	}
	if props[2].SameAs != "" {
		t.Fatalf("a same_as naming no proposal is dropped: %q", props[2].SameAs)
	}
	var refused []string
	for _, o := range obs {
		if o.Kind == "proposal" {
			refused = append(refused, o.Text)
		}
	}
	if len(refused) != 4 {
		t.Fatalf("refused proposals kept as observations: %v", refused)
	}
	if !strings.Contains(strings.Join(refused, "|"), "the watcher's own settings") {
		t.Fatalf("a proposal on the watcher's own settings is refused: %v", refused)
	}
	if obs[1].Kind != "other" {
		t.Fatalf("an unknown kind is other: %+v", obs[1])
	}
}

func TestRecordDecideAndView(t *testing.T) {
	conn := testDB(t)
	addItem(t, conn, "it1", "ws", "done")
	addItem(t, conn, "it2", "other", "done")
	items := &fakeItems{db: conn}
	svc := NewService(conn, items, &fakeQueue{db: conn}, fakeSettings{})
	run := &runs.Run{ID: "run1", WorkspaceID: "ws", ItemID: "it1", Stage: runs.StageWatch}
	addRun(t, conn, "run1", "ws", "it1", runs.StageWatch, "succeeded", 0.4)
	record(t, conn, run, map[string]any{
		"summary":      "went fine",
		"observations": []map[string]any{{"kind": "question", "text": "The planner asked for the branch prefix.", "evidence": []string{"question:q1"}}},
		"proposals": []map[string]any{
			{"target": "repository", "name": "AGENTS.md", "change": "Branches start with agent/.", "why": "asked twice", "evidence": []string{"run:run1"}},
			{"target": "config", "name": "check_timeout", "change": "20m"},
		},
	})
	ctx := as(approver("ws"))
	v, err := svc.ForItem(ctx, "it1")
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Runs) != 1 || len(v.Observations) != 1 || len(v.Proposals) != 2 {
		t.Fatalf("view: %+v", v)
	}
	var repo, cfg Proposal
	for _, p := range v.Proposals {
		if p.Target == TargetRepository {
			repo = p
		} else {
			cfg = p
		}
	}
	// A plain key (no approver) may not decide.
	plain := approver("ws")
	plain.Approver = false
	if _, err := svc.Accept(as(plain), repo.ID, "", "dashboard", ApplyInput{}); !errors.Is(err, auth.ErrApproverRequired) {
		t.Fatalf("a non-approver accepts: %v", err)
	}
	// Another workspace's approver does not see it.
	if _, err := svc.Accept(as(approver("other")), repo.ID, "", "dashboard", ApplyInput{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("out of scope: %v", err)
	}
	// An accept whose item could not be created leaves the proposal open.
	items.fail = errors.New("database is locked")
	if _, err := svc.Accept(ctx, repo.ID, "", "dashboard", ApplyInput{}); err == nil {
		t.Fatal("the failed create is reported")
	}
	items.fail = nil
	got, err := svc.Accept(ctx, repo.ID, "yes please", "dashboard", ApplyInput{})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateAccepted || got.Decision == nil || got.Decision.Result == "" {
		t.Fatalf("accepted repository proposal: %+v", got)
	}
	if len(items.created) != 1 || items.created[0].AuthorAgentID != "watcher" || !strings.Contains(items.created[0].Content, "Branches start with agent/.") || !strings.Contains(items.created[0].Content, "yes please") {
		t.Fatalf("the new item: %+v", items.created)
	}
	if _, err := svc.Dismiss(ctx, repo.ID, "", "dashboard"); !errors.Is(err, ErrConflict) {
		t.Fatalf("a decided proposal decided again: %v", err)
	}
	if got, err := svc.Dismiss(ctx, cfg.ID, "not now", "dashboard"); err != nil || got.State != StateDismissed || got.Decision.Result != "" {
		t.Fatalf("dismissed: %+v %v", got, err)
	}
	if len(items.created) != 1 {
		t.Fatalf("dismissing creates nothing: %+v", items.created)
	}
	open, err := svc.List(ctx, "ws", StateOpen)
	if err != nil || len(open) != 0 {
		t.Fatalf("open proposals: %+v %v", open, err)
	}
	// A later watch that repeats the accepted proposal is linked to it.
	addItem(t, conn, "it3", "ws", "done")
	record(t, conn, &runs.Run{ID: "run3", WorkspaceID: "ws", ItemID: "it3", Stage: runs.StageWatch},
		map[string]any{"summary": "again", "proposals": []map[string]any{{"target": "repository", "name": "AGENTS.md", "change": "Same.", "same_as": repo.ID}}})
	all, _ := svc.List(ctx, "ws", "")
	for _, p := range all {
		if p.ID == repo.ID && len(p.Repeats) != 1 {
			t.Fatalf("the repeat is listed on the first proposal: %+v", p)
		}
	}
}

func TestRunNow(t *testing.T) {
	conn := testDB(t)
	addItem(t, conn, "open1", "ws", "planning")
	addItem(t, conn, "done1", "ws", "done")
	q := &fakeQueue{db: conn}
	svc := NewService(conn, &fakeItems{db: conn}, q, fakeSettings{})
	ctx := as(approver("ws"))
	if _, err := svc.RunNow(ctx, "open1", "", "dashboard"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("an item still in the pipeline: %v", err)
	}
	r, err := svc.RunNow(ctx, "done1", "", "dashboard")
	if err != nil || r.Runner != "claude" || q.queued[0].Stage != runs.StageWatch {
		t.Fatalf("queued: %+v %v", r, err)
	}
	if _, err := svc.RunNow(ctx, "done1", "", "dashboard"); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second watch while one is queued: %v", err)
	}
	// A hidden item (a person's distil, a week's watch) is closed too, but
	// not work to watch.
	for _, kind := range []string{"distil", "period"} {
		addItem(t, conn, kind+"1", "ws", "done")
		if _, err := conn.Exec(`UPDATE inbox_items SET kind = ? WHERE id = ?`, kind, kind+"1"); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.RunNow(ctx, kind+"1", "", "dashboard"); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("a %s item: %v", kind, err)
		}
	}
}

func TestSweep(t *testing.T) {
	conn := testDB(t)
	q := &fakeQueue{db: conn}
	set := fakeSettings{
		"on":     &pipeline.WatchSettings{Mode: pipeline.WatchClose, BudgetUSD: 1},
		"off":    &pipeline.WatchSettings{Mode: pipeline.WatchOff},
		"broke":  &pipeline.WatchSettings{Mode: pipeline.WatchClose, BudgetUSD: 1},
		"unused": nil,
	}
	svc := NewService(conn, &fakeItems{db: conn}, q, set)
	for _, ws := range []string{"on", "off", "broke", "unused"} {
		addItem(t, conn, ws+"-a", ws, "done")
		addRun(t, conn, ws+"-impl-a", ws, ws+"-a", "implement", "succeeded", 1)
	}
	addItem(t, conn, "on-b", "on", "discarded")
	addRun(t, conn, "on-impl-b", "on", "on-b", "plan", "failed", 1)
	addItem(t, conn, "on-norun", "on", "done") // never went through the pipeline
	// The broke workspace's watches already cost the day's budget.
	addItem(t, conn, "broke-old", "broke", "done")
	addRun(t, conn, "broke-w", "broke", "broke-old", runs.StageWatch, "succeeded", 1.5)

	if err := svc.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(q.queued) != 1 || q.queued[0].ItemID != "on-a" {
		t.Fatalf("one watch at a time, in the workspace that has it on: %+v", q.queued)
	}
	var reason string
	if err := conn.QueryRow(`SELECT reason FROM watch_skips WHERE item_id = 'broke-a'`).Scan(&reason); err != nil || !strings.Contains(reason, "budget") {
		t.Fatalf("the budget skip: %q %v", reason, err)
	}
	// The next sweep waits while the first watch runs, then takes the next.
	if err := svc.Sweep(context.Background()); err != nil || len(q.queued) != 1 {
		t.Fatalf("while a watch runs: %+v %v", q.queued, err)
	}
	if _, err := conn.Exec(`UPDATE runs SET status = 'succeeded', cost_usd = 0.2 WHERE item_id = 'on-a' AND stage = 'watch'`); err != nil {
		t.Fatal(err)
	}
	if err := svc.Sweep(context.Background()); err != nil || len(q.queued) != 2 || q.queued[1].ItemID != "on-b" {
		t.Fatalf("the next item: %+v %v", q.queued, err)
	}
	// An item closed before the window is not watched by itself.
	if _, err := conn.Exec(`UPDATE runs SET status = 'succeeded' WHERE item_id = 'on-b' AND stage = 'watch'`); err != nil {
		t.Fatal(err)
	}
	addItem(t, conn, "on-old", "on", "done")
	addRun(t, conn, "on-impl-old", "on", "on-old", "implement", "succeeded", 1)
	if _, err := conn.Exec(`UPDATE inbox_items SET status_since_ms = ? WHERE id = 'on-old'`, time.Now().Add(-2*sweepWindow).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := svc.Sweep(context.Background()); err != nil || len(q.queued) != 2 {
		t.Fatalf("an old item: %+v %v", q.queued, err)
	}
}

func TestSweepRetriesWhatFailedOnce(t *testing.T) {
	conn := testDB(t)
	q := &fakeQueue{db: conn, fail: errors.New("database is locked")}
	svc := NewService(conn, &fakeItems{db: conn}, q, fakeSettings{"on": &pipeline.WatchSettings{Mode: pipeline.WatchClose}})
	addItem(t, conn, "a", "on", "done")
	addRun(t, conn, "impl", "on", "a", "implement", "succeeded", 1)
	if err := svc.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = conn.QueryRow(`SELECT COUNT(*) FROM watch_skips`).Scan(&n)
	if n != 0 {
		t.Fatal("a transient failure is not a skip")
	}
	q.fail = nil
	if err := svc.Sweep(context.Background()); err != nil || len(q.queued) != 1 {
		t.Fatalf("the next sweep queues it: %+v %v", q.queued, err)
	}
}

func TestToolsAnswerOnlyAWatchRun(t *testing.T) {
	conn := testDB(t)
	addItem(t, conn, "it1", "ws", "done")
	addItem(t, conn, "it2", "ws", "done")
	addRun(t, conn, "impl1", "ws", "it1", "implement", "succeeded", 1)
	addRun(t, conn, "impl2", "ws", "it2", "implement", "succeeded", 1)
	svc := NewService(conn, &fakeItems{db: conn}, &fakeQueue{db: conn}, fakeSettings{})
	svc.SetReads(Reads{Log: func(context.Context, string, int64) (*runs.LogPage, error) {
		return &runs.LogPage{Records: []runs.LogRecord{{Src: "agent", Msg: "starting"}, {Src: "check", Msg: "FAIL: TestX"}, {Src: "worker", Msg: "done"}}}, nil
	}})
	if _, err := svc.RunLog(as(approver("ws")), "impl1", 1, 0, ""); !errors.Is(err, ErrNotWatchRun) {
		t.Fatalf("a person's key: %v", err)
	}
	review := as(&auth.Principal{Run: &auth.RunIdentity{ID: "r", WorkspaceID: "ws", ItemID: "it1", Stage: runs.StageReview}})
	if _, err := svc.History(review, ""); !errors.Is(err, ErrNotWatchRun) {
		t.Fatalf("a review run: %v", err)
	}
	watchCtx := as(&auth.Principal{Run: &auth.RunIdentity{ID: "w", WorkspaceID: "ws", ItemID: "it1", Stage: runs.StageWatch}})
	text, err := svc.RunLog(watchCtx, "impl1", 1, 0, "fail")
	if err != nil || text != "2\tcheck\tFAIL: TestX\n" {
		t.Fatalf("lines matching: %q %v", text, err)
	}
	if text, err := svc.RunLog(watchCtx, "impl1", 3, 3, ""); err != nil || text != "3\tworker\tdone\n" {
		t.Fatalf("a range: %q %v", text, err)
	}
	if _, err := svc.RunLog(watchCtx, "impl2", 1, 0, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another item's run: %v", err)
	}
	if h, err := svc.History(watchCtx, "anything"); err != nil || h == nil {
		t.Fatalf("history: %+v %v", h, err)
	}
}

func setOutcome(t *testing.T, conn *sql.DB, item, ws, state, head string, at time.Time) {
	t.Helper()
	if _, err := conn.Exec(`INSERT INTO item_outcomes (item_id, workspace_id, state, head_sha, reported_ms) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (item_id) DO UPDATE SET state = excluded.state, head_sha = excluded.head_sha, reported_ms = excluded.reported_ms`,
		item, ws, state, head, at.UnixMilli()); err != nil {
		t.Fatal(err)
	}
}

func TestSweepWatchesAnOutcomeThatDiffers(t *testing.T) {
	conn := testDB(t)
	q := &fakeQueue{db: conn}
	set := fakeSettings{
		"both":  &pipeline.WatchSettings{Mode: pipeline.WatchOutcome},
		"close": &pipeline.WatchSettings{Mode: pipeline.WatchClose},
	}
	svc := NewService(conn, &fakeItems{db: conn}, q, set)
	for _, it := range []struct{ id, ws string }{{"merged-ok", "both"}, {"merged-late", "both"}, {"closed", "both"}, {"close-only", "close"}} {
		addItem(t, conn, it.id, it.ws, "done")
		if _, err := conn.Exec(`INSERT INTO runs (id, workspace_id, item_id, stage, status, head_sha, cost_usd, created_at, updated_at) VALUES (?, ?, ?, 'implement', 'succeeded', 'signed', 0, ?, ?)`,
			"impl-"+it.id, it.ws, it.id, dbtime.Format(time.Now()), dbtime.Format(time.Now())); err != nil {
			t.Fatal(err)
		}
		// The close watch ran already.
		addRun(t, conn, "w-"+it.id, it.ws, it.id, runs.StageWatch, "succeeded", 0.1)
	}
	now := time.Now()
	setOutcome(t, conn, "merged-ok", "both", "merged", "signed", now)
	setOutcome(t, conn, "merged-late", "both", "merged", "later", now)
	setOutcome(t, conn, "closed", "both", "closed", "", now)
	setOutcome(t, conn, "close-only", "close", "closed", "", now)

	if err := svc.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(q.queued) != 1 || q.queued[0].ItemID != "merged-late" {
		t.Fatalf("the first outcome that differs, in a workspace watching outcomes: %+v", q.queued)
	}
	if _, err := conn.Exec(`UPDATE runs SET status = 'succeeded' WHERE stage = 'watch'`); err != nil {
		t.Fatal(err)
	}
	if err := svc.Sweep(context.Background()); err != nil || len(q.queued) != 2 || q.queued[1].ItemID != "closed" {
		t.Fatalf("the next one: %+v %v", q.queued, err)
	}
	if _, err := conn.Exec(`UPDATE runs SET status = 'succeeded' WHERE stage = 'watch'`); err != nil {
		t.Fatal(err)
	}
	// Handled outcomes are not taken again; a new state is.
	if err := svc.Sweep(context.Background()); err != nil || len(q.queued) != 2 {
		t.Fatalf("handled outcomes again: %+v %v", q.queued, err)
	}
	setOutcome(t, conn, "closed", "both", "open", "", now.Add(time.Minute))
	if err := svc.Sweep(context.Background()); err != nil || len(q.queued) != 3 || q.queued[2].ItemID != "closed" {
		t.Fatalf("a changed outcome: %+v %v", q.queued, err)
	}
}

func TestStatsAndBaseline(t *testing.T) {
	conn := testDB(t)
	svc := NewService(conn, &fakeItems{db: conn}, &fakeQueue{db: conn}, fakeSettings{})
	addItem(t, conn, "it1", "ws", "done")
	addItem(t, conn, "it2", "ws", "discarded")
	addRun(t, conn, "impl1", "ws", "it1", "implement", "succeeded", 3)
	addRun(t, conn, "impl2", "ws", "it2", "implement", "failed", 1)
	addRun(t, conn, "w1", "ws", "it1", runs.StageWatch, "succeeded", 0.5)
	if _, err := conn.Exec(`UPDATE runs SET runner = 'claude' WHERE id = 'w1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE inbox_items SET status_since_ms = ?`, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"inbox.retry", "inbox.request_changes", "inbox.request_changes"} {
		if _, err := conn.Exec(`INSERT INTO audit_log (id, workspace_id, entity_type, entity_id, action, actor, created_at) VALUES (?, 'ws', 'inbox_item', 'it1', ?, 'p', ?)`,
			ids.New(), a, dbtime.Format(time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	record(t, conn, &runs.Run{ID: "w1", WorkspaceID: "ws", ItemID: "it1", Stage: runs.StageWatch}, map[string]any{"summary": "s", "proposals": []map[string]any{
		{"target": "repository", "name": "AGENTS.md", "change": "a"},
		{"target": "config", "name": "check_timeout", "change": "20m"},
	}})
	ctx := as(approver("ws"))
	open, _ := svc.List(ctx, "ws", StateOpen)
	var repo string
	for _, p := range open {
		if p.Target == TargetRepository {
			repo = p.ID
		}
	}
	if _, err := svc.Accept(ctx, repo, "", "dashboard", ApplyInput{}); err != nil {
		t.Fatal(err)
	}
	// Proposed again on a later item, after it was accepted.
	addItem(t, conn, "it3", "ws", "done")
	addRun(t, conn, "w3", "ws", "it3", runs.StageWatch, "running", 0)
	if _, err := conn.Exec(`UPDATE runs SET runner = 'claude' WHERE id = 'w3'`); err != nil {
		t.Fatal(err)
	}
	record(t, conn, &runs.Run{ID: "w3", WorkspaceID: "ws", ItemID: "it3", Stage: runs.StageWatch}, map[string]any{"summary": "s", "proposals": []map[string]any{
		{"target": "repository", "name": "AGENTS.md", "change": "a again", "same_as": repo},
	}})

	st, err := svc.Stats(ctx, "ws")
	if err != nil {
		t.Fatal(err)
	}
	if st.Watches != 1 || st.CostUSD != 0.5 {
		t.Fatalf("watches and cost: %+v", st)
	}
	got := map[string]AcceptanceRow{}
	for _, a := range st.Acceptance {
		got[a.Target] = a
	}
	if got["repository"].Accepted != 1 || got["repository"].Open != 1 || got["config"].Open != 1 || got["config"].Runner != "claude" {
		t.Fatalf("acceptance: %+v", st.Acceptance)
	}
	if len(st.Recurrence) != 1 || st.Recurrence[0].After != 1 || st.Recurrence[0].AfterItems[0] != "it3" {
		t.Fatalf("recurrence: %+v", st.Recurrence)
	}
	if _, err := svc.Stats(as(approver("other")), "ws"); err == nil {
		t.Fatal("another workspace's key reads the stats")
	}

	months, err := svc.Baseline(ctx, "ws", 0)
	if err != nil || len(months) != 1 {
		t.Fatalf("months: %+v %v", months, err)
	}
	m := months[0]
	if m.Month != time.Now().UTC().Format("2006-01") || m.Items != 2 || m.Done != 1 || m.Discarded != 1 || m.Stops != 1 || m.SendBacks != 2 || m.FailedRuns != 1 || m.CostUSD != 4 || m.PerItem != 2 || m.WatchUSD != 0.5 {
		t.Fatalf("the month: %+v", m)
	}
}

func TestDecidingDecidesTheOpenCopies(t *testing.T) {
	conn := testDB(t)
	svc := NewService(conn, &fakeItems{db: conn}, &fakeQueue{db: conn}, fakeSettings{})
	addItem(t, conn, "it1", "ws", "done")
	addItem(t, conn, "it2", "ws", "done")
	record(t, conn, &runs.Run{ID: "w1", WorkspaceID: "ws", ItemID: "it1", Stage: runs.StageWatch}, map[string]any{"summary": "s", "proposals": []map[string]any{{"target": "config", "name": "check_timeout", "change": "20m"}}})
	ctx := as(approver("ws"))
	first, _ := svc.List(ctx, "ws", StateOpen)
	record(t, conn, &runs.Run{ID: "w2", WorkspaceID: "ws", ItemID: "it2", Stage: runs.StageWatch}, map[string]any{"summary": "s", "proposals": []map[string]any{{"target": "config", "name": "check_timeout", "change": "20m", "same_as": first[0].ID}}})
	all, _ := svc.List(ctx, "ws", StateOpen)
	var later string
	for _, p := range all {
		if p.ID != first[0].ID {
			later = p.ID
		}
	}
	if _, err := svc.Dismiss(ctx, later, "", "dashboard"); err != nil {
		t.Fatal(err)
	}
	if open, _ := svc.List(ctx, "ws", StateOpen); len(open) != 0 {
		t.Fatalf("the earlier copy stays open: %+v", open)
	}
}

type digests []Digest

func (d *digests) WatchDigest(_ context.Context, g Digest) { *d = append(*d, g) }

func TestDigestOnMondays(t *testing.T) {
	conn := testDB(t)
	svc := NewService(conn, &fakeItems{db: conn}, &fakeQueue{db: conn}, fakeSettings{})
	var sent digests
	svc.SetDigestNotifier(&sent)
	addItem(t, conn, "it1", "ws", "done")
	addItem(t, conn, "it2", "ws", "done")
	record(t, conn, &runs.Run{ID: "w1", WorkspaceID: "ws", ItemID: "it1", Stage: runs.StageWatch}, map[string]any{"summary": "s", "proposals": []map[string]any{
		{"target": "config", "name": "check_timeout", "change": "20m"}, {"target": "brief", "name": "security", "change": "x"},
	}})
	ctx := as(approver("ws"))
	ps, _ := svc.List(ctx, "ws", StateOpen)
	var timeout string
	for _, p := range ps {
		if p.Name == "check_timeout" {
			timeout = p.ID
		}
	}
	record(t, conn, &runs.Run{ID: "w2", WorkspaceID: "ws", ItemID: "it2", Stage: runs.StageWatch}, map[string]any{"summary": "s", "proposals": []map[string]any{{"target": "config", "name": "check_timeout", "change": "20m", "same_as": timeout}}})

	sunday := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return sunday }
	if err := svc.maybeDigest(context.Background()); err != nil || len(sent) != 0 {
		t.Fatalf("not on a Sunday: %+v %v", sent, err)
	}
	monday := sunday.Add(24 * time.Hour)
	svc.now = func() time.Time { return monday }
	if err := svc.maybeDigest(context.Background()); err != nil || len(sent) != 1 {
		t.Fatalf("Monday: %+v %v", sent, err)
	}
	if e := sent[0].Entries; len(e) != 2 || e[0].Name != "check_timeout" || e[0].Count != 2 || e[0].Items != 2 {
		t.Fatalf("the most repeated first: %+v", e)
	}
	svc.now = func() time.Time { return monday.Add(time.Hour) }
	if err := svc.maybeDigest(context.Background()); err != nil || len(sent) != 1 {
		t.Fatalf("once a week: %+v %v", sent, err)
	}
}

func TestRecordListsEarlierWatches(t *testing.T) {
	conn := testDB(t)
	addItem(t, conn, "it1", "ws", "done")
	addRun(t, conn, "w1", "ws", "it1", runs.StageWatch, "succeeded", 0.1)
	if _, err := conn.Exec(`UPDATE runs SET result_summary = 'first look' WHERE id = 'w1'`); err != nil {
		t.Fatal(err)
	}
	record(t, conn, &runs.Run{ID: "w1", WorkspaceID: "ws", ItemID: "it1", Stage: runs.StageWatch}, map[string]any{"summary": "first look", "proposals": []map[string]any{{"target": "config", "name": "check_timeout", "change": "20m"}}})
	addRun(t, conn, "w2", "ws", "it1", runs.StageWatch, "running", 0)
	svc := NewService(conn, &fakeItems{db: conn}, &fakeQueue{db: conn}, fakeSettings{})
	svc.SetReads(Reads{Report: func(context.Context, string) (*itemreport.Report, error) { return &itemreport.Report{}, nil }})
	v, err := svc.Record(as(&auth.Principal{Run: &auth.RunIdentity{ID: "w2", WorkspaceID: "ws", ItemID: "it1", Stage: runs.StageWatch}}))
	if err != nil {
		t.Fatal(err)
	}
	if len(v.EarlierWatches) != 1 || v.EarlierWatches[0].Summary != "first look" || len(v.EarlierWatches[0].Proposals) != 1 {
		t.Fatalf("earlier watches: %+v", v.EarlierWatches)
	}
}

func TestRecurrenceIsOneRowPerGroup(t *testing.T) {
	conn := testDB(t)
	svc := NewService(conn, &fakeItems{db: conn}, &fakeQueue{db: conn}, fakeSettings{})
	for _, it := range []string{"it1", "it2", "it3"} {
		addItem(t, conn, it, "ws", "done")
	}
	ctx := as(approver("ws"))
	record(t, conn, &runs.Run{ID: "w1", WorkspaceID: "ws", ItemID: "it1", Stage: runs.StageWatch}, map[string]any{"summary": "s", "proposals": []map[string]any{{"target": "config", "name": "check_timeout", "change": "20m"}}})
	first, _ := svc.List(ctx, "ws", StateOpen)
	record(t, conn, &runs.Run{ID: "w2", WorkspaceID: "ws", ItemID: "it2", Stage: runs.StageWatch}, map[string]any{"summary": "s", "proposals": []map[string]any{{"target": "config", "name": "check_timeout", "change": "20m", "same_as": first[0].ID}}})
	if _, err := svc.Accept(ctx, first[0].ID, "", "dashboard", ApplyInput{}); err != nil {
		t.Fatal(err)
	}
	// Made again after the acceptance, naming the copy rather than the first.
	time.Sleep(2 * time.Millisecond)
	all, _ := svc.List(ctx, "ws", "")
	var copyID string
	for _, p := range all {
		if p.ID != first[0].ID {
			copyID = p.ID
		}
	}
	record(t, conn, &runs.Run{ID: "w3", WorkspaceID: "ws", ItemID: "it3", Stage: runs.StageWatch}, map[string]any{"summary": "s", "proposals": []map[string]any{{"target": "config", "name": "check_timeout", "change": "20m", "same_as": copyID}}})
	st, err := svc.Stats(ctx, "ws")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Recurrence) != 1 || st.Recurrence[0].ProposalID != first[0].ID || st.Recurrence[0].After != 1 || st.Recurrence[0].AfterItems[0] != "it3" {
		t.Fatalf("one row for the group, the later copy counted: %+v", st.Recurrence)
	}
}

func TestLastWeek(t *testing.T) {
	for _, now := range []time.Time{
		time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC),   // Monday 00:00
		time.Date(2026, 12, 20, 23, 59, 0, 0, time.UTC), // Sunday night
	} {
		from, to := lastWeek(now)
		if !from.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)) || !to.Equal(time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("%s: %s – %s", now, from, to)
		}
	}
}

// closedAt closes an item that went through the pipeline at a time.
func closedAt(t *testing.T, conn *sql.DB, id, ws string, at time.Time) {
	t.Helper()
	addItem(t, conn, id, ws, "done")
	addRun(t, conn, "impl-"+id, ws, id, "implement", "succeeded", 1)
	if _, err := conn.Exec(`UPDATE inbox_items SET status_since_ms = ? WHERE id = ?`, at.UnixMilli(), id); err != nil {
		t.Fatal(err)
	}
}

func TestWeeklyWatch(t *testing.T) {
	conn := testDB(t)
	q := &fakeQueue{db: conn}
	set := fakeSettings{
		"weekly": &pipeline.WatchSettings{Mode: "close,period"},
		"close":  &pipeline.WatchSettings{Mode: pipeline.WatchClose},
		"one":    &pipeline.WatchSettings{Mode: pipeline.WatchPeriod},
	}
	svc := NewService(conn, &fakeItems{db: conn}, q, set)
	week := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) // in the week of the 7th
	closedAt(t, conn, "a", "weekly", week)
	closedAt(t, conn, "b", "weekly", week.Add(time.Hour))
	closedAt(t, conn, "c", "close", week)
	closedAt(t, conn, "d", "close", week)
	closedAt(t, conn, "e", "one", week) // one item is its own watch's
	closedAt(t, conn, "late", "weekly", time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC))

	svc.now = func() time.Time { return time.Date(2026, 12, 14, 5, 0, 0, 0, time.UTC) }
	if err := svc.maybePeriods(context.Background()); err != nil || len(q.queued) != 0 {
		t.Fatalf("before 06:00: %+v %v", q.queued, err)
	}
	svc.now = func() time.Time { return time.Date(2026, 12, 14, 7, 0, 0, 0, time.UTC) }
	if err := svc.maybePeriods(context.Background()); err != nil || len(q.queued) != 1 || q.queued[0].WorkspaceID != "weekly" {
		t.Fatalf("one weekly watch: %+v %v", q.queued, err)
	}
	period := q.queued[0].ItemID
	var kind, status string
	if err := conn.QueryRow(`SELECT kind, status FROM inbox_items WHERE id = ?`, period).Scan(&kind, &status); err != nil || kind != inbox.KindPeriod || status != "done" {
		t.Fatalf("the period item: %q %q %v", kind, status, err)
	}
	// Hidden from the inbox's lists.
	items, err := inbox.NewStorage(conn).ListItems(context.Background(), "weekly", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.ID == period {
			t.Fatal("the period item is listed")
		}
	}
	// Once per week, also after the run finished; and a close sweep never
	// takes the period item.
	if _, err := conn.Exec(`UPDATE runs SET status = 'succeeded' WHERE item_id = ?`, period); err != nil {
		t.Fatal(err)
	}
	if err := svc.maybePeriods(context.Background()); err != nil || len(q.queued) != 1 {
		t.Fatalf("again: %+v %v", q.queued, err)
	}

	// The run reads the period, one of its items, and not another.
	if _, err := conn.Exec(`UPDATE runs SET result_summary = 'all fine' WHERE id = 'impl-a'`); err != nil {
		t.Fatal(err)
	}
	svc.SetReads(Reads{
		Report: func(context.Context, string) (*itemreport.Report, error) { return &itemreport.Report{}, nil },
		Log:    func(context.Context, string, int64) (*runs.LogPage, error) { return &runs.LogPage{}, nil },
	})
	var runID string
	if err := conn.QueryRow(`SELECT id FROM runs WHERE item_id = ?`, period).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	ctx := as(&auth.Principal{Run: &auth.RunIdentity{ID: runID, WorkspaceID: "weekly", ItemID: period, Stage: runs.StageWatch}})
	v, err := svc.Record(ctx)
	if err != nil || v.Period == nil || v.Report != nil {
		t.Fatalf("period record: %+v %v", v, err)
	}
	if len(v.Period.Items) != 2 || v.Period.Items[0].ID != "b" || v.Period.Items[1].Runs != 1 || v.Period.Items[1].CostUSD != 1 {
		t.Fatalf("the period's items: %+v", v.Period.Items)
	}
	if r, err := svc.ItemRecord(ctx, "a"); err != nil || r.Report == nil {
		t.Fatalf("an item of the period: %+v %v", r, err)
	}
	for _, other := range []string{"late", "c", period} {
		if _, err := svc.ItemRecord(ctx, other); err == nil {
			t.Fatalf("%s is not the period's", other)
		}
	}
	if _, err := svc.RunLog(ctx, "impl-a", 1, 0, ""); errors.Is(err, ErrNotFound) {
		t.Fatalf("a period item's run log: %v", err)
	}
	if _, err := svc.RunLog(ctx, "impl-c", 1, 0, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another workspace's run log: %v", err)
	}
	// An ordinary watch does not read other items.
	addRun(t, conn, "w-a", "weekly", "a", runs.StageWatch, "running", 0)
	if _, err := svc.ItemRecord(as(&auth.Principal{Run: &auth.RunIdentity{ID: "w-a", WorkspaceID: "weekly", ItemID: "a", Stage: runs.StageWatch}}), "b"); err == nil {
		t.Fatal("an item's watch reads another item")
	}
}

func TestWeeklyWatchByHand(t *testing.T) {
	conn := testDB(t)
	q := &fakeQueue{db: conn}
	svc := NewService(conn, &fakeItems{db: conn}, q, fakeSettings{})
	if _, err := svc.RunPeriod(as(approver("ws")), "ws", "", "dashboard"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("nothing closed: %v", err)
	}
	closedAt(t, conn, "a", "ws", time.Now().Add(-time.Hour))
	if _, err := svc.RunPeriod(as(approver("other")), "ws", "", "dashboard"); err == nil {
		t.Fatal("another workspace's key")
	}
	run, err := svc.RunPeriod(as(approver("ws")), "ws", "", "dashboard")
	if err != nil || run.Runner != "claude" {
		t.Fatalf("by hand: %+v %v", run, err)
	}
	if p, err := svc.periodOf(context.Background(), run.ItemID); err != nil || p == nil || p.to.Sub(p.from) != 7*24*time.Hour {
		t.Fatalf("the period: %+v %v", p, err)
	}
}

func TestBaselineCountsWeeklyWatchCost(t *testing.T) {
	conn := testDB(t)
	q := &fakeQueue{db: conn}
	svc := NewService(conn, &fakeItems{db: conn}, q, fakeSettings{})
	closedAt(t, conn, "a", "ws", time.Now().Add(-time.Hour))
	run, err := svc.RunPeriod(as(approver("ws")), "ws", "", "dashboard")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE runs SET status = 'succeeded', cost_usd = 0.4 WHERE id = ?`, run.ID); err != nil {
		t.Fatal(err)
	}
	months, err := svc.Baseline(as(approver("ws")), "ws", 1)
	if err != nil || len(months) != 1 || months[0].Items != 1 || months[0].WatchUSD != 0.4 {
		t.Fatalf("the week's watch in the month, its item not: %+v %v", months, err)
	}
}

// A hidden item (a distil's, a period's) is never watched as a closed item,
// nor counted among the closed items of a month.
func TestSweepPassesOverHiddenItems(t *testing.T) {
	conn := testDB(t)
	ts := dbtime.Format(time.Now())
	if _, err := conn.Exec(`INSERT INTO inbox_items (id, workspace_id, title, author_agent_id, status, kind, created_at, updated_at) VALUES ('d1', 'ws', 'Distil: ann', 'distil', 'done', 'distil', ?, ?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	addRun(t, conn, "r1", "ws", "d1", runs.StageDistil, "succeeded", 0.5)
	q := &fakeQueue{db: conn}
	svc := NewService(conn, &fakeItems{db: conn}, q, fakeSettings{"ws": {Mode: "close"}})
	if err := svc.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(q.queued) != 0 {
		t.Fatalf("a distil's item was watched: %+v", q.queued)
	}
	months, err := svc.Baseline(as(approver("ws")), "ws", 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range months {
		if m.Items != 0 {
			t.Fatalf("a hidden item counted: %+v", m)
		}
	}
}
