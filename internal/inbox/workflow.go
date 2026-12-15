package inbox

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/martinsuchenak/skopos/internal/approvals"
	"github.com/martinsuchenak/skopos/internal/audit"
	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/plans"
	"github.com/martinsuchenak/skopos/internal/qa"
)

// The agent-pipeline workflow on inbox items (docs/design/agent-pipeline.md
// §1). Statuses and the transition matrix live in models.go; this file adds
// the human actions (approver-gated), the system-transition path for the
// executor, and the audit-logged timeline view.

// AuditRecorder is the audit sink; internal/audit.Service satisfies it.
type AuditRecorder interface {
	Record(ctx context.Context, input audit.RecordInput) error
	Timeline(ctx context.Context, entityType, entityID string) ([]audit.Entry, error)
}

// PlanRevisions gives the workflow actions access to plan revisions (the
// plans service satisfies it); used to bind approvals and lock them.
type PlanRevisions interface {
	LatestRevision(ctx context.Context, planID string) (*plans.Revision, error)
	LockRevision(ctx context.Context, revisionID string) error
	VerifyRevisionCurrent(ctx context.Context, planID string) (*plans.Revision, error)
	AmendRevision(ctx context.Context, planID, baseSHA string) (*plans.Revision, error)
	CreateRevision(ctx context.Context, planID, baseSHA string) (*plans.Revision, error)
	// Plan candidates (multi-agent planning).
	GetRevision(ctx context.Context, revisionID string) (*plans.Revision, error)
	ApproveCandidate(ctx context.Context, planID, revisionID string) (*plans.Revision, error)
	SupersedeOpenCandidates(ctx context.Context, planID string) error
	OpenCandidates(ctx context.Context, planID string) ([]plans.Revision, error)
}

// SeededQueuer is the optional run-queue capability for revising one plan
// candidate: a single plan run, pinned to the candidate's runner, seeded
// with the candidate (internal/runs.Service satisfies it).
type SeededQueuer interface {
	QueueSeeded(ctx context.Context, itemID, workspaceID, stage, seedRevisionID, runner string) (string, error)
}

// ApprovalLog records human decisions; internal/approvals.Service satisfies it.
// QuestionLog is the question-and-answer record (internal/qa.Service): the
// workflow actions check and record answers through it, and an older
// worker's appended questions sections are recorded from item edits.
type QuestionLog interface {
	Prepare(ctx context.Context, itemID, workspaceID, action string, in qa.AnswersInput, gate bool) (*qa.Prepared, error)
	Commit(ctx context.Context, p *qa.Prepared, approvalID, via string) error
	Record(ctx context.Context, itemID string) (*qa.Record, error)
	ImportAppended(ctx context.Context, itemID, workspaceID, appended string) error
	ImportItem(ctx context.Context, itemID, workspaceID, content string, created time.Time) (bool, error)
	Search(ctx context.Context, f qa.Filter) ([]qa.Row, error)
}

type ApprovalLog interface {
	Record(ctx context.Context, input approvals.RecordInput) (approvals.Entry, error)
	// Prepare and WriteIn record a decision inside the transaction of the
	// status change it is for (a plan approval): refused, it leaves nothing.
	Prepare(ctx context.Context, input approvals.RecordInput) (approvals.Entry, error)
	WriteIn(ctx context.Context, db approvals.Execer, e approvals.Entry) error
	List(ctx context.Context, itemID string) ([]approvals.Entry, error)
}

// RunQueuer is the run-queue hook (internal/runs.Service satisfies it):
// queueing an item queues its plan run; approving queues the implement run
// bound to the approved revision and base; request-changes and retry queue
// the stage they return the item to; reject/done cancel the item's active
// runs; approving an amendment resumes the paused run it froze. Nil
// disables (pure 1a mode).
type RunQueuer interface {
	QueueStage(ctx context.Context, itemID, workspaceID, stage, planRevID, baseSHA, branch string) (string, error)
	CancelRun(ctx context.Context, runID, reason string) error
	CancelItem(ctx context.Context, itemID, reason string) error
	ResumeItem(ctx context.Context, itemID, planRevID, baseSHA string) error
}

const auditEntityItem = "inbox_item"

// auditItem records one transition, best-effort: an audit failure never
// blocks the mutation that produced it (plan 01a0bf7c).
func (s *Service) auditItem(ctx context.Context, itemID, action, via, notes, agentID string) {
	if s.auditSink == nil {
		return
	}
	ws, err := s.store.ItemWorkspace(ctx, itemID)
	if err != nil {
		return
	}
	_ = s.auditSink.Record(ctx, audit.RecordInput{
		WorkspaceID: ws,
		EntityType:  auditEntityItem,
		EntityID:    itemID,
		Action:      action,
		Via:         via,
		Notes:       notes,
		AgentID:     agentID,
	})
}

// transition is the shared engine behind every workflow move: scope check,
// matrix check (from → to for this actor class), then the write, event, and
// audit record. Human transitions require the approver permission; system
// transitions only require workspace scope (the executor's key).
func (s *Service) transition(ctx context.Context, itemID string, to Status, class TransitionActor, action, via, notes, agentID string) (*Item, error) {
	return s.transitionWith(ctx, itemID, to, class, action, via, notes, agentID, nil)
}

// appendNotes returns the in-transaction mutation that appends a markdown
// section of human notes to the item (nil when there are none) — the stage
// prompts read exactly these sections. Bounded like a retry answer.
func (s *Service) appendNotes(ctx context.Context, heading, notes string) (func(tx Store, cur *Item) error, error) {
	notes = strings.TrimSpace(notes)
	if notes == "" {
		return nil, nil
	}
	if len(notes) > maxAnswerLen {
		return nil, fmt.Errorf("%w: notes are %d bytes; the limit is %d", ErrInvalidInput, len(notes), maxAnswerLen)
	}
	return func(tx Store, cur *Item) error {
		content := cur.Content + "\n\n" + heading + "\n\n" + notes + "\n"
		if err := tx.UpdateItem(ctx, cur.ID, cur.WorkspaceID, cur.Title, content, tagsJSON(cur.Tags), cur.Priority, s.now().UTC()); err != nil {
			return err
		}
		cur.Content = content // a chained append (chainMutations) builds on this one
		return nil
	}, nil
}

