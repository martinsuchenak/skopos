package db

import (
	"database/sql"
	"embed"
	"fmt"
	"github.com/martinsuchenak/skopos/internal/dbtime"
	"runtime"
	"strings"
	"time"

	"github.com/paularlott/logger"
	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaFS embed.FS

// sqliteDSN builds a SQLite connection string with pragmas applied per-connection.
// foreign_keys must be in the DSN (not a separate PRAGMA call) so that every
// pooled connection enforces it, otherwise CASCADE deletes silently no-op.
// _txlock=immediate takes the write lock at BEGIN: DEFERRED read-then-write
// transactions (plans AddItem/AddDependency/UpdateItem) deadlock on contention
// and fail with SQLITE_BUSY immediately — busy_timeout does not apply to lock
// upgrades — silently dropping the write. Immediate transactions queue on
// busy_timeout instead.
func sqliteDSN(path string) string {
	return path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(on)&_txlock=immediate"
}

// Connect opens the SQLite database at path and applies connection-pool tuning.
func Connect(log logger.Logger, path string) (*sql.DB, error) {
	sqlDB, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}

	if err := sqlDB.Ping(); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("pinging database: %w", err)
	}

	// Cap the pool so SQLite write contention is bounded; WAL allows readers to
	// proceed concurrently while busy_timeout serialises writers.
	conns := runtime.NumCPU()
	if conns < 4 {
		conns = 4
	}
	sqlDB.SetMaxOpenConns(conns)
	sqlDB.SetMaxIdleConns(conns)
	sqlDB.SetConnMaxIdleTime(5 * time.Minute)

	log.Info("connected to database", "path", path)
	return sqlDB, nil
}

