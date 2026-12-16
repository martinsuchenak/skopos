package watch

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/dbtime"
	"github.com/martinsuchenak/skopos/internal/itemreport"
	"github.com/martinsuchenak/skopos/internal/qa"
	"github.com/martinsuchenak/skopos/internal/runs"
)

// Reads are what the watch tools read through (wired by serve).
type Reads struct {
	Report    func(ctx context.Context, itemID string) (*itemreport.Report, error)
	Log       func(ctx context.Context, runID string, after int64) (*runs.LogPage, error)
	Questions func(ctx context.Context, f qa.Filter) ([]qa.Row, error)
}

// SetReads wires the watch tools' reads.
func (s *Service) SetReads(r Reads) { s.reads = r }

// Bounds on what one tool call returns.
const (
	MaxLogBytes     = 64 << 10
	maxHistoryRows  = 60
	historyWindow   = 400 * 24 * time.Hour
	maxHistoryQuery = 200
)

// watchRun is the calling watch run, or ErrNotWatchRun: the watch tools
// answer only a watch run, and only about its own item and workspace.
func watchRun(ctx context.Context) (*auth.RunIdentity, error) {
	p := auth.PrincipalFromContext(ctx)
	if p == nil || p.Run == nil || p.Run.Stage != runs.StageWatch {
		return nil, ErrNotWatchRun
	}
	return p.Run, nil
}

// internal is the context the watch tools read with once they know the
// caller is a watch run: the reads below are limited to its item and
// workspace by this file, not by the run token's capabilities.
func internal(ctx context.Context) context.Context { return auth.WithPrincipal(ctx, nil) }

// RecordView is what watch_record answers: the item's report and what
// earlier watches of the item said, so a later one (at the outcome) says
// what is new instead of repeating them.
// A weekly watch's item is the period's: it gets Period instead of a
// report, and reads each item with watch_item_record.
type RecordView struct {
	Report         *itemreport.Report `json:"report,omitempty"`
	EarlierWatches []EarlierWatch     `json:"earlier_watches,omitempty"`
	Period         *PeriodView        `json:"period,omitempty"`
	// Settings: what applies to the workspace's config, pipeline and
	// briefs now — a proposal's value is written against it (watch_record
	// only; what the run read is kept, so a proposal's base is known).
	Settings *Snapshot `json:"settings,omitempty"`
	// ToValue: the item's open brief, config and pipeline proposals made
	// without a value (before proposals carried the change). The watch
	// proposes each again with its value, same_as the old one (refresh.go).
	ToValue []Proposal `json:"to_value,omitempty"`
}

// EarlierWatch is one finished watch of the item, oldest first.
type EarlierWatch struct {
	RunID        string        `json:"run_id"`
	At           time.Time     `json:"at"`
	Summary      string        `json:"summary"`
	Observations []Observation `json:"observations"`
	Proposals    []Proposal    `json:"proposals"`
}