// transitionWith is transition plus an optional in-transaction mutation of
// the freshly read item, run after the matrix check and before the status
// write: the mutation and the move commit together or not at all (review
// M6 — Retry's answer append).
func (s *Service) transitionWith(ctx context.Context, itemID string, to Status, class TransitionActor, action, via, notes, agentID string, mutate func(tx Store, item *Item) error) (*Item, error) {
	if class == ActorHuman {
		if err := auth.RequireApprover(ctx); err != nil {
			return nil, err
		}
	}
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return nil, err
	}
	itemID = strings.TrimSpace(itemID)
	from := Status("")
	err := s.store.RunInTx(ctx, func(tx Store) error {
		item, err := tx.GetItem(ctx, itemID)
		if err != nil {
			return err
		}
		from = item.Status
		actor, ok := WorkflowTransition(item.Status, to)
		if !ok {
			return fmt.Errorf("%w: %s is not a workflow transition from %s to %s", ErrInvalidInput, statusLabel(item.Status), item.Status, to)
		}
		if actor != class {
			return fmt.Errorf("%w: transition %s → %s belongs to the %s (this call is %s)", ErrInvalidInput, item.Status, to, actor, class)
		}
		if err := reviewOnlyEdge(item, to); err != nil {
			return err
		}
		if item.Status == StatusPlanning && to == StatusDone && NothingToDoReason(ctx) == "" {
			return fmt.Errorf("%w: planning → done only when the planner found nothing to do", ErrInvalidInput)
		}
		if mutate != nil {
			if err := mutate(tx, item); err != nil {
				return err
			}
		}
		if err := tx.SetStatus(ctx, itemID, to, s.now().UTC()); err != nil {
			return err
		}
		kind, reason := actorPerson, ""
		if class == ActorSystem {
			kind, reason = actorSystem, notes
		}
		return s.emitStatus(ctx, tx, item, to, kind, reason)
	})
	if err != nil {
		return nil, err
	}
	s.publishItem(ctx, itemID)
	s.auditItem(ctx, itemID, action, via, notes, agentID)
	// A plan gate the server approves at once is not announced: the
	// approval that follows is (autoapprove.go).
	if s.itemNotifier != nil && (to != StatusAwaitingApproval || !quietGate(ctx)) {
		s.itemNotifier.NotifyItem(ctx, itemID, from, to)
	}
	return s.store.GetItem(ctx, itemID)
}

// --- human actions (approver-gated; agent and worker keys never pass) ---

// Queue moves an open item into the agent workflow (R1) and queues its plan
// run. The run is queued BEFORE the status change and cancelled if the
// change fails, so a failure is cleanly retryable (review M3).
func (s *Service) Queue(ctx context.Context, itemID, via string) (*Item, error) {
	// N1: authorize and matrix-validate BEFORE any side effect — queueing
	// first let a non-approver mint runs whose transition then failed.
	if err := auth.RequireApprover(ctx); err != nil {
		return nil, err
	}
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return nil, err
	}
	cur, err := s.store.GetItem(ctx, strings.TrimSpace(itemID))
	if err != nil {
		return nil, err
	}
	if _, ok := WorkflowTransition(cur.Status, StatusQueued); !ok {
		return nil, fmt.Errorf("%w: %s cannot be queued (item is %s)", ErrInvalidInput, statusLabel(cur.Status), statusLabel(cur.Status))
	}
	var queuedRun string
	if s.runQueuer != nil {
		id, qErr := s.runQueuer.QueueStage(ctx, cur.ID, cur.WorkspaceID, "plan", "", "", "")
		if qErr != nil {
			return nil, qErr
		}
		queuedRun = id
	}
	// A restored or reopened review-only item starts over as an ordinary
	// one.
	clearFlow := func(tx Store, cur *Item) error {
		if cur.Flow == "" {
			return nil
		}
		return tx.SetFlow(ctx, cur.ID, "", s.now().UTC())
	}
	item, err := s.transitionWith(ctx, itemID, StatusQueued, ActorHuman, "inbox.queue", via, "", "", clearFlow)
	if err != nil && s.runQueuer != nil && queuedRun != "" {
		// Targeted compensation (N1): cancel only the run this call made.
		_ = s.runQueuer.CancelRun(ctx, queuedRun, "queue transition failed")
	}
	return item, err
}

// ReviewBranch queues a review-only item: the agent runs the repository's
// checks on an existing branch and reviews it; nothing is planned or
// implemented. The item needs its branch, or the reference the repository's
// branch template names it by (the worker resolves and finds it). Changes
// requested afterwards turn it into a handover.
func (s *Service) ReviewBranch(ctx context.Context, itemID, via string) (*Item, error) {
	if err := auth.RequireApprover(ctx); err != nil {
		return nil, err
	}
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return nil, err
	}
	cur, err := s.store.GetItem(ctx, strings.TrimSpace(itemID))
	if err != nil {
		return nil, err
	}
	if _, ok := WorkflowTransition(cur.Status, StatusQueued); !ok {
		return nil, fmt.Errorf("%w: %s cannot be queued for a review (item is %s)", ErrInvalidInput, statusLabel(cur.Status), statusLabel(cur.Status))
	}
	if cur.WorkspaceID == "" {
		return nil, fmt.Errorf("%w: file the item in a workspace first", ErrInvalidInput)
	}
	if cur.Branch == "" && cur.Ref == "" {
		return nil, fmt.Errorf("%w: set the branch to review (or the reference the repository's branch names use)", ErrInvalidInput)
	}
	var queuedRun string
	if s.runQueuer != nil {
		id, qErr := s.runQueuer.QueueStage(ctx, cur.ID, cur.WorkspaceID, StageBranchReview, "", "", cur.Branch)
		if qErr != nil {
			return nil, qErr
		}
		queuedRun = id
	}
	setFlow := func(tx Store, cur *Item) error {
		return tx.SetFlow(ctx, cur.ID, FlowReview, s.now().UTC())
	}
	item, err := s.transitionWith(ctx, itemID, StatusQueued, ActorHuman, "inbox.review", via, "", "", setFlow)
	if err != nil && s.runQueuer != nil && queuedRun != "" {
		_ = s.runQueuer.CancelRun(ctx, queuedRun, "review transition failed")
	}
	return item, err
}

// reviewOnlyEdge refuses the two edges that exist only for review-only
// items on any other item: queued → implementing would let an executor
// skip the plan gate, and in_review → planning would re-plan an
// implemented item past its approval.
func reviewOnlyEdge(item *Item, to Status) error {
	if item.Flow == FlowReview {
		return nil
	}
	if (item.Status == StatusQueued && to == StatusImplementing) || (item.Status == StatusInReview && to == StatusPlanning) {
		return fmt.Errorf("%w: %s → %s is only for review-only items", ErrInvalidInput, item.Status, to)
	}
	return nil
}

// StageBranchReview is the run stage of a review-only item
// (internal/runs.StageBranchReview).
const StageBranchReview = "branch_review"

