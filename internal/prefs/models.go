// Package prefs is the operator's brain, its second half: preferences.
// A distil run (stage "distil", on a hidden item per person and workspace)
// reads a person's captured prompts (internal/captures) and gate decisions
// in one workspace and proposes candidate preferences — how that person
// wants agents to work — each resting on its evidence. Nothing reaches an
// agent until a person confirms it: the person for their own (personal
// scope), an approver for a workspace or a group. Confirmed preferences are
// handed to agents through skopos_context and in pipeline runs' prompts.
//
// Preferences are guidance text, never grants: the server refuses one that
// names a tool, a command, a host or a credential.
package prefs

import (
	"errors"
	"time"
)

var (
	ErrInvalidInput = errors.New("invalid input")
	ErrNotFound     = errors.New("preference not found")
	ErrForbidden    = errors.New("forbidden")
	ErrConflict     = errors.New("conflict")
	// ErrNotDistilRun: the distil tool answers a distil run's token only.
	ErrNotDistilRun = errors.New("only a distil run may call this tool")
)

// States: the newest update's kind, else candidate.
const (
	StateCandidate = "candidate"
	StateConfirmed = "confirmed"
	StateDismissed = "dismissed"
	StateRetired   = "retired"
)

// ScopePersonal applies to one person in every workspace they work in;
// "workspace:<id>" to everyone working there; "group:<id>" to everyone in
// the group's workspaces.
const ScopePersonal = "personal"

// Kinds a preference may have (anything else is read as practice).
var Kinds = []string{"practice", "style", "process", "tooling", "do-not"}

// Bounds.
const (
	MaxText     = 600
	MaxEvidence = 20
	// MaxAgentBytes bounds the preferences one agent is handed.
	MaxAgentBytes = 8 << 10
	maxList       = 500
)

// Preference is a candidate and what became of it.
type Preference struct {
	ID            string    `json:"id"`
	Person        string    `json:"person"`
	WorkspaceID   string    `json:"workspace_id"`
	RunID         string    `json:"run_id,omitempty"`
	Scope         string    `json:"scope"`
	Kind          string    `json:"kind"`
	Text          string    `json:"text"`
	Evidence      []string  `json:"evidence"`
	SameAs        string    `json:"same_as,omitempty"`
	ConflictsWith string    `json:"conflicts_with,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	State         string    `json:"state"`
	Decision      *Update   `json:"decision,omitempty"`
	// Repeats: corrections a distil run found captured after it was
	// confirmed, of what it covers (preference_repeats).
	Repeats int `json:"repeats"`
}

// Update is a decision on a preference. A confirm carries the scope and
// text that apply (the candidate's, or what the person changed).
type Update struct {
	Kind      string    `json:"kind"`
	Scope     string    `json:"scope,omitempty"`
	Text      string    `json:"text,omitempty"`
	Actor     string    `json:"actor"`
	Via       string    `json:"via,omitempty"`
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Applied is a confirmed preference as an agent gets it.
type Applied struct {
	ID    string `json:"id"`
	Scope string `json:"scope"`
	Kind  string `json:"kind"`
	Text  string `json:"text"`
}