// Record is the watch_record tool: the run's item's report and its
// earlier watches.
func (s *Service) Record(ctx context.Context) (*RecordView, error) {
	run, err := watchRun(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.periodOf(ctx, run.ItemID)
	if err != nil {
		return nil, err
	}
	var v *RecordView
	if p != nil {
		pv, err := s.periodView(ctx, p, run.ID)
		if err != nil {
			return nil, err
		}
		v = &RecordView{Period: pv}
	} else if v, err = s.itemRecord(ctx, run.ItemID, run.ID); err != nil {
		return nil, err
	}
	if s.configs != nil && s.pipes != nil {
		// Without the settings the watch still proposes, as text.
		if snap, err := s.snapshot(ctx, run.WorkspaceID); err == nil {
			v.Settings = snap
			s.seen(ctx, run.ID, run.ItemID, snap)
		} else {
			slog.Warn("watch: reading the settings for a watch", "run", run.ID, "err", err)
		}
	}
	return v, nil
}

// itemRecord is an item's report and its finished watches other than
// skipRun, oldest first.
func (s *Service) itemRecord(ctx context.Context, itemID, skipRun string) (*RecordView, error) {
	if s.reads.Report == nil {
		return nil, fmt.Errorf("%w: the item report is not available", ErrNotFound)
	}
	rep, err := s.reads.Report(internal(ctx), itemID)
	if err != nil {
		return nil, err
	}
	v := &RecordView{Report: rep}
	v.EarlierWatches, err = s.earlierWatches(ctx, `
		SELECT id, result_summary, created_at FROM runs
		WHERE item_id = ? AND stage = ? AND status = 'succeeded' AND id <> ?
		ORDER BY created_at, id`, itemID, runs.StageWatch, skipRun)
	if err != nil {
		return nil, err
	}
	if v.ToValue, err = s.toValue(ctx, itemID); err != nil {
		return nil, err
	}
	return v, nil
}

// earlierWatches reads watch runs (query selects id, summary, created_at)
// with what each observed and proposed.
func (s *Service) earlierWatches(ctx context.Context, query string, args ...any) ([]EarlierWatch, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var earlier []EarlierWatch
	for rows.Next() {
		var e EarlierWatch
		var at string
		if err := rows.Scan(&e.RunID, &e.Summary, &at); err != nil {
			_ = rows.Close()
			return nil, err
		}
		e.At, _ = dbtime.Parse(at)
		earlier = append(earlier, e)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	for i := range earlier {
		var err error
		if earlier[i].Observations, err = s.observations(ctx, `WHERE run_id = ?`, earlier[i].RunID); err != nil {
			return nil, err
		}
		if earlier[i].Proposals, err = s.proposals(ctx, `WHERE p.run_id = ?`, earlier[i].RunID); err != nil {
			return nil, err
		}
	}
	return earlier, nil
}

// RunLog is the watch_run_log tool: lines of one of the item's runs,
// numbered from 1, either a range (from..to) or those containing pattern
// (case ignored), at most MaxLogBytes.
func (s *Service) RunLog(ctx context.Context, runID string, from, to int, pattern string) (string, error) {
	run, err := watchRun(ctx)
	if err != nil {
		return "", err
	}
	runID = strings.TrimSpace(runID)
	var item string
	if err := s.db.QueryRowContext(ctx, `SELECT item_id FROM runs WHERE id = ?`, runID).Scan(&item); err != nil || !s.mayRead(ctx, run, item) {
		return "", fmt.Errorf("%w: run %s is not one of this item's runs", ErrNotFound, runID)
	}
	if s.reads.Log == nil {
		return "", fmt.Errorf("%w: run logs are not available", ErrNotFound)
	}
	if from < 1 {
		from = 1
	}
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	var b strings.Builder
	n, total, after := 0, 0, int64(0)
	cut := false
	for {
		page, err := s.reads.Log(internal(ctx), runID, after)
		if err != nil {
			return "", err
		}
		for _, r := range page.Records {
			n++
			total = n
			if cut || n < from || (to > 0 && n > to) {
				continue
			}
			if pattern != "" && !strings.Contains(strings.ToLower(r.Msg), pattern) {
				continue
			}
			line := fmt.Sprintf("%d\t%s\t%s\n", n, r.Src, r.Msg)
			if b.Len()+len(line) > MaxLogBytes {
				cut = true
				continue
			}
			b.WriteString(line)
		}
		if !page.More || page.Cursor == after {
			break
		}
		after = page.Cursor
	}
	if b.Len() == 0 {
		fmt.Fprintf(&b, "(no lines match; the log has %d lines)\n", total)
	}
	if cut {
		fmt.Fprintf(&b, "(cut at %d KB; the log has %d lines — ask for a narrower range)\n", MaxLogBytes>>10, total)
	}
	return b.String(), nil
}

// History is the watch_history tool: the workspace's earlier record —
// questions and their answers, findings and whether they were waived, and
// earlier watch proposals with what became of them — whose text contains
// query (case ignored; "" = the newest), from the last 400 days.
type History struct {
	Questions []HistoryQuestion `json:"questions"`
	Findings  []HistoryFinding  `json:"findings"`
	Proposals []Proposal        `json:"proposals"`
}

type HistoryQuestion struct {
	ItemID   string `json:"item_id"`
	Question string `json:"question"`
	Answer   string `json:"answer,omitempty"`
	State    string `json:"state"`
	Asker    string `json:"asker,omitempty"`
}

type HistoryFinding struct {
	ItemID   string    `json:"item_id"`
	Stage    string    `json:"stage"`
	Focus    string    `json:"focus,omitempty"`
	Severity string    `json:"severity"`
	Text     string    `json:"text"`
	Waived   bool      `json:"waived,omitempty"`
	At       time.Time `json:"at"`
}

func (s *Service) History(ctx context.Context, query string) (*History, error) {
	run, err := watchRun(ctx)
	if err != nil {
		return nil, err
	}
	query = strings.ToLower(oneLine(query, maxHistoryQuery))
	since := s.now().Add(-historyWindow)
	h := &History{Questions: []HistoryQuestion{}, Findings: []HistoryFinding{}, Proposals: []Proposal{}}
	if s.reads.Questions != nil {
		rows, err := s.reads.Questions(internal(ctx), qa.Filter{WorkspaceID: run.WorkspaceID, From: since})
		if err != nil {
			return nil, err
		}
		for i := len(rows) - 1; i >= 0 && len(h.Questions) < maxHistoryRows; i-- {
			r := rows[i]
			answer := r.Answer
			if answer == "" {
				answer = r.OptionText
			}
			if query != "" && !strings.Contains(strings.ToLower(r.Question+" "+answer), query) {
				continue
			}
			h.Questions = append(h.Questions, HistoryQuestion{ItemID: r.ItemID, Question: r.Question, Answer: answer, State: r.State, Asker: r.Asker})
		}
	}
	like := "%" + likeEscape(query) + "%"
	rows, err := s.db.QueryContext(ctx, `
		SELECT f.item_id, f.stage, f.focus, f.severity, f.text, f.created_ms,
			EXISTS (SELECT 1 FROM finding_updates u WHERE u.finding_id = f.id AND u.kind = 'waived')
		FROM review_findings f
		WHERE f.workspace_id = ? AND f.created_ms >= ? AND lower(f.text) LIKE ? ESCAPE '\'
		ORDER BY f.created_ms DESC LIMIT ?`, run.WorkspaceID, since.UnixMilli(), like, maxHistoryRows)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var f HistoryFinding
		var ms int64
		if err := rows.Scan(&f.ItemID, &f.Stage, &f.Focus, &f.Severity, &f.Text, &ms, &f.Waived); err != nil {
			_ = rows.Close()
			return nil, err
		}
		f.At = time.UnixMilli(ms).UTC()
		h.Findings = append(h.Findings, f)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	props, err := s.proposals(ctx, `WHERE p.workspace_id = ? AND p.created_ms >= ? AND lower(p.name || ' ' || p.change || ' ' || p.why) LIKE ? ESCAPE '\'`+notSetup,
		run.WorkspaceID, since.UnixMilli(), like)
	if err != nil {
		return nil, err
	}
	if len(props) > maxHistoryRows {
		props = props[:maxHistoryRows]
	}
	h.Proposals = props
	return h, nil
}

// mayRead reports whether a watch run may read an item's runs: its own
// item, or for a weekly watch an item of its period.
func (s *Service) mayRead(ctx context.Context, run *auth.RunIdentity, item string) bool {
	if item == run.ItemID {
		return true
	}
	p, err := s.periodOf(ctx, run.ItemID)
	return err == nil && p != nil && s.inPeriod(ctx, p, item)
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