// noLockedPlan reports a review-only item that has not been planned: its
// changes go to a handover plan, its retries re-run the review.
func (s *Service) noLockedPlan(ctx context.Context, item *Item) bool {
	rev, _ := s.approvedRevision(ctx, item)
	return item.Flow == FlowReview && rev == ""
}

// ApproveInput binds an approval to exactly what the approver saw (review fix 3):
// the revision id his client rendered, and optionally its content hash.
type ApproveInput struct {
	Notes string
	// Answers are the approver's answers to the open questions (by question id,
	// or free text read against them — internal/qa), recorded and appended
	// as their own "## Answers" section ahead of the notes.
	Answers     qa.AnswersInput
	Via         string
	RevisionID  string
	ContentHash string
	// Reason: why the approver chose this plan (optional). Kept with the
	// approval and in the audit trail; the implementer never reads it.
	Reason string

	prepared   *qa.Prepared     // the answers, checked before any bookkeeping
	approvalID string           // the approval record the answers go with
	approval   *approvals.Entry // written with the status change (finishApprove)
}

// Approve records the approver's plan approval (awaiting_approval → approved),
// bound to the plan revision he actually saw. The item must link a plan with
// a revision (no silent ungated approvals — R3); the named revision must
// still be the latest, and its snapshot must still match the plan's current
// steps (nothing slipped in after the screenshot). On success the revision
// locks, the approval names it plus its base, and the item moves.
func (s *Service) Approve(ctx context.Context, itemID string, input ApproveInput) (*Item, error) {
	if err := auth.RequireApprover(ctx); err != nil {
		return nil, err
	}
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return nil, err
	}
	item, err := s.store.GetItem(ctx, strings.TrimSpace(itemID))
	if err != nil {
		return nil, err
	}
	if item.PlanID == "" {
		return nil, fmt.Errorf("%w: item has no linked plan — nothing to approve", ErrInvalidInput)
	}
	if s.plans == nil {
		return nil, fmt.Errorf("%w: plan revisions are not configured", ErrInvalidInput)
	}
	if item.Status != StatusAwaitingApproval {
		return nil, fmt.Errorf("%w: only awaiting_approval items can be approved (item is %s)", ErrInvalidInput, statusLabel(item.Status))
	}
	input.Reason = strings.TrimSpace(input.Reason)
	if len(input.Reason) > maxReasonLen {
		return nil, fmt.Errorf("%w: the reason is %d bytes; the limit is %d", ErrInvalidInput, len(input.Reason), maxReasonLen)
	}
	// The answers are checked before anything is locked or recorded: a
	// refused answer leaves the item as it was.
	answers := input.Answers
	answers.Notes = input.Notes
	answers.Revision = input.RevisionID // a candidate's own questions come first
	if input.prepared, err = s.prepareAnswers(ctx, item, qa.ActionApprove, answers, true); err != nil {
		return nil, err
	}
	// The newest round found nothing to do: there is no plan to approve
	// (the plan revision still on record is an earlier round's).
	if newestRoundNothingToDo(item.Content) {
		return nil, fmt.Errorf("%w: the planner found nothing to do this round: reject the item, or request changes to ask for a plan", ErrInvalidInput)
	}
	// A multi-agent plan round: approve names one candidate.
	if input.RevisionID != "" {
		if cand, cerr := s.plans.GetRevision(ctx, input.RevisionID); cerr == nil && cand.PlanID == item.PlanID && cand.GroupID != "" {
			return s.approveCandidate(ctx, item, cand, input)
		}
	}
	rev, err := s.plans.LatestRevision(ctx, item.PlanID)
	if err != nil {
		return nil, fmt.Errorf("%w: item has no plan revision — the planner must snapshot before approval", ErrInvalidInput)
	}
	if rev.GroupID != "" && rev.CandidateState == plans.CandidateOpen {
		return nil, fmt.Errorf("%w: the plan has several candidates — approve names one (revision_id)", ErrInvalidInput)
	}
	if input.RevisionID != "" && input.RevisionID != rev.ID {
		return nil, ErrStaleRevision
	}
	if input.ContentHash != "" && input.ContentHash != rev.ContentHash {
		return nil, ErrStaleRevision
	}
	// The snapshot must still describe the plan as it stands: steps edited
	// after the snapshot make the approval stale (re-show, re-approve).
	verified, err := s.plans.VerifyRevisionCurrent(ctx, item.PlanID)
	if err != nil {
		return nil, err
	}
	// Order matters (review fix 3): every gate's bookkeeping happens BEFORE
	// the status change — lock, then transition with the approval record
	// written in its transaction. A failure at any earlier step leaves the
	// item unapproved rather than approved with nothing bound, and a
	// refused transition leaves no approval record. The residual race (item mutated between the read
	// above and the transition's own tx) is caught by the transition's
	// matrix check.
	if err := s.plans.LockRevision(ctx, rev.ID); err != nil {
		return nil, err
	}
	s.auditItem(ctx, item.ID, "plan.lock_revision", input.Via, rev.ID, "")
	if s.approvals != nil {
		e, err := s.approvals.Prepare(ctx, approvals.RecordInput{
			WorkspaceID: item.WorkspaceID,
			ItemID:      item.ID,
			Gate:        approvals.GatePlan,
			Subject:     rev.ID + "+" + rev.BaseSHA,
			Decision:    approvals.DecisionApproved,
			Via:         input.Via,
			Notes:       input.auditNotes(),
			Reason:      input.Reason,
		})
		if err != nil {
			return nil, fmt.Errorf("recording approval: %w", err)
		}
		input.approvalID, input.approval = e.ID, &e
	}
	_ = verified
	return s.finishApprove(ctx, item, rev, input)
}

// approveCandidate approves one candidate of the plan's current round: the
// plans service materialises it as the plan, locks it and supersedes its
// siblings in one transaction; the approval names the candidate itself.
func (s *Service) approveCandidate(ctx context.Context, item *Item, cand *plans.Revision, input ApproveInput) (*Item, error) {
	if input.ContentHash != "" && input.ContentHash != cand.ContentHash {
		return nil, ErrStaleRevision
	}
	rev, err := s.plans.ApproveCandidate(ctx, item.PlanID, cand.ID)
	if err != nil {
		if errors.Is(err, plans.ErrStaleRevision) {
			return nil, ErrStaleRevision
		}
		return nil, err
	}
	s.auditItem(ctx, item.ID, "plan.lock_revision", input.Via, rev.ID+" (candidate "+rev.Label+")", "")
	if s.approvals != nil {
		e, err := s.approvals.Prepare(ctx, approvals.RecordInput{
			WorkspaceID: item.WorkspaceID,
			ItemID:      item.ID,
			Gate:        approvals.GatePlan,
			Subject:     rev.ID + "+" + rev.BaseSHA,
			Decision:    approvals.DecisionApproved,
			Via:         input.Via,
			Notes:       input.auditNotes(),
			Reason:      input.Reason,
		})
		if err != nil {
			return nil, fmt.Errorf("recording approval: %w", err)
		}
		input.approvalID, input.approval = e.ID, &e
	}
	return s.finishApprove(ctx, item, rev, input)
}

