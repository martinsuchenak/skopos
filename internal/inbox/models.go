package inbox

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/martinsuchenak/skopos/internal/labels"
	"github.com/martinsuchenak/skopos/internal/qa"
)

// Status is an inbox item's lifecycle state. The manual path (docs/design/
// inbox.md) uses open/in_progress/converted/done/discarded; the agent
// workflow (docs/design/agent-pipeline.md §1) adds the machine phases:
//
//	open              captured, unprocessed
//	in_progress       claimed by an agent, being enriched
//	queued            the approver queued it for agent work (human-only action)
//	planning          a planner run owns it (system transition)
//	awaiting_approval the plan revision waits for the approver
//	approved          the revision is approved and locked (system continues)
//	implementing      a worker implements the approved revision
//	in_review         branch pushed; the approver reviews the head commit
//	converted         linked to a plan (plan_id set); completes with the plan
//	done              the linked plan completed / the approver marked it done (terminal)
//	discarded         rejected / won't do (terminal, retention-cleaned)
//	failed, blocked   terminal-ish run outcomes with a reason; both return
//	                  to their phase on retry or discard on reject
type Status string

// KindPeriod marks the watcher's hidden item for a weekly watch over a
// workspace's closed items: done from the start, never listed.
const KindPeriod = "period"

// KindDistil marks the hidden item a distil run (a person's captured
// prompts into candidate preferences, internal/prefs) is carried by.
const KindDistil = "distil"

// KindSetup marks the hidden item that holds a workspace's setup
// proposals (internal/watch setup.go): done from the start, never listed.
const KindSetup = "setup"

const (
	StatusOpen       Status = "open"
	StatusInProgress Status = "in_progress"
	// Workflow statuses (agent-pipeline §1). System transitions
	// (planning, implementing, in_review, failed, blocked) happen only as a
	// side effect of runs — never from the human actions.
	StatusQueued           Status = "queued"
	StatusPlanning         Status = "planning"
	StatusAwaitingApproval Status = "awaiting_approval"
	StatusApproved         Status = "approved"
	StatusImplementing     Status = "implementing"
	StatusInReview         Status = "in_review"
	StatusFailed           Status = "failed"
	StatusBlocked          Status = "blocked"
	StatusConverted        Status = "converted"
	StatusDone             Status = "done"
	StatusDiscarded        Status = "discarded"
	// StatusNeedsYou is a list filter only, never an item's status: the
	// phases that wait for an approver (plan gate, sign-off, blocked/failed).
	StatusNeedsYou Status = "needs_you"
)

// Transition classes: who may perform a status change. Human actions
// additionally require the approver permission; system transitions are the
// executor's (runs) and record a reason.
type TransitionActor string

const (
	ActorHuman  TransitionActor = "human"
	ActorSystem TransitionActor = "system"
)

// workflowEdges is the frozen transition matrix (docs/design/agent-pipeline.md
// §1, diagram "Item workflow statuses"). failed shares blocked's edges.
var workflowEdges = map[Status]map[Status]TransitionActor{
	StatusOpen:       {StatusQueued: ActorHuman},
	StatusInProgress: {StatusQueued: ActorHuman}, // queue implies release (review fix 11)
	// queued → implementing: a review-only item's branch_review run is
	// claimed. Review-only items only (reviewOnlyEdge), like in_review →
	// planning below.
	StatusQueued: {StatusPlanning: ActorSystem, StatusImplementing: ActorSystem, StatusDiscarded: ActorHuman},
	// Planning runs block too (review fix 5): a planner needing clarification
	// pauses exactly like an implementer.
	// planning → done: the planner found nothing to do on an item whose
	// plan the approver lets the server approve (NothingToDo only; the
	// transition endpoint refuses it).
	StatusPlanning:         {StatusAwaitingApproval: ActorSystem, StatusBlocked: ActorSystem, StatusFailed: ActorSystem, StatusDiscarded: ActorHuman, StatusDone: ActorSystem},
	StatusAwaitingApproval: {StatusApproved: ActorHuman, StatusPlanning: ActorHuman, StatusDiscarded: ActorHuman},
	StatusApproved:         {StatusImplementing: ActorSystem, StatusDiscarded: ActorHuman},
	StatusImplementing:     {StatusAwaitingApproval: ActorSystem, StatusInReview: ActorSystem, StatusBlocked: ActorSystem, StatusFailed: ActorSystem, StatusDiscarded: ActorHuman},
	// Retry (with an answer) is the approver's action — the answer feeds the next
	// run's prompt. The target is the phase the item was blocked from:
	// implementing when a revision is locked, planning otherwise (Retry).
	StatusBlocked: {StatusImplementing: ActorHuman, StatusPlanning: ActorHuman, StatusDiscarded: ActorHuman},
	StatusFailed:  {StatusImplementing: ActorHuman, StatusPlanning: ActorHuman, StatusDiscarded: ActorHuman},
	// in_review → planning: changes requested on a review-only item, which
	// has no plan yet — the handover is planned first.
	StatusInReview: {StatusImplementing: ActorHuman, StatusPlanning: ActorHuman, StatusDone: ActorHuman, StatusDiscarded: ActorHuman},
}

