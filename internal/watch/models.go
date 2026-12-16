// Package watch is the watcher: a read-only run (stage `watch`) reads a
// closed item's record and proposes changes that would have avoided its
// friction. Its result is kept as records — observations and proposals —
// never in the item's text (the item's text reaches later runs as
// instructions). Nothing changes until a person accepts a proposal, and an
// accepted one goes through the paths skopos already has: a repository
// proposal becomes an open inbox item; a brief, config or pipeline proposal
// with a value is applied through the service that holds the setting, as
// the person who accepts it (apply.go), and one without is only marked.
//
// Watches start by themselves when the workspace's pipeline setting
// `watch.mode` is `close` (Sweep: items closed in the last day, one at a
// time per workspace, within the day's budget), or by hand.
package watch

import (
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrInvalidInput = errors.New("invalid input")
	ErrNotFound     = errors.New("not found")
	// ErrConflict: the proposal was decided already, or a watch of the
	// item is in flight.
	ErrConflict = errors.New("conflict")
	// ErrNotWatchRun: a watch tool called by anything but a watch run.
	ErrNotWatchRun = errors.New("only a watch run reads this")
)

// Observation kinds. Anything else the agent writes is "other".
var observationKinds = map[string]bool{
	"question": true, "stop": true, "cost": true, "finding": true,
	"setup": true, "outcome": true, "other": true, "proposal": true,
}

// Proposal targets: where an accepted change would land.
const (
	TargetRepository = "repository"
	TargetBrief      = "brief"
	TargetConfig     = "config"
	TargetPipeline   = "pipeline"
)

// Proposal states, derived from its updates.
const (
	StateOpen      = "open"
	StateAccepted  = "accepted"
	StateDismissed = "dismissed"
)

// Bounds on what one watch keeps.
const (
	maxObservations = 40
	maxProposals    = 20
	maxText         = 4 << 10
	maxChange       = 16 << 10
	maxName         = 200
	maxEvidence     = 20
	maxEvidenceLen  = 200
	maxNote         = 2000
)

// Result is what a watch run reports (ReportInput.Watch).
type Result struct {
	Summary      string        `json:"summary"`
	Observations []Observation `json:"observations"`
	Proposals    []Proposal    `json:"proposals"`
}

// Observation is one thing the watcher noticed about the item.
type Observation struct {
	ID        string    `json:"id,omitempty"`
	ItemID    string    `json:"item_id,omitempty"`
	RunID     string    `json:"run_id,omitempty"`
	Kind      string    `json:"kind"`
	Text      string    `json:"text"`
	Evidence  []string  `json:"evidence,omitempty"`
	CreatedAt time.Time `json:"created_at,omitzero"`
}

// Proposal is one change the watcher proposes.
type Proposal struct {
	ID          string   `json:"id,omitempty"`
	WorkspaceID string   `json:"workspace_id,omitempty"`
	ItemID      string   `json:"item_id,omitempty"`
	ItemTitle   string   `json:"item_title,omitempty"`
	RunID       string   `json:"run_id,omitempty"`
	Target      string   `json:"target"`
	Name        string   `json:"name"`
	Change      string   `json:"change"`
	Why         string   `json:"why"`
	Evidence    []string `json:"evidence,omitempty"`
	SameAs      string   `json:"same_as,omitempty"`
	// Value: what accepting the proposal applies (apply.go; none = the
	// person makes the change). Base: what applied to the same settings
	// when the watcher read them — set by the server, never the agent.
	Value     json.RawMessage `json:"value,omitempty"`
	Base      json.RawMessage `json:"base,omitempty"`
	CreatedAt time.Time       `json:"created_at,omitzero"`
	// Derived: open | accepted | dismissed, and the newest decision.
	State    string  `json:"state,omitempty"`
	Decision *Update `json:"decision,omitempty"`
	// Repeats: later proposals that name this one as same_as (list view).
	Repeats []string `json:"repeats,omitempty"`
}

// Update is a person's decision on a proposal.
type Update struct {
	Kind  string `json:"kind"` // accepted | dismissed
	Actor string `json:"actor"`
	Via   string `json:"via,omitempty"`
	Note  string `json:"note,omitempty"`
	// Result: what it became — an inbox item id (repository), or the
	// change applied: "config:<rev>", "brief:<rev>", "pipeline".
	Result string `json:"result,omitempty"`
	// Applied: the value the accept applied — the proposal's value, or the
	// person's edit of it (Edited). Absent when nothing was applied.
	Applied   json.RawMessage `json:"applied,omitempty"`
	Edited    bool            `json:"edited,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

// WatchRun is a watch run as the item's view shows it.
type WatchRun struct {
	ID         string    `json:"id"`
	Status     string    `json:"status"`
	Runner     string    `json:"runner"`
	Summary    string    `json:"summary,omitempty"`
	FailReason string    `json:"fail_reason,omitempty"`
	CostUSD    *float64  `json:"cost_usd,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// ItemView is everything the watcher has on one item.
type ItemView struct {
	ItemID       string        `json:"item_id"`
	Runs         []WatchRun    `json:"runs"`
	Observations []Observation `json:"observations"`
	Proposals    []Proposal    `json:"proposals"`
	// Skipped: why the automatic watch did not run ("" = it was not
	// skipped).
	Skipped string `json:"skipped,omitempty"`
	// OutcomeSkipped: why the outcome's watch did not run.
	OutcomeSkipped string `json:"outcome_skipped,omitempty"`
}