// finishApprove is the shared tail of an approval: queue (or resume) the
// implement run bound to the approved revision, append the notes, move the
// item to approved.
func (s *Service) finishApprove(ctx context.Context, item *Item, rev *plans.Revision, input ApproveInput) (*Item, error) {
	// Queue the implement run bound to the approved revision and its base
	// (review H3) BEFORE the status change; a paused run (an approved
	// amendment) is resumed instead (H4).
	var queuedRun string
	if s.runQueuer != nil {
		if s.hasPausedRun(ctx, item.ID) {
			// The run re-arms under the revision just approved: it paused for
			// this amendment, and what it implements on return is the amended
			// plan (the steps come from the live plan), so its record must
			// name this revision as the one it executes (H3).
			if rErr := s.runQueuer.ResumeItem(ctx, item.ID, rev.ID, rev.BaseSHA); rErr != nil {
				return nil, rErr
			}
		} else {
			id, qErr := s.runQueuer.QueueStage(ctx, item.ID, item.WorkspaceID, "implement", rev.ID, rev.BaseSHA, "")
			if qErr != nil {
				return nil, qErr
			}
			queuedRun = id
		}
	}
	// Approval notes (answers to the planner's questions, overrides) are
	// for the implementer: appended to the item, which its prompt reads,
	// with the status change — every surface, not just the Slack relay.
	appendAnswers, nerr := s.appendNotes(ctx, "## Answers", input.prepared.Markdown)
	if nerr != nil {
		return nil, nerr
	}
	appendApproval, nerr := s.appendNotes(ctx, "## Approval notes", input.Notes)
	if nerr != nil {
		return nil, nerr
	}
	auditNotes := input.auditNotes()
	if input.Reason != "" {
		auditNotes = joinNotes(auditNotes, "Why this plan: "+input.Reason)
	}
	// The approval record is written in the status change's transaction:
	// an approval that does not take effect (a concurrent one won, the item
	// moved on) leaves no record of a decision that never happened.
	var writeApproval func(tx Store, cur *Item) error
	if input.approval != nil {
		e := *input.approval
		writeApproval = func(tx Store, _ *Item) error {
			if err := s.approvals.WriteIn(ctx, tx.EventDB(), e); err != nil {
				return fmt.Errorf("recording approval: %w", err)
			}
			return nil
		}
	}
	item, terr := s.transitionWith(ctx, item.ID, StatusApproved, ActorHuman, "inbox.approve", input.Via, auditNotes, "", chainMutations(writeApproval, appendAnswers, appendApproval))
	if terr != nil && s.runQueuer != nil && queuedRun != "" {
		_ = s.runQueuer.CancelRun(ctx, queuedRun, "approve transition failed")
	}
	if terr != nil {
		return nil, terr
	}
	s.commitAnswers(ctx, item, input.prepared, input.approvalID, input.Via)
	return item, nil
}

// maxReasonLen bounds the reason given for a chosen plan.
const maxReasonLen = 2000

// auditNotes is what the audit trail and the approval record keep: the
// answers, then the notes.
func (in ApproveInput) auditNotes() string {
	answers := ""
	if in.prepared != nil {
		answers = in.prepared.Markdown
	}
	return joinNotes(answers, in.Notes)
}

// prepareAnswers checks an action's answers against the item's open
// questions (internal/qa); every gate goes through it, answers or not, so
// the open questions it passes are recorded as skipped. Without the
// question record (tests, an unwired service) free text is kept as written.
func (s *Service) prepareAnswers(ctx context.Context, item *Item, action string, in qa.AnswersInput, gate bool) (*qa.Prepared, error) {
	if s.questions == nil {
		if len(in.Items) > 0 {
			return nil, fmt.Errorf("%w: answers by question id need the question record", ErrInvalidInput)
		}
		return &qa.Prepared{Markdown: strings.TrimSpace(in.Text)}, nil
	}
	p, err := s.questions.Prepare(ctx, item.ID, item.WorkspaceID, action, in, gate)
	if errors.Is(err, qa.ErrInvalidInput) {
		return nil, fmt.Errorf("%w: %s", ErrInvalidInput, strings.TrimPrefix(err.Error(), qa.ErrInvalidInput.Error()+": "))
	}
	return p, err
}

// Answer records answers without moving the item, while it waits for
// The approver (awaiting approval, blocked or failed): they reach the next run's
// prompt, and a correction (by question id, naming the answer it replaces)
// fixes an answer already given. The "## Answers" section is appended.
func (s *Service) Answer(ctx context.Context, itemID string, answers qa.AnswersInput, via string) (*Item, error) {
	if err := auth.RequireApprover(ctx); err != nil {
		return nil, err
	}
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return nil, err
	}
	item, err := s.store.GetItem(ctx, strings.TrimSpace(itemID))
	if err != nil {
		return nil, err
	}
	switch item.Status {
	case StatusAwaitingApproval, StatusBlocked, StatusFailed:
	default:
		return nil, fmt.Errorf("%w: answers are given while the item waits for you (awaiting approval, blocked or failed); the item is %s", ErrInvalidInput, statusLabel(item.Status))
	}
	if s.questions == nil {
		return nil, fmt.Errorf("%w: the question record is not configured", ErrInvalidInput)
	}
	if answers.Empty() {
		return nil, fmt.Errorf("%w: no answers", ErrInvalidInput)
	}
	prepared, err := s.prepareAnswers(ctx, item, qa.ActionAnswer, answers, false)
	if err != nil {
		return nil, err
	}
	appendAnswers, err := s.appendNotes(ctx, "## Answers", prepared.Markdown)
	if err != nil {
		return nil, err
	}
	if appendAnswers != nil {
		if err := s.store.RunInTx(ctx, func(tx Store) error {
			cur, err := tx.GetItem(ctx, item.ID)
			if err != nil {
				return err
			}
			return appendAnswers(tx, cur)
		}); err != nil {
			return nil, err
		}
	}
	s.publishItem(ctx, item.ID)
	s.auditItem(ctx, item.ID, "inbox.answer", via, prepared.Markdown, "")
	out, err := s.store.GetItem(ctx, item.ID)
	if err != nil {
		return nil, err
	}
	s.commitAnswers(ctx, out, prepared, "", via)
	return out, nil
}