// WorkflowTransition reports who may move an item from one workflow status
// to another, and whether the edge exists at all (ok false = illegal move).
// Non-workflow statuses (open, in_progress, converted, done, discarded) have
// no workflow edges; their transitions stay on the manual path (claim,
// convert, discard, …) and are not governed by this matrix.
func WorkflowTransition(from, to Status) (actor TransitionActor, ok bool) {
	edges, exists := workflowEdges[from]
	if !exists {
		return "", false
	}
	actor, ok = edges[to]
	return actor, ok
}

// IsWorkflowStatus reports whether s is one of the agent-pipeline phases.
func IsWorkflowStatus(s Status) bool {
	switch s {
	case StatusQueued, StatusPlanning, StatusAwaitingApproval, StatusApproved,
		StatusImplementing, StatusInReview, StatusFailed, StatusBlocked:
		return true
	}
	return false
}

type Item struct {
	ID          string   `json:"id"`
	WorkspaceID string   `json:"workspace_id,omitempty"`
	Title       string   `json:"title"`
	Content     string   `json:"content,omitempty"`
	Tags        []string `json:"tags"`
	Status      Status   `json:"status"`
	Priority    *int     `json:"priority,omitempty"`
	// SlackThreadTS is the relay's notification thread root for this item
	// (empty = no thread yet). Persisted so a server restart re-binds the
	// thread instead of stranding replies in a dead one.
	SlackThreadTS    string `json:"slack_thread_ts,omitempty"`
	ClaimedByAgentID string `json:"claimed_by_agent_id,omitempty"`
	AuthorAgentID    string `json:"author_agent_id"`
	PlanID           string `json:"plan_id,omitempty"`
	// Agents is the item's multi-agent switch for stage groups: "panel"
	// (the repository's configured agents), "solo" (one agent), or empty
	// (the repository default, --agents-default).
	Agents string `json:"agents,omitempty"`
	// Branch is the branch the item works on, named by the approver: an existing
	// one is taken over (handover, review), a new one is created under this
	// name. Empty = the worker names it (branch_template).
	Branch string `json:"branch,omitempty"`
	// Ref is the item's external reference (a ticket or job number), the
	// {ref} of a repository's branch template.
	Ref string `json:"ref,omitempty"`
	// ExternalURL links the item back to the job it came from in another
	// system (https only).
	ExternalURL string `json:"external_url,omitempty"`
	// Needs lists the labels the item needs of a worker (internal/labels):
	// its runs, in every stage, go only to a worker an operator gave all of
	// them. Empty = any worker serving the workspace.
	Needs []string `json:"needs,omitempty"`
	// AutoApprovePlan: a plan the planner wrote without a question is
	// approved by the server (autoapprove.go); the branch still comes to
	// the approver. AutoApproveBy is who switched it on.
	AutoApprovePlan bool   `json:"auto_approve_plan,omitempty"`
	AutoApproveBy   string `json:"auto_approve_by,omitempty"`
	// Template is the template the item was started from, TemplateRev the
	// revision ("" = typed by hand).
	Template    string `json:"template,omitempty"`
	TemplateRev string `json:"template_rev,omitempty"`
	// Flow is "review" for a review-only item (the agent reviews an
	// existing branch; nothing is planned or implemented), "" otherwise.
	Flow      string    `json:"flow,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// StatusSince: when the item entered its status (kept by the database
	// on every status change): how long it has waited at a gate.
	StatusSince *time.Time `json:"status_since,omitempty"`
	// Kind: "" for an item people work; KindPeriod for the watcher's hidden
	// item that carries a weekly watch (internal/watch).
	Kind string `json:"kind,omitempty"`
	// Person: who the item was made for (the creating key's person, or a
	// delegate's); their confirmed preferences reach its runs
	// (internal/prefs).
	Person string `json:"person,omitempty"`
	// Outcome: what became of the item's branch after sign-off, when the
	// worker reported it (outcome.go).
	Outcome *BranchOutcome `json:"outcome,omitempty"`
	// OutcomeCheck: how the look-up of the branch's pull request is going
	// while no outcome is recorded (outcomecheck.go); nil before the first.
	OutcomeCheck *OutcomeCheckState `json:"outcome_check,omitempty"`
	// BranchTip: commits on the branch after the one review and QA tested,
	// as the implementing worker last saw them (branchtip.go).
	BranchTip *BranchTip `json:"branch_tip,omitempty"`

	// Read-path hydration. List rows carry only Excerpt (content is dropped);
	// GetItem fills ContentHTML (dashboard-safe rendering) and, when the item
	// is converted, the linked Plan summary.
	ContentHTML string       `json:"content_html,omitempty"`
	Excerpt     string       `json:"excerpt,omitempty"`
	Plan        *PlanSummary `json:"plan,omitempty"`
	// ContentParts is the content cut for the dashboard's detail view:
	// The author's text, then the pipeline's sections in rounds. Filled by
	// GET /api/inbox/{id}?parts=1 only.
	ContentParts *ContentParts `json:"content_parts,omitempty"`
	// AnswersMatched: on an action's response, what its answers were read
	// as (internal/qa Match): linked to a question, or a general answer.
	AnswersMatched []qa.Match `json:"answers_matched,omitempty"`
	// AnswersSkipped: on a gate action's response, the open questions it
	// left unanswered (recorded as skipped).
	AnswersSkipped []qa.Match `json:"answers_skipped,omitempty"`
	// StartError: on a create with start, why the item was created but
	// not started (it stays open).
	StartError string `json:"start_error,omitempty"`
}

// PlanSummary is the linked plan shown on converted items (LEFT JOIN on read;
// nil when the plan row no longer exists).
type PlanSummary struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// Per-item multi-agent switch values (Item.Agents).
const (
	AgentsPanel = "panel"
	AgentsSolo  = "solo"
)

// FlowReview marks a review-only item (Item.Flow).
const FlowReview = "review"

var (
	reBranchName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	reRef        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

// NormalizeBranch validates a branch name the way git and the worker's
// push guard will: letters, digits, '.', '_', '/', '-'; no "..", "//",
// "@{", trailing '/' or '.', and no ".lock" component. Empty = none.
func NormalizeBranch(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	bad := len(v) > 120 || !reBranchName.MatchString(v) ||
		strings.Contains(v, "..") || strings.Contains(v, "//") ||
		strings.HasSuffix(v, "/") || strings.HasSuffix(v, ".")
	for _, part := range strings.Split(v, "/") {
		if strings.HasSuffix(part, ".lock") || strings.HasPrefix(part, ".") {
			bad = true
		}
	}
	if bad {
		return "", fmt.Errorf("%w: %q is not a usable branch name", ErrInvalidInput, v)
	}
	return v, nil
}

// NormalizeRef validates an external reference (JOB100234): letters,
// digits, '.', '_', '-', at most 40 characters. Empty = none.
func NormalizeRef(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	if len(v) > 40 || !reRef.MatchString(v) || strings.Contains(v, "..") || strings.HasSuffix(v, ".") {
		return "", fmt.Errorf("%w: %q is not a usable reference (letters, digits, '.', '_', '-')", ErrInvalidInput, v)
	}
	return v, nil
}

// maxExternalURL bounds Item.ExternalURL.
const maxExternalURL = 2000

// NormalizeExternalURL validates a link to the item's job elsewhere: an
// absolute https URL with a host, at most 2000 characters. Empty = none.
func NormalizeExternalURL(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil || len(v) > maxExternalURL || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%w: external_url must be an https URL of at most %d characters", ErrInvalidInput, maxExternalURL)
	}
	return v, nil
}

// NormalizeNeeds validates the labels an item needs of its worker
// (internal/labels): lower-cased, deduplicated, sorted; nil = none.
func NormalizeNeeds(v []string) ([]string, error) {
	list, err := labels.Normalize(v)
	if err != nil {
		return nil, fmt.Errorf("%w: needs: %s", ErrInvalidInput, strings.TrimPrefix(err.Error(), labels.ErrInvalid.Error()+": "))
	}
	return list, nil
}

// Start values for CreateInput.Start.
const (
	StartQueue  = "queue"
	StartReview = "review"
)

// NormalizeAgents validates an agents value: "panel", "solo", or empty
// (repository default). "default" is accepted as an alias for empty.
func NormalizeAgents(v string) (string, error) {
	switch v = strings.ToLower(strings.TrimSpace(v)); v {
	case "", "default":
		return "", nil
	case AgentsPanel, AgentsSolo:
		return v, nil
	}
	return "", fmt.Errorf("%w: agents must be panel, solo or default, not %q", ErrInvalidInput, v)
}

var (
	ErrInvalidInput = errors.New("invalid inbox input")
	// ErrStaleRevision mirrors plans.ErrStaleRevision for the inbox surface
	// (approve naming content that changed since the approver saw it) — handlers
	// map it to 409 so clients re-show the plan.
	ErrStaleRevision    = errors.New("revision is stale: a newer revision exists or the plan changed since the snapshot")
	ErrNotFound         = errors.New("not found")
	ErrClaimConflict    = errors.New("item already claimed by another agent")
	ErrAlreadyConverted = errors.New("item already converted to a plan")
	ErrFrozen           = errors.New("item is no longer editable")
)

// CreateInput captures a new item. WorkspaceID may be empty for root
// principals: the item is captured UNFILED (visible to root only) until it
// is filed — rough ideas legitimately precede the where-does-this-belong
// decision. Scoped keys must name a workspace (an unfiled item would be
// invisible to its own creator).
type CreateInput struct {
	WorkspaceID   string   `json:"workspace_id"`
	Title         string   `json:"title"`
	Content       string   `json:"content,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	Priority      int      `json:"priority,omitempty"`
	AuthorAgentID string   `json:"author_agent_id"`
	// Agents: "panel", "solo", or empty for the repository default.
	Agents string `json:"agents,omitempty"`
	// Branch and Ref: see Item.
	Branch string `json:"branch,omitempty"`
	Ref    string `json:"ref,omitempty"`
	// ExternalURL: see Item.
	ExternalURL string `json:"external_url,omitempty"`
	// Needs: see Item.
	Needs []string `json:"needs,omitempty"`
	// AutoApprovePlan approves the plan automatically when the planner
	// asks no question (an approver only). nil = the template's setting, or
	// off; false keeps it off even from a template that sets it.
	AutoApprovePlan *bool `json:"auto_approve_plan,omitempty"`
	// Template starts the item from a template held for its workspace
	// (pipeline item templates): the fields the request leaves empty come
	// from it, and Extra is appended to its brief.
	Template string `json:"template,omitempty"`
	Extra    string `json:"extra,omitempty"`
	// Start: "queue" (the pipeline) or "review" (review-only) starts the
	// item right after creating it, as POST /api/inbox/{id}/queue or
	// /review would (approver permission). Empty = the item stays open.
	Start string `json:"start,omitempty"`
	// Via labels the surface for the start's audit entry (the REST
	// handler fills it from X-Skopos-Via).
	Via string `json:"-"`
}