// RunMigrations executes the embedded schema. Statements use CREATE ... IF NOT
// EXISTS, so this is safe to run on every start. Additive column changes to
// existing tables cannot be expressed there, so ensureColumns applies them
// explicitly (no-op when the column already exists).
func RunMigrations(db *sql.DB) error {
	schema, err := schemaFS.ReadFile("schema.sql")
	if err != nil {
		return fmt.Errorf("reading schema: %w", err)
	}
	if _, err := db.Exec(string(schema)); err != nil {
		return fmt.Errorf("executing schema: %w", err)
	}
	if err := ensureColumn(db, "workspaces", "git_url", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(db, "api_keys", "capabilities", "TEXT CHECK (capabilities IS NULL OR json_valid(capabilities))"); err != nil {
		return err
	}
	if err := ensureColumn(db, "api_keys", "approver", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// on_behalf_of: the person a delegate key named for the action.
	if err := ensureColumn(db, "audit_log", "on_behalf_of", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// delegate: the key may name the person it acts for
	// (X-Skopos-On-Behalf-Of; integrations).
	if err := ensureColumn(db, "api_keys", "delegate", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// admin: the key may change policy and configuration within its scope.
	if err := ensureColumn(db, "api_keys", "admin", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// worker: the key is a pipeline worker's; credentials the server holds
	// for runs go only to such a key.
	if err := ensureColumn(db, "api_keys", "worker", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// person: who the key belongs to ('' = no one named) — what a capture
	// of the operator's own words is recorded under.
	if err := ensureColumn(db, "api_keys", "person", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// runs.preferences_rev: the confirmed preferences a claim handed the
	// run (internal/prefs), so runs before and after one compare.
	if err := ensureColumn(db, "runs", "preferences_rev", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(db, "runs", "lease_token_hash", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(db, "runs", "claimed_key_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(db, "runs", "resume_after", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(db, "inbox_items", "slack_thread_ts", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// Capability profiles: how each run was executed, and the skills a plan
	// selected (plan + revision snapshot — part of the approved content).
	if err := ensureColumn(db, "runs", "executor", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(db, "plans", "skills", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(db, "plan_revisions", "skills_json", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// Stage groups (multi-agent stages): membership, the reviewer's focus
	// brief, what the run cost, and its structured findings (JSON). NULL =
	// not grouped / no focus / not reported. SQLite only allows adding a
	// REFERENCES column whose default is NULL — these are.
	if err := ensureColumn(db, "runs", "group_id", "TEXT REFERENCES run_groups(id) ON DELETE SET NULL"); err != nil {
		return err
	}
	if err := ensureColumn(db, "runs", "focus", "TEXT"); err != nil {
		return err
	}
	if err := ensureColumn(db, "runs", "cost_usd", "REAL"); err != nil {
		return err
	}
	if err := ensureColumn(db, "runs", "findings", "TEXT CHECK (findings IS NULL OR json_valid(findings))"); err != nil {
		return err
	}
	// Whether an implement run pushed its branch: 1/0, NULL = not reported
	// (older workers, other stages). The dashboard links the commit on the
	// forge only when it was pushed.
	if err := ensureColumn(db, "runs", "pushed", "INTEGER CHECK (pushed IS NULL OR pushed IN (0, 1))"); err != nil {
		return err
	}
	// The pull request a worker opened for the implement branch ('' = none).
	if err := ensureColumn(db, "runs", "pr_url", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// The setup commands an implement run ran in its fresh worktree (JSON,
	// the checks' shape; '' = none ran: no setup, or the worktree was reused).
	if err := ensureColumn(db, "runs", "setup", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// The check fix rounds an implement run used, and what a running one is
	// doing past its first turn (checks / fixing, from its heartbeats).
	// nothing_to_do: a plan run whose planner found nothing to do (1).
	if err := ensureColumn(db, "runs", "nothing_to_do", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := ensureColumn(db, "runs", "fix_rounds", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := ensureColumn(db, "runs", "phase", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// Retryable failures: a run whose failure was the worker's problem goes
	// back to the queue — not claimable before retry_after, and not by
	// avoid_worker for a while. A run queued again for an item (Retry, change
	// requests) waits a while for prefer_worker, the worker that ran the
	// stage before: its clone has the branch, the setup and any uncommitted
	// work.
	for _, col := range [][2]string{{"retries", "INTEGER NOT NULL DEFAULT 0"}, {"retry_after", "TEXT NOT NULL DEFAULT ''"}, {"avoid_worker", "TEXT NOT NULL DEFAULT ''"},
		{"prefer_worker", "TEXT NOT NULL DEFAULT ''"}, {"prefer_until", "TEXT NOT NULL DEFAULT ''"}} {
		if err := ensureColumn(db, "runs", col[0], col[1]); err != nil {
			return err
		}
	}
	// Plan candidates (multi-agent planning): a candidate is a revision with
	// a group; its state moves open → approved | superseded. NULL for every
	// revision outside a plan group (all existing ones).
	if err := ensureColumn(db, "plan_revisions", "group_id", "TEXT REFERENCES run_groups(id) ON DELETE SET NULL"); err != nil {
		return err
	}
	if err := ensureColumn(db, "plan_revisions", "label", "TEXT"); err != nil {
		return err
	}
	if err := ensureColumn(db, "plan_revisions", "candidate_state", "TEXT CHECK (candidate_state IS NULL OR candidate_state IN ('open', 'superseded', 'approved'))"); err != nil {
		return err
	}
	// Worker registry rows belong to the API key that wrote them ('' =
	// root, NULL = written before this column; adopted by the next writer).
	if err := ensureColumn(db, "workers", "key_id", "TEXT"); err != nil {
		return err
	}
	// Worker presence: what a worker reports on every poll (its version and
	// poll interval) and its clean-shutdown goodbye.
	// unhealthy: the workspaces whose preflight fails on the worker (JSON
	// object workspace → reason; NULL = all healthy). indexable: the
	// workspaces whose repo the worker can fetch and index (JSON array).
	// paused_*: an operator's pause (no claims while it lasts; paused_until
	// NULL = until resumed).
	for _, col := range [][2]string{{"version", "TEXT"}, {"poll_ms", "INTEGER"}, {"offline_at", "TEXT"}, {"unhealthy", "TEXT"}, {"indexable", "TEXT NOT NULL DEFAULT '[]'"},
		{"paused_at", "TEXT"}, {"paused_until", "TEXT"}, {"paused_by", "TEXT"}, {"pause_reason", "TEXT"}} {
		if err := ensureColumn(db, "workers", col[0], col[1]); err != nil {
			return err
		}
	}
	// Runner policy. A worker reports facts about each runner it offers
	// (workers.runner_info, JSON array). The claim resolves one runner per
	// run, checks it against the workspace's policy and records what it
	// decided with: runner_picked (the server chose the runner of an unpinned
	// run; cleared by a requeue), policy_rev (the effective policy's
	// revision, '' = none applied), facts (the runner's facts and the policy
	// revisions matched, JSON). stranded_ms/stranded_reason: a queued run no
	// worker may take under the policy (NULL = not stranded).
	if err := ensureColumn(db, "workers", "runner_info", "TEXT"); err != nil {
		return err
	}
	// Containment as a policy rule (phase 1c). A worker reports what
	// contains its runs per workspace, stage and runner
	// (workers.executor_info, JSON object workspace → facts); a run keeps
	// the capabilities its stage profile granted apart from its executor
	// (runs.grants, a hash, '' = none).
	if err := ensureColumn(db, "workers", "executor_info", "TEXT"); err != nil {
		return err
	}
	if err := ensureColumn(db, "runs", "grants", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	for _, col := range [][2]string{{"runner_picked", "INTEGER NOT NULL DEFAULT 0"}, {"policy_rev", "TEXT NOT NULL DEFAULT ''"},
		{"facts", "TEXT NOT NULL DEFAULT ''"}, {"stranded_ms", "INTEGER"}, {"stranded_reason", "TEXT NOT NULL DEFAULT ''"}} {
		if err := ensureColumn(db, "runs", col[0], col[1]); err != nil {
			return err
		}
	}
	// Workspace config on the server (phase 2). runs.config_rev: the
	// effective config revision the claim named ('' = the workspace is not
	// managed: the worker used its own file). workers.server_commands: the
	// worker takes setup, check and preflight commands from the server
	// (NULL = not reported); workers.fleet_rev: the runner definitions it
	// last said it holds.
	if err := ensureColumn(db, "runs", "config_rev", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// Findings as records (internal/findings). runs.still_open: how many
	// earlier blocking findings this review checked and found not fixed —
	// they count against it like its own blocking findings.
	if err := ensureColumn(db, "runs", "still_open", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := ensureColumn(db, "workers", "server_commands", "INTEGER"); err != nil {
		return err
	}
	if err := ensureColumn(db, "workers", "fleet_rev", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// Routing by label (internal/labels): the labels an operator gave a
	// worker, and the labels an item needs of the worker that takes its
	// runs. Both a JSON array, '' = none.
	if err := ensureColumn(db, "workers", "labels", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// Another live key polling under a worker's id (its row stays its
	// owner's): which key and when it last did, for the Workers view. NULL
	// = none since the row's key last changed.
	for _, col := range [][2]string{{"other_key_id", "TEXT"}, {"other_seen", "TEXT"}} {
		if err := ensureColumn(db, "workers", col[0], col[1]); err != nil {
			return err
		}
	}
	if err := ensureColumn(db, "inbox_items", "needs", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// Idle-worker code indexing per workspace (NULL = off).
	if err := ensureColumn(db, "pipeline_defaults", "code_index", "INTEGER CHECK (code_index IS NULL OR code_index IN (0, 1))"); err != nil {
		return err
	}
	// The stages an item's needed labels bind, per workspace/group (NULL =
	// every stage).
	if err := ensureColumn(db, "pipeline_defaults", "needs_stages", "TEXT"); err != nil {
		return err
	}
	// watch: the watcher's settings as JSON (mode, runner, budget_usd).
	if err := ensureColumn(db, "pipeline_defaults", "watch", "TEXT"); err != nil {
		return err
	}
	// Default second-opinion runner per workspace/group (NULL = none).
	if err := ensureColumn(db, "pipeline_defaults", "second_opinion_runner", "TEXT"); err != nil {
		return err
	}
	// Per-item multi-agent switch: NULL = the repository default.
	if err := ensureColumn(db, "inbox_items", "agents", "TEXT CHECK (agents IS NULL OR agents IN ('solo', 'panel'))"); err != nil {
		return err
	}
	// Branch handover and review-only: the branch the item works on, its
	// external reference for branch templates, and 'review' for a
	// review-only item.
	// external_url: the item's job in another system (integrations).
	// auto_approve_by: who switched the item's automatic plan approval on
	// ('' = off).
	// template, template_rev: the template the item was started from.
	// person: who the item was made for (preferences, internal/prefs).
	// kind: '' = an item people work; 'period' = the watcher's hidden item
	// that carries a weekly watch over a workspace's closed items (never
	// listed, no integration events).
	for _, col := range []string{"branch", "ref", "flow", "external_url", "auto_approve_by", "template", "template_rev", "kind", "person"} {
		if err := ensureColumn(db, "inbox_items", col, "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	// captures.source_id: a prompt sent after its session is recorded once.
	if err := ensureColumn(db, "captures", "source_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_captures_source ON captures(person, source_id) WHERE source_id <> ''`); err != nil {
		return err
	}
	// distil_runs' measures (internal/prefs), for a table made before them.
	for col, decl := range map[string]string{"captures": "INTEGER NOT NULL DEFAULT 0", "sessions": "INTEGER NOT NULL DEFAULT 0", "corrections": "INTEGER NOT NULL DEFAULT -1"} {
		if err := ensureColumn(db, "distil_runs", col, decl); err != nil {
			return err
		}
	}
	// approvals.reason: why the approver chose the plan (optional).
	if err := ensureColumn(db, "approvals", "reason", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// webhooks.last_failure_ms (the failure run's newest failure) came
	// after the table; a database from before it gets the column.
	if err := ensureColumn(db, "webhooks", "last_failure_ms", "INTEGER"); err != nil {
		return err
	}
	// GET /api/inbox?ref= (an integration finds its job's items).
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_inbox_ref ON inbox_items(ref) WHERE ref <> ''`); err != nil {
		return fmt.Errorf("indexing inbox refs: %w", err)
	}
	if err := widenRunGroupStages(db); err != nil {
		return err
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_plan_revisions_one_approved ON plan_revisions(group_id) WHERE candidate_state = 'approved'`); err != nil {
		return fmt.Errorf("indexing plan candidates: %w", err)
	}
	// Timestamps: rewrite rows stored before the fixed-width format (see
	// internal/dbtime) so old and new values compare and sort together.
	if err := normalizeTimestamps(db); err != nil {
		return err
	}
	// runs.observed: what a run saw (internal/runs/observed.go), JSON.
	if err := ensureColumn(db, "runs", "observed", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// runs.usage: what a run's agents used (internal/runs/usage.go), JSON.
	if err := ensureColumn(db, "runs", "usage", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// runs.adopt_from: an implement run that checks the commits pushed to
	// the branch after this one (internal/runs/adopt.go); '' = an ordinary run.
	if err := ensureColumn(db, "runs", "adopt_from", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// runs.started_ms / runs.work_ms: how long workers spent on a run
	// (Unix ms). started_ms is when the current attempt was claimed or
	// resumed (NULL while no worker has it); work_ms adds up every attempt
	// from its claim to its end — report, pause, requeue, cancel, or the
	// lease running out, whichever came first — and is NULL until one
	// ended. Triggers on the status keep both, so no claim or end path can
	// miss them; a run already in progress when this came in records none.
	if err := ensureColumn(db, "runs", "started_ms", "INTEGER"); err != nil {
		return err
	}
	if err := ensureColumn(db, "runs", "work_ms", "INTEGER"); err != nil {
		return err
	}
	if _, err := db.Exec(`
CREATE TRIGGER IF NOT EXISTS runs_work_start AFTER UPDATE OF status ON runs
WHEN NEW.status IN ('claimed', 'running') AND OLD.status NOT IN ('claimed', 'running')
BEGIN
  UPDATE runs SET started_ms = CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER) WHERE id = NEW.id;
END;
CREATE TRIGGER IF NOT EXISTS runs_work_end AFTER UPDATE OF status ON runs
WHEN OLD.status IN ('claimed', 'running') AND NEW.status NOT IN ('claimed', 'running') AND OLD.started_ms IS NOT NULL
BEGIN
  UPDATE runs SET started_ms = NULL, work_ms = COALESCE(work_ms, 0) + MAX(0, MIN(
      CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER),
      COALESCE(CAST((julianday(NULLIF(OLD.lease_expires_at, '')) - 2440587.5) * 86400000 AS INTEGER),
               CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER))
    ) - OLD.started_ms)
  WHERE id = NEW.id;
END;`); err != nil {
		return fmt.Errorf("keeping runs.work_ms: %w", err)
	}
	// inbox_items.status_since_ms: when the item entered its status (Unix
	// ms). Triggers keep it on every write path, so no status change can
	// miss it. A row from before starts at its newest status change the
	// event feed still holds (updated_at moves with every edit, so it would
	// make a long wait look short), else at its updated_at.
	if err := ensureColumn(db, "inbox_items", "status_since_ms", "INTEGER"); err != nil {
		return err
	}
	// The key that claimed an open item (Service.Claim): only that key, or
	// an approver, may release the claim. NULL = a claim from before.
	if err := ensureColumn(db, "inbox_items", "claimed_by_key", "TEXT"); err != nil {
		return err
	}
	if _, err := db.Exec(`
WITH changed AS MATERIALIZED (
  SELECT item_id, MAX(occurred_ms) AS ms FROM integration_events
  WHERE type IN ('item.status_changed', 'item.created') AND item_id <> '' GROUP BY item_id
)
UPDATE inbox_items SET status_since_ms = COALESCE(
  (SELECT ms FROM changed WHERE changed.item_id = inbox_items.id),
  CAST((julianday(updated_at) - 2440587.5) * 86400000 AS INTEGER))
WHERE status_since_ms IS NULL;
CREATE TRIGGER IF NOT EXISTS inbox_status_since_insert AFTER INSERT ON inbox_items WHEN NEW.status_since_ms IS NULL
BEGIN
  UPDATE inbox_items SET status_since_ms = CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER) WHERE id = NEW.id;
END;
CREATE TRIGGER IF NOT EXISTS inbox_status_since_update AFTER UPDATE OF status ON inbox_items WHEN NEW.status IS NOT OLD.status
BEGIN
  UPDATE inbox_items SET status_since_ms = CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER) WHERE id = NEW.id;
END;`); err != nil {
		return fmt.Errorf("keeping inbox_items.status_since_ms: %w", err)
	}
	// After the column exists (schema.sql runs before ensureColumn).
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_runs_group ON runs(group_id) WHERE group_id IS NOT NULL`); err != nil {
		return fmt.Errorf("indexing runs.group_id: %w", err)
	}
	// item_outcomes.head_sha: the pull request's head when it was merged or
	// closed, to compare with the head the person signed off.
	if err := ensureColumn(db, "item_outcomes", "head_sha", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// watch_proposals.value/base: what accepting a proposal applies, and
	// what applied when the watcher proposed it.
	for _, col := range []string{"value", "base"} {
		if err := ensureColumn(db, "watch_proposals", col, "TEXT NOT NULL DEFAULT '' CHECK ("+col+" = '' OR json_valid("+col+"))"); err != nil {
			return err
		}
	}
	// watch_proposal_updates.applied: the value an accept applied.
	if err := ensureColumn(db, "watch_proposal_updates", "applied", "TEXT NOT NULL DEFAULT '' CHECK (applied = '' OR json_valid(applied))"); err != nil {
		return err
	}
	return nil
}

// widenRunGroupStages lets run_groups hold review-only panels
// (stage 'branch_review'): SQLite can't alter a CHECK, so a database created
// before it gets the table rebuilt once, from its own stored definition with
// the wider CHECK. Nothing references run_groups, so drop-and-rename is safe;
// the copy, swap and indexes commit together.
func widenRunGroupStages(db *sql.DB) error {
	const narrow = "CHECK (stage IN ('plan', 'review', 'qa'))"
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'run_groups'`).Scan(&ddl); err != nil {
		return fmt.Errorf("reading run_groups: %w", err)
	}
	if !strings.Contains(ddl, narrow) {
		return nil
	}
	wide := strings.Replace(ddl, narrow, "CHECK (stage IN ('plan', 'review', 'qa', 'branch_review'))", 1)
	i := strings.Index(wide, "run_groups")
	if i < 0 {
		return fmt.Errorf("unexpected run_groups definition: %s", ddl)
	}
	wide = wide[:i] + "run_groups_wide" + wide[i+len("run_groups"):]
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		wide,
		`INSERT INTO run_groups_wide SELECT * FROM run_groups`,
		`DROP TABLE run_groups`,
		`ALTER TABLE run_groups_wide RENAME TO run_groups`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_run_groups_open ON run_groups(item_id, stage) WHERE state = 'open'`,
		`CREATE INDEX IF NOT EXISTS idx_run_groups_deadline ON run_groups(state, deadline_ms)`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("widening run_groups stages: %w", err)
		}
	}
	return tx.Commit()
}

func ensureColumn(db *sql.DB, table, column, decl string) error {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return fmt.Errorf("inspecting %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notNull int
		var dfltValue any
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if _, err := db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, decl)); err != nil {
		return fmt.Errorf("adding %s.%s: %w", table, column, err)
	}
	return nil
}

// timestampColumns are every text timestamp column (run_groups stores Unix
// milliseconds and is not listed).
var timestampColumns = []struct{ table, column string }{
	{"sessions", "started_at"}, {"sessions", "updated_at"},
	{"agents", "first_seen_at"}, {"agents", "last_seen_at"},
	{"agent_states", "updated_at"}, {"agent_states", "stuck_at"},
	{"events", "created_at"},
	{"blackboard_entries", "created_at"}, {"blackboard_entries", "updated_at"},
	{"plans", "created_at"}, {"plans", "updated_at"},
	{"plan_items", "created_at"}, {"plan_items", "updated_at"},
	{"plan_revisions", "created_at"}, {"plan_revisions", "locked_at"},
	{"approvals", "created_at"},
	{"workspaces", "created_at"},
	{"inbox_items", "created_at"}, {"inbox_items", "updated_at"},
	{"api_keys", "created_at"}, {"api_keys", "last_used_at"}, {"api_keys", "revoked_at"},
	{"workspace_groups", "created_at"},
	{"audit_log", "created_at"},
	{"runs", "lease_expires_at"}, {"runs", "resume_after"}, {"runs", "retry_after"}, {"runs", "created_at"}, {"runs", "updated_at"},
	{"workers", "last_seen"}, {"workers", "updated_at"}, {"workers", "offline_at"},
}

// normalizeTimestamps rewrites every stored timestamp that is not yet in
// the fixed-width format, one transaction per column. Idempotent: only
// non-empty values of the wrong width are touched, so after the first run
// each startup is a cheap scan. Values that do not parse are left alone.
func normalizeTimestamps(db *sql.DB) error {
	for _, tc := range timestampColumns {
		if err := normalizeColumn(db, tc.table, tc.column); err != nil {
			return fmt.Errorf("normalizing %s.%s: %w", tc.table, tc.column, err)
		}
	}
	return nil
}

func normalizeColumn(db *sql.DB, table, column string) error {
	rows, err := db.Query(fmt.Sprintf(
		`SELECT rowid, %[1]s FROM %[2]s WHERE %[1]s IS NOT NULL AND %[1]s != '' AND length(%[1]s) != ?`, column, table), dbtime.Width)
	if err != nil {
		return err
	}
	type fix struct {
		rowid int64
		value string
	}
	var fixes []fix
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			return err
		}
		if t, perr := dbtime.Parse(raw); perr == nil {
			fixes = append(fixes, fix{id, dbtime.Format(t)})
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil || len(fixes) == 0 {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt := fmt.Sprintf(`UPDATE %s SET %s = ? WHERE rowid = ?`, table, column)
	for _, f := range fixes {
		if _, err := tx.Exec(stmt, f.value, f.rowid); err != nil {
			return err
		}
	}
	return tx.Commit()
}