// commitAnswers records the answers once the action succeeded, and puts
// what the free text was matched to on the returned item. A failure to
// record is logged in the audit trail's place (the action stands).
func (s *Service) commitAnswers(ctx context.Context, item *Item, p *qa.Prepared, approvalID, via string) {
	if s.questions == nil || p == nil {
		return
	}
	if err := s.questions.Commit(ctx, p, approvalID, via); err != nil {
		s.auditItem(ctx, item.ID, "question.record_failed", via, err.Error(), "")
	}
	if item != nil {
		item.AnswersMatched = p.Matches
		item.AnswersSkipped = p.Skipped
	}
}

func joinNotes(answers, notes string) string {
	answers, notes = strings.TrimSpace(answers), strings.TrimSpace(notes)
	switch {
	case answers == "":
		return notes
	case notes == "":
		return answers
	}
	return answers + "\n\n" + notes
}

// chainMutations runs the non-nil mutations in order (nil when none).
func chainMutations(ms ...func(tx Store, cur *Item) error) func(tx Store, cur *Item) error {
	var live []func(tx Store, cur *Item) error
	for _, m := range ms {
		if m != nil {
			live = append(live, m)
		}
	}
	if len(live) == 0 {
		return nil
	}
	return func(tx Store, cur *Item) error {
		for _, m := range live {
			if err := m(tx, cur); err != nil {
				return err
			}
		}
		return nil
	}
}

// RequestChanges sends the item back one phase with the approver's notes. The
// target is picked from the current status inside the matrix (review fix 6):
// awaiting_approval → planning, in_review → implementing. The notes are
// passed into the next run's prompt.
func (s *Service) RequestChanges(ctx context.Context, itemID, notes, via string) (*Item, error) {
	return s.RequestChangesOn(ctx, itemID, notes, via, "")
}

// RequestChangesOn is RequestChanges with an optional plan candidate to
// revise: at a multi-agent gate, reviseRevisionID names the candidate the approver
// wants reworked — one planner (that candidate's runner) re-plans from it
// with the notes. Empty re-runs every planner (a new round). Either way the
// open candidates of the current round are superseded first.
func (s *Service) RequestChangesOn(ctx context.Context, itemID, notes, via, reviseRevisionID string) (*Item, error) {
	return s.RequestChangesWith(ctx, itemID, ChangesInput{Notes: notes, Via: via, RevisionID: reviseRevisionID})
}

// ChangesInput is a change request: the notes, the approver's answers to the
// planner's questions (their own "## Answers" section, ahead of the notes),
// and optionally the plan candidate to revise.
type ChangesInput struct {
	Notes      string
	Answers    qa.AnswersInput
	Via        string
	RevisionID string
	// Findings: review findings (by id) the approver wants fixed — from a
	// review or a second opinion, whatever their state. Only at the review
	// gate: they go to the implementer and are checked again afterwards.
	Findings []string
	// FindingNotes: what the approver says about one of those findings (by
	// id; each must be in Findings). It goes with that finding.
	FindingNotes map[string]string
}

// RequestChangesWith is RequestChangesOn with answers.
func (s *Service) RequestChangesWith(ctx context.Context, itemID string, in ChangesInput) (*Item, error) {
	notes, via, reviseRevisionID := in.Notes, in.Via, in.RevisionID
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return nil, err
	}
	item, err := s.store.GetItem(ctx, strings.TrimSpace(itemID))
	if err != nil {
		return nil, err
	}
	// N1: authorize and validate BEFORE queueing (a non-approver key used
	// to mint the run, then fail the transition, leaving it to run).
	if err := auth.RequireApprover(ctx); err != nil {
		return nil, err
	}
	var target Status
	stage := ""
	switch item.Status {
	case StatusAwaitingApproval:
		target, stage = StatusPlanning, "plan"
	case StatusInReview:
		target, stage = StatusImplementing, "implement"
		if s.noLockedPlan(ctx, item) {
			// A reviewed branch nobody planned: the handover is planned
			// first, from the review and these change requests.
			target, stage = StatusPlanning, "plan"
		}
	default:
		return nil, fmt.Errorf("%w: request-changes applies to awaiting_approval or in_review items (item is %s)", ErrInvalidInput, statusLabel(item.Status))
	}
	if len(in.Findings) > 0 {
		if item.Status != StatusInReview {
			return nil, fmt.Errorf("%w: findings are sent back from the review gate (item is %s)", ErrInvalidInput, statusLabel(item.Status))
		}
		if err := s.checkSendBack(ctx, item.ID, in.Findings, in.FindingNotes); err != nil {
			return nil, err
		}
		// The item says in words what was asked; the next run's prompt
		// gets the findings themselves from the record.
		notes = joinNotes(notes, s.sentBackNotes(ctx, item.ID, in.Findings, in.FindingNotes))
	}
	revID, baseSHA := s.approvedRevision(ctx, item)
	answers := in.Answers
	answers.Notes = notes
	answers.Revision = in.RevisionID
	prepared, perr := s.prepareAnswers(ctx, item, qa.ActionRequestChanges, answers, true)
	if perr != nil {
		return nil, perr
	}
	// At a multi-agent plan gate: resolve the candidate to revise (if any),
	// then close the round.
	var seed *plans.Revision
	if stage == "plan" && item.PlanID != "" && s.plans != nil {
		if reviseRevisionID = strings.TrimSpace(reviseRevisionID); reviseRevisionID != "" {
			cand, cerr := s.plans.GetRevision(ctx, reviseRevisionID)
			if cerr != nil || cand.PlanID != item.PlanID || cand.GroupID == "" || cand.CandidateState != plans.CandidateOpen {
				return nil, fmt.Errorf("%w: %s is not an open candidate of this item's plan", ErrInvalidInput, reviseRevisionID)
			}
			seed = cand
		}
		if err := s.plans.SupersedeOpenCandidates(ctx, item.PlanID); err != nil {
			return nil, err
		}
	} else if strings.TrimSpace(reviseRevisionID) != "" {
		return nil, fmt.Errorf("%w: revising a candidate applies to a plan at the approval gate", ErrInvalidInput)
	}
	var queuedRun string
	if s.runQueuer != nil {
		var id string
		var qErr error
		if sq, ok := s.runQueuer.(SeededQueuer); ok && seed != nil {
			id, qErr = sq.QueueSeeded(ctx, item.ID, item.WorkspaceID, stage, seed.ID, candidateRunner(seed.Label))
		} else {
			id, qErr = s.runQueuer.QueueStage(ctx, item.ID, item.WorkspaceID, stage, revID, baseSHA, "")
		}
		if qErr != nil {
			return nil, qErr
		}
		queuedRun = id
	}
	// The notes are why the work goes back: appended where the next run's
	// prompt reads them — "## Review notes" for a re-plan, "## Change
	// requests" for a re-implementation — atomically with the move.
	heading := "## Change requests"
	if item.Status == StatusAwaitingApproval {
		heading = "## Review notes"
	}
	appendAnswers, nerr := s.appendNotes(ctx, "## Answers", prepared.Markdown)
	if nerr != nil {
		return nil, nerr
	}
	appendChanges, nerr := s.appendNotes(ctx, heading, notes)
	if nerr != nil {
		return nil, nerr
	}
	appendRequest := chainMutations(appendAnswers, appendChanges)
	mutate := appendRequest
	if item.Flow == FlowReview && target == StatusPlanning {
		// From here it is a handover: planned, implemented, reviewed.
		mutate = func(tx Store, cur *Item) error {
			if appendRequest != nil {
				if err := appendRequest(tx, cur); err != nil {
					return err
				}
			}
			return tx.SetFlow(ctx, cur.ID, "", s.now().UTC())
		}
	}
	out, err := s.transitionWith(ctx, item.ID, target, ActorHuman, "inbox.request_changes", via, joinNotes(prepared.Markdown, notes), "", mutate)
	if err != nil && s.runQueuer != nil && queuedRun != "" {
		_ = s.runQueuer.CancelRun(ctx, queuedRun, "request-changes transition failed")
	}
	if err == nil {
		s.commitAnswers(ctx, out, prepared, "", via)
		s.sendBack(ctx, out, in.Findings, in.FindingNotes, via)
	}
	return out, err
}