// ListFilter selects items for ListItemsFilter. Empty fields match
// anything; Ref is an exact match. Needs is a comma-separated list of
// worker labels: the items that need every one of them ("stock" also finds
// an item that needs stock and plant-2); NeedsAny ("*") finds every item
// that needs a label at all.
type ListFilter struct {
	WorkspaceID string
	Status      string
	Tag         string
	Query       string
	Ref         string
	Needs       string

	// needs is Needs normalised by the service (ListItemsFilter): the
	// storage reads only this and needsAny.
	needs    []string
	needsAny bool
}

// NeedsAny is the Needs filter for "needs a label, whichever".
const NeedsAny = "*"

// UpdateInput is the enrichment patch. Tags is a pointer so an explicit empty
// array clears the tags while an absent field leaves them unchanged. Priority
// follows the same shape: nil = unchanged, 0 = clear (back to unordered),
// >= 1 = set. A non-empty WorkspaceID files (or re-files) the item while it
// is still editable.
type UpdateInput struct {
	Title       string    `json:"title,omitempty"`
	Content     string    `json:"content,omitempty"`
	Tags        *[]string `json:"tags,omitempty"`
	Priority    *int      `json:"priority,omitempty"`
	WorkspaceID string    `json:"workspace_id,omitempty"`
	// Agents: nil = unchanged, "" = back to the repository default,
	// "panel" / "solo" = set.
	Agents *string `json:"agents,omitempty"`
	// Branch and Ref: nil = unchanged, "" = clear.
	Branch *string `json:"branch,omitempty"`
	Ref    *string `json:"ref,omitempty"`
	// ExternalURL: nil = unchanged, "" = clear.
	ExternalURL *string `json:"external_url,omitempty"`
	// Needs: nil = unchanged, an empty list = any worker again.
	Needs *[]string `json:"needs,omitempty"`
	// AutoApprovePlan: nil = unchanged (an approver only).
	AutoApprovePlan *bool `json:"auto_approve_plan,omitempty"`
	// Via labels the surface for the audit log of workflow-item edits
	// (dashboard, slack, cli, mcp); the REST handler defaults it.
	Via string `json:"via,omitempty"`
}

// ConvertInput links an existing plan (created separately via the plan tools)
// to the item and moves it to converted.
type ConvertInput struct {
	PlanID string `json:"plan_id"`
}

// ReorderInput sets an explicit order: the listed ids receive priorities
// 1..N (the board's drag-and-drop renumbering). Items absent from the list
// keep their priority; the caller clears unprioritized ones explicitly.
type ReorderInput struct {
	IDs []string `json:"ids"`
}