// candidateRunner is the runner in a candidate label ("focus@runner" or
// "runner").
func candidateRunner(label string) string {
	if _, runner, ok := strings.Cut(label, "@"); ok {
		return runner
	}
	return label
}

// approvedRevision returns the locked revision id and base for an item, when
// one exists (retry and change-request runs carry the approved binding).
func (s *Service) approvedRevision(ctx context.Context, item *Item) (string, string) {
	if item.PlanID == "" || s.plans == nil {
		return "", ""
	}
	rev, err := s.plans.LatestRevision(ctx, item.PlanID)
	if err != nil || rev == nil || rev.LockedAt == nil {
		return "", ""
	}
	return rev.ID, rev.BaseSHA
}

// Retry answers a blocked or failed item and returns it to the phase it was
// blocked from: implementing when a revision is locked (an approved plan
// exists), otherwise planning (review fix 5). The answer feeds the next
// run's prompt, like request-changes.
func (s *Service) Retry(ctx context.Context, itemID, answer, via string) (*Item, error) {
	return s.RetryWith(ctx, itemID, qa.AnswersInput{Text: answer}, via)
}

// RetryWith is Retry with answers by question id as well as free text: the
// answer is read against the open questions (internal/qa) and recorded.
func (s *Service) RetryWith(ctx context.Context, itemID string, answers qa.AnswersInput, via string) (*Item, error) {
	return s.RetryOn(ctx, itemID, RetryInput{Answers: answers, Via: via})
}

// RetryInput is a retry: the approver's answers, and optionally review
// findings (by id) to have fixed in the run it starts — a second opinion's,
// say, on an item its review blocked.
type RetryInput struct {
	Answers  qa.AnswersInput
	Via      string
	Findings []string
	// FindingNotes: as ChangesInput.FindingNotes.
	FindingNotes map[string]string
}

// retryStage is what a retry of the item starts: the review of a
// review-only item's branch again, the implementation when the plan's
// newest revision is approved, else the plan.
func (s *Service) retryStage(ctx context.Context, item *Item) (target Status, stage, revID, baseSHA, branch string) {
	target, stage = StatusPlanning, "plan"
	if s.noLockedPlan(ctx, item) {
		// A review-only item blocked by its review run: run it again.
		return StatusImplementing, StageBranchReview, "", "", item.Branch
	}
	if item.PlanID != "" && s.plans != nil {
		if rev, revErr := s.plans.LatestRevision(ctx, item.PlanID); revErr == nil && rev != nil && rev.LockedAt != nil {
			// QA asked instead of testing: the answer goes back to QA on the
			// same branch. Nothing was found wrong with the implementation.
			if branch := s.qaAsked(ctx, item); branch != "" {
				return StatusImplementing, StageQA, rev.ID, rev.BaseSHA, branch
			}
			return StatusImplementing, "implement", rev.ID, rev.BaseSHA, ""
		}
	}
	return target, stage, "", "", ""
}

// StageQA is the QA stage of the run queue.
const StageQA = "qa"

// qaAsked reports the branch of an item whose newest agent stage was a QA
// that stopped with a question ("" otherwise). Only the newest QA round
// counts — the newest run and, for a panel, the members of its group: an
// earlier QA that asked says nothing about a later one that tested. When a
// run of the round found something, that goes back to the implementer,
// whatever another member asked. Second opinions are advisory and left
// aside.
func (s *Service) qaAsked(ctx context.Context, item *Item) string {
	if s.runLister == nil || s.questions == nil {
		return ""
	}
	runs, err := s.runLister.ListRuns(ctx, item.ID) // newest first
	if err != nil {
		return ""
	}
	var round []RunSummary
	for _, r := range runs {
		if r.Stage == "second_opinion" || r.Stage == "watch" || r.Stage == "distil" {
			continue
		}
		if len(round) == 0 {
			if r.Stage != StageQA {
				return ""
			}
			round = append(round, r)
			continue
		}
		if r.Stage != StageQA || r.GroupID == "" || r.GroupID != round[0].GroupID {
			break
		}
		round = append(round, r)
	}
	for _, r := range round {
		if r.Found > 0 {
			return ""
		}
	}
	rec, err := s.questions.Record(ctx, item.ID)
	if err != nil || rec == nil {
		return ""
	}
	for _, r := range round {
		if r.Status != "failed" || r.Branch == "" {
			continue
		}
		for _, set := range rec.Sets {
			if set.RunID == r.ID {
				return r.Branch
			}
		}
	}
	return ""
}

// RetryOn is RetryWith with findings to send back.
func (s *Service) RetryOn(ctx context.Context, itemID string, in RetryInput) (*Item, error) {
	answers, via := in.Answers, in.Via
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return nil, err
	}
	item, err := s.store.GetItem(ctx, strings.TrimSpace(itemID))
	if err != nil {
		return nil, err
	}
	if err := auth.RequireApprover(ctx); err != nil {
		return nil, err
	}
	switch item.Status {
	case StatusBlocked, StatusFailed:
		// admissible
	default:
		return nil, fmt.Errorf("%w: retry applies to blocked or failed items (item is %s)", ErrInvalidInput, statusLabel(item.Status))
	}
	target, stage, revID, baseSHA, branch := s.retryStage(ctx, item)
	// The answer feeds the next run: the planner (and implementer) prompt
	// reads the item CONTENT, so the answer is appended there — the audit
	// trail alone would leave the agent asking the same questions again.
	// The append runs inside the transition's transaction on the re-read
	// item (review M6): a concurrent retry loses the matrix check instead of
	// the answer, and a failed queue/transition leaves no orphaned text for
	// the next retry to duplicate.
	prepared, err := s.prepareAnswers(ctx, item, qa.ActionRetry, answers, true)
	if err != nil {
		return nil, err
	}
	answer := prepared.Markdown
	appendAnswer, err := s.appendNotes(ctx, "## Answers", answer)
	if err != nil {
		return nil, err
	}
	if len(in.Findings) > 0 {
		if stage != "implement" {
			return nil, fmt.Errorf("%w: findings are sent back to an implementation; this retry starts the %s stage", ErrInvalidInput, strings.ReplaceAll(stage, "_", " "))
		}
		if err := s.checkSendBack(ctx, item.ID, in.Findings, in.FindingNotes); err != nil {
			return nil, err
		}
		appendFindings, nerr := s.appendNotes(ctx, "## Change requests", s.sentBackNotes(ctx, item.ID, in.Findings, in.FindingNotes))
		if nerr != nil {
			return nil, nerr
		}
		appendAnswer = chainMutations(appendAnswer, appendFindings)
	}
	var queuedRun string
	if s.runQueuer != nil {
		id, qErr := s.runQueuer.QueueStage(ctx, item.ID, item.WorkspaceID, stage, revID, baseSHA, branch)
		if qErr != nil {
			return nil, qErr
		}
		queuedRun = id
	}
	out, err := s.transitionWith(ctx, item.ID, target, ActorHuman, "inbox.retry", via, answer, "", appendAnswer)
	if err != nil && s.runQueuer != nil && queuedRun != "" {
		_ = s.runQueuer.CancelRun(ctx, queuedRun, "retry transition failed")
	}
	if err == nil {
		s.commitAnswers(ctx, out, prepared, "", via)
		s.sendBack(ctx, out, in.Findings, in.FindingNotes, via)
	}
	return out, err
}

// Reject discards the item from any workflow phase that allows it and
// cancels its active runs.
func (s *Service) Reject(ctx context.Context, itemID, notes, via string) (*Item, error) {
	item, err := s.transition(ctx, itemID, StatusDiscarded, ActorHuman, "inbox.reject", via, notes, "")
	if err != nil {
		return nil, err
	}
	if s.runQueuer != nil {
		_ = s.runQueuer.CancelItem(ctx, item.ID, "item rejected")
	}
	return item, nil
}

// MarkDone completes the reviewed item (in_review → done). headSHA is
// REQUIRED (review fix 4): the review approval names exactly the commit
// The approver looked at, and any later commit would not match it (stale by
// comparison). The executor always knows the head it pushed.
func (s *Service) MarkDone(ctx context.Context, itemID, headSHA, via string) (*Item, error) {
	headSHA = strings.TrimSpace(headSHA)
	if headSHA == "" {
		return nil, fmt.Errorf("%w: head_sha is required — the review approval names the commit being approved", ErrInvalidInput)
	}
	// The sign-off names the commit review and QA tested: the head of the
	// item's newest successful implementation. A head the item never
	// implemented must not be recorded as the approved one — the record is
	// what the item's report and the audit trail later say was signed off.
	if err := s.requireImplementedHead(ctx, strings.TrimSpace(itemID), headSHA); err != nil {
		return nil, err
	}
	// The sign-off's audit entry says what it was given with the commit:
	// the review findings' state, with the ones no review settled by id.
	item, err := s.transition(ctx, itemID, StatusDone, ActorHuman, "inbox.mark_done", via, s.signOffFindings(ctx, strings.TrimSpace(itemID)), "")
	if err != nil {
		return nil, err
	}
	if s.approvals != nil {
		_, _ = s.approvals.Record(ctx, approvals.RecordInput{
			WorkspaceID: item.WorkspaceID,
			ItemID:      item.ID,
			Gate:        approvals.GateReview,
			Subject:     headSHA,
			Decision:    approvals.DecisionApproved,
			Via:         via,
		})
	}
	if s.runQueuer != nil {
		_ = s.runQueuer.CancelItem(ctx, item.ID, "item done")
	}
	return item, nil
}

// requireImplementedHead refuses a sign-off whose head is not the commit the
// item's implementation produced — the one review and QA test (the rule
// SecondOpinionHead and the item state read: the newest successful
// implement run, or on a review-only item its branch_review). With a run
// lister wired (the server always wires one) a sign-off that names any
// other head, or an item with no implemented head at all, is refused: an
// in_review item always has one. Without a lister (a service built without
// the run queue) nothing can be compared and the head is taken as given,
// as before.
func (s *Service) requireImplementedHead(ctx context.Context, itemID, headSHA string) error {
	if s.runLister == nil {
		return nil
	}
	item, err := s.store.GetItem(ctx, itemID)
	if err != nil {
		return err
	}
	runs, err := s.runLister.ListRuns(ctx, item.ID) // newest first
	if err != nil {
		return err
	}
	head := ""
	for _, r := range runs {
		if (r.Stage == "implement" || r.Stage == StageBranchReview) && r.Status == "succeeded" && r.HeadSHA != "" {
			head = r.HeadSHA
			break
		}
	}
	if head == "" {
		return fmt.Errorf("%w: the item has no implemented head to sign off — nothing review and QA tested", ErrInvalidInput)
	}
	if head != headSHA {
		return fmt.Errorf("%w: head_sha %s is not the commit review and QA tested (%s) — sign off the implemented head", ErrInvalidInput, shortSHA(headSHA), shortSHA(head))
	}
	return nil
}

// Approvals lists the item's recorded decisions, newest-first, scoped to the
// caller like the timeline.
func (s *Service) Approvals(ctx context.Context, itemID string) ([]approvals.Entry, error) {
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return nil, err
	}
	if s.approvals == nil {
		return nil, fmt.Errorf("%w: approvals are not configured", ErrInvalidInput)
	}
	entries, err := s.approvals.List(ctx, strings.TrimSpace(itemID))
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []approvals.Entry{}
	}
	return entries, nil
}

// --- system transitions (the executor's path; scope-checked, not approver-gated) ---

// LinkPlan attaches a plan to a workflow item without moving it to
// converted (the manual path's Convert stays untouched): the planner's plan
// becomes the item's plan while the item runs the workflow. The plan must
// live in the item's workspace.
func (s *Service) LinkPlan(ctx context.Context, itemID, planID string) (*Item, error) {
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return nil, err
	}
	itemID = strings.TrimSpace(itemID)
	planID = strings.TrimSpace(planID)
	if planID == "" {
		return nil, fmt.Errorf("%w: plan_id is required", ErrInvalidInput)
	}
	err := s.store.RunInTx(ctx, func(tx Store) error {
		item, err := tx.GetItem(ctx, itemID)
		if err != nil {
			return err
		}
		if !IsWorkflowStatus(item.Status) {
			return fmt.Errorf("%w: only workflow items can link a plan mid-flight (item is %s)", ErrInvalidInput, statusLabel(item.Status))
		}
		if item.PlanID != "" {
			return fmt.Errorf("%w (plan %s)", ErrAlreadyConverted, item.PlanID)
		}
		if item.WorkspaceID == "" {
			return fmt.Errorf("%w: file the item into a workspace first", ErrInvalidInput)
		}
		planWS, err := tx.PlanWorkspace(ctx, planID)
		if err != nil {
			return err
		}
		if err := auth.RequireWorkspaceQuiet(ctx, planWS); err != nil {
			return fmt.Errorf("%w: plan %s", ErrNotFound, planID)
		}
		if planWS != item.WorkspaceID {
			return fmt.Errorf("%w: plan %s belongs to a different workspace than the item", ErrInvalidInput, planID)
		}
		return tx.SetItemPlan(ctx, itemID, planID, s.now().UTC())
	})
	if err != nil {
		return nil, err
	}
	s.publishItem(ctx, itemID)
	s.auditItem(ctx, itemID, "inbox.link_plan", "", "plan "+planID, "")
	return s.store.GetItem(ctx, itemID)
}

// SystemTransition moves an item along the machine phases as a side effect
// of a run: queued → planning, planning → awaiting_approval, approved →
// implementing, implementing → in_review / awaiting_approval (amendment) /
// blocked / failed. agentID names the acting agent for the audit record.
func (s *Service) SystemTransition(ctx context.Context, itemID string, to Status, reason, agentID, via string) (*Item, error) {
	return s.transition(ctx, itemID, to, ActorSystem, "inbox.transition", via, reason, agentID)
}

// AmendPlan is the amendment path (review fix 2): pause the run
// (implementing → awaiting_approval), then snapshot the amended plan over
// the locked revision. Doing both here makes the item's return to the gate
// inseparable from unlocking the plan content.
func (s *Service) AmendPlan(ctx context.Context, itemID, baseSHA string) (*Item, error) {
	item, err := s.transition(ctx, itemID, StatusAwaitingApproval, ActorSystem, "inbox.transition", "worker", "amendment", "")
	if err != nil {
		return nil, err
	}
	if item.PlanID != "" && s.plans != nil {
		if _, err := s.plans.AmendRevision(ctx, item.PlanID, baseSHA); err != nil {
			return nil, err
		}
	}
	return item, nil
}

// RequireAmendable is the plans service's amendment guard: the linked item
// must be back at the gate (awaiting_approval) — only AmendPlan's
// system transition puts it there.
func (s *Service) RequireAmendable(planID string) error {
	items, err := s.store.ItemsByPlan(context.Background(), planID)
	if err != nil {
		return err
	}
	for i := range items {
		// implementing: an in-flight amendment (the worker's call);
		// awaiting_approval: a re-amendment at the gate.
		if items[i].Status == StatusImplementing || items[i].Status == StatusAwaitingApproval {
			return nil
		}
	}
	if len(items) == 0 {
		return fmt.Errorf("%w; it has no linked inbox item to amend through", plans.ErrRevisionLocked)
	}
	return fmt.Errorf("%w; amendments go through an item that is implementing or awaiting approval, and its item is %s", plans.ErrRevisionLocked, statusLabel(items[0].Status))
}

// RequirePlannable is the plans service's replan guard: the linked item
// must be in its planning phase (nothing approved yet).
func (s *Service) RequirePlannable(planID string) error {
	items, err := s.store.ItemsByPlan(context.Background(), planID)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return fmt.Errorf("%w: no inbox item is linked to it (POST /api/inbox/{id}/link-plan first)", plans.ErrNotPlannable)
	}
	for i := range items {
		if items[i].Status == StatusPlanning {
			return nil
		}
	}
	return fmt.Errorf("%w: its item is %s, not planning", plans.ErrNotPlannable, statusLabel(items[0].Status))
}

// PlanHasWorkflowItem is the plans service's deletion guard: refuse deleting
// a plan whose linked item still runs the workflow (its locked revisions
// are what approvals point at).
func (s *Service) PlanHasWorkflowItem(planID string) error {
	items, err := s.store.ItemsByPlan(context.Background(), planID)
	if err != nil {
		return err
	}
	for i := range items {
		if IsWorkflowStatus(items[i].Status) {
			return fmt.Errorf("%w: plan has an item in the agent workflow (%s) — finish or reject the item first", ErrInvalidInput, statusLabel(items[i].Status))
		}
	}
	return nil
}

// Timeline is the item's workflow history: the audit log filtered to this
// entity (docs/design/agent-pipeline.md §1), scoped to the caller.
func (s *Service) Timeline(ctx context.Context, itemID string) ([]audit.Entry, error) {
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return nil, err
	}
	if s.auditSink == nil {
		return nil, fmt.Errorf("%w: audit log is not configured", ErrInvalidInput)
	}
	entries, err := s.auditSink.Timeline(ctx, auditEntityItem, strings.TrimSpace(itemID))
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []audit.Entry{}
	}
	return entries, nil
}

// hasPausedRun reports whether the item has a run parked by an amendment —
// approving the amendment re-arms that run instead of queueing a new one.
// A paused second opinion (advisory, parked by a quota limit) doesn't count:
// it would swallow the implement run the approval must queue.
func (s *Service) hasPausedRun(ctx context.Context, itemID string) bool {
	if s.runLister == nil {
		return false
	}
	runs, err := s.runLister.ListRuns(ctx, itemID)
	if err != nil {
		return false
	}
	for _, r := range runs {
		if r.Status == "paused" && r.Stage != "second_opinion" && r.Stage != "watch" && r.Stage != "distil" {
			return true
		}
	}
	return false
}
