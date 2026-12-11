package inbox

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/martinsuchenak/skopos/internal/approvals"
	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/captures"
	"github.com/martinsuchenak/skopos/internal/events"
	"github.com/martinsuchenak/skopos/internal/ids"
	"github.com/martinsuchenak/skopos/internal/integrations"
	"github.com/martinsuchenak/skopos/internal/qa"
)

type Service struct {
	store     Store
	now       func() time.Time
	publisher events.Publisher
	auditSink AuditRecorder
	plans     PlanRevisions
	approvals ApprovalLog
	runQueuer RunQueuer
	// secondOpinionDefault resolves a workspace's default second-opinion
	// runner (pipeline settings); nil = a runner must always be named.
	secondOpinionDefault func(ctx context.Context, workspaceID string) string
	// runnerPolicy answers whether the workspace's policy allows a runner
	// for a stage (second_opinion.go); nil = no policy is consulted.
	runnerPolicy RunnerPolicy
	runLister    RunLister
	itemNotifier ItemNotifier
	// templates resolves the template an item is started from (nil = no
	// templates on this server).
	templates TemplateSource
	events    *integrations.Emitter
	questions QuestionLog
	findings  FindingLog
}

func NewService(store Store) *Service {
	return &Service{store: store, now: time.Now}
}

// SetPublisher installs the event bus; mutations publish with their item's
// authoritative workspace. Nil (the default) disables publishing.
func (s *Service) SetPublisher(p events.Publisher) { s.publisher = p }

// SetAuditRecorder installs the audit sink (internal/audit.Service). Workflow
// transitions are audit-logged through it; the manual path adopts it with the
// remaining services in plan 01a0bf7c. Nil disables workflow auditing.
func (s *Service) SetAuditRecorder(a AuditRecorder) { s.auditSink = a }

// SetPlanRevisions installs plan-revision access: Approve locks the item's
// current revision (docs/design/agent-pipeline.md §4). Nil skips locking
// (items without revisions approve without a gate subject).
func (s *Service) SetPlanRevisions(p PlanRevisions) { s.plans = p }

// SetQuestionLog installs the question-and-answer record (internal/qa).
func (s *Service) SetQuestionLog(q QuestionLog) { s.questions = q }

// SetApprovalLog installs the approvals sink (internal/approvals.Service).
func (s *Service) SetApprovalLog(a ApprovalLog) { s.approvals = a }

// SetRunQueuer installs the run-queue hook (internal/runs.Service): queueing
// an item queues its plan run; approve queues the implement run; request
// changes and retry queue their stage; reject and mark-done cancel active
// runs. Nil keeps pure 1a behavior.
func (s *Service) SetRunQueuer(r RunQueuer) { s.runQueuer = r }

// RunLister reads an item's runs (the amendment-paused check).
type RunLister interface {
	ListRuns(ctx context.Context, itemID string) ([]RunSummary, error)
}

// RunSummary is the inbox-facing slice of a run.
type RunSummary struct {
	ID      string `json:"id"`
	Stage   string `json:"stage"`
	Status  string `json:"status"`
	Runner  string `json:"runner,omitempty"`
	Branch  string `json:"branch,omitempty"`
	HeadSHA string `json:"head_sha,omitempty"`
	// GroupID: the multi-agent round the run was a member of ("" = alone).
	GroupID string `json:"group_id,omitempty"`
	// Found: findings the run reported plus earlier ones it found still
	// open.
	Found int `json:"found,omitempty"`
}

func (s *Service) SetRunLister(l RunLister) { s.runLister = l }

// ItemNotifier receives item status changes (the Slack relay implements
// it; nil = notifications disabled). from is the previous status.
type ItemNotifier interface {
	NotifyItem(ctx context.Context, itemID string, from, to Status)
}

// SetItemNotifier wires the outbound notification hook.
func (s *Service) SetItemNotifier(n ItemNotifier) { s.itemNotifier = n }

// SetEventEmitter records item events for other systems in the
// transaction of each change (internal/integrations; nil = none).
func (s *Service) SetEventEmitter(e *integrations.Emitter) { s.events = e }

// Actor kinds on item.status_changed.
const (
	actorPerson = "person"
	actorSystem = "system"
	actorAgent  = "agent"
)

// emitStatus records a status change, and what it means to someone
// following the item: a gate that waits for a person (item.needs_you, and
// plan.ready at the plan gate) or the item's end (item.closed).
func (s *Service) emitStatus(ctx context.Context, tx Store, item *Item, to Status, actorKind, reason string) error {
	if s.events == nil || item.Status == to {
		return nil
	}
	data := map[string]any{"status": string(to), "previous_status": string(item.Status), "actor_kind": actorKind}
	if reason != "" {
		data["reason"] = reason
	}
	evs := []integrations.Event{{Type: integrations.TypeItemStatusChanged, ItemID: item.ID, Data: data}}
	gate := ""
	switch to {
	case StatusAwaitingApproval:
		// A gate the server approves at once waits for nobody: no
		// plan.ready and no needs_you (gateEvents sends them if the
		// approval fails).
		if quietGate(ctx) {
			break
		}
		gate = "plan_approval"
		evs = append(evs, integrations.Event{Type: integrations.TypePlanReady, ItemID: item.ID, Data: map[string]any{"plan_id": item.PlanID}})
	case StatusInReview:
		gate = "sign_off"
	case StatusBlocked:
		gate = "blocked"
	case StatusFailed:
		gate = "failed"
	case StatusDone, StatusDiscarded:
		closed := map[string]any{"outcome": string(to)}
		if why := NothingToDoReason(ctx); why != "" && to == StatusDone {
			closed["outcome"], closed["reason"] = "nothing_to_do", why
		}
		evs = append(evs, integrations.Event{Type: integrations.TypeItemClosed, ItemID: item.ID, Data: closed})
	}
	if gate != "" {
		nd := map[string]any{"gate": gate}
		if reason != "" && (gate == "blocked" || gate == "failed") {
			nd["reason"] = reason
		}
		evs = append(evs, integrations.Event{Type: integrations.TypeItemNeedsYou, ItemID: item.ID, Data: nd})
	}
	return s.events.Emit(ctx, tx.EventDB(), evs...)
}

// SetSlackThread records the item's Slack thread root (relay bookkeeping).
func (s *Service) SetSlackThread(ctx context.Context, itemID, ts string) error {
	return s.store.SetSlackThread(ctx, strings.TrimSpace(itemID), ts)
}

// ItemForSlackThread resolves an item by its Slack thread root.
func (s *Service) ItemForSlackThread(ctx context.Context, ts string) (*Item, error) {
	return s.store.ItemForSlackThread(ctx, strings.TrimSpace(ts))
}

// publishItem emits the mutation event for an item once the store write
// succeeded; failures are silent (events are advisory).
func (s *Service) publishItem(ctx context.Context, itemID string) {
	if s.publisher == nil {
		return
	}
	ws, err := s.store.ItemWorkspace(ctx, itemID)
	if err != nil {
		return
	}
	s.publisher.Publish(events.Event{Type: events.TypeInbox, Workspace: ws})
}

// personFor is the person an item is made for: a delegate key's person on
// whose behalf it acts, else the key's person (root's owner); "" for a key
// that names none. Their confirmed preferences reach the item's runs.
func personFor(p *auth.Principal) string {
	// The server's own callers (the Slack relay, schedules) act as root
	// under a KeyID of their own: no person's preferences follow them.
	if p != nil && p.Root && p.KeyID != "" {
		return ""
	}
	if p != nil && p.OnBehalfOf != "" {
		return p.OnBehalfOf
	}
	person, err := captures.PersonOf(p)
	if err != nil {
		return ""
	}
	return person
}

func (s *Service) CreateItem(ctx context.Context, input CreateInput) (*Item, error) {
	input.AuthorAgentID = strings.TrimSpace(input.AuthorAgentID)
	input.WorkspaceID = strings.TrimSpace(input.WorkspaceID)
	if input.WorkspaceID != "" {
		if err := auth.RequireWorkspace(ctx, input.WorkspaceID); err != nil {
			return nil, err
		}
	}
	tmpl, err := s.applyTemplate(ctx, &input)
	if err != nil {
		return nil, err
	}
	input.Title = strings.TrimSpace(input.Title)
	if input.Title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrInvalidInput)
	}
	if input.AuthorAgentID == "" {
		return nil, fmt.Errorf("%w: author_agent_id is required", ErrInvalidInput)
	}
	if input.WorkspaceID == "" {
		// Unfiled capture (docs/design/inbox.md, decision 13): rough ideas
		// precede the where-does-this-belong decision. Root-only — an
		// unfiled item is invisible to scoped keys, so a scoped key's own
		// capture would disappear on it.
		if !auth.PrincipalFromContext(ctx).IsRoot() {
			return nil, fmt.Errorf("%w: workspace_id is required for scoped keys (root may capture unfiled items)", ErrInvalidInput)
		}
	} else if err := auth.RequireWorkspace(ctx, input.WorkspaceID); err != nil {
		return nil, err
	}
	priority, err := resolvePriority(&input.Priority, nil)
	if err != nil {
		return nil, err
	}
	agents, err := NormalizeAgents(input.Agents)
	if err != nil {
		return nil, err
	}
	branch, err := NormalizeBranch(input.Branch)
	if err != nil {
		return nil, err
	}
	ref, err := NormalizeRef(input.Ref)
	if err != nil {
		return nil, err
	}
	externalURL, err := NormalizeExternalURL(input.ExternalURL)
	if err != nil {
		return nil, err
	}
	needs, err := NormalizeNeeds(input.Needs)
	if err != nil {
		return nil, err
	}
	// Approving a plan automatically hands over the approver's gate.
	autoBy := ""
	if input.AutoApprovePlan != nil && *input.AutoApprovePlan {
		if err := auth.RequireApprover(ctx); err != nil {
			return nil, fmt.Errorf("%w: approving the plan automatically", err)
		}
		autoBy, _ = auth.Actor(ctx)
	}
	start := strings.ToLower(strings.TrimSpace(input.Start))
	switch start {
	case "":
	case StartQueue, StartReview:
		// Refused before the item exists: a key that may not start it
		// would otherwise leave an item it didn't ask for.
		if err := auth.RequireApprover(ctx); err != nil {
			return nil, err
		}
		if input.WorkspaceID == "" {
			return nil, fmt.Errorf("%w: start needs workspace_id", ErrInvalidInput)
		}
		if start == StartReview && branch == "" && ref == "" {
			return nil, fmt.Errorf("%w: start review needs a branch or ref", ErrInvalidInput)
		}
	default:
		return nil, fmt.Errorf("%w: start must be queue or review, not %q", ErrInvalidInput, input.Start)
	}
	now := s.now().UTC()
	item := Item{
		ID:            ids.New(),
		WorkspaceID:   input.WorkspaceID,
		Title:         input.Title,
		Content:       strings.TrimSpace(input.Content),
		Tags:          NormalizeTags(input.Tags),
		Status:        StatusOpen,
		Priority:      priority,
		AuthorAgentID: input.AuthorAgentID,
		Person:        personFor(auth.PrincipalFromContext(ctx)),
		Agents:        agents,
		Branch:        branch,
		Ref:           ref,
		ExternalURL:   externalURL,
		Needs:         needs,
		AutoApproveBy: autoBy,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if tmpl != nil {
		item.Template, item.TemplateRev = tmpl.Name, tmpl.Rev
	}
	item.AutoApprovePlan = autoBy != ""
	err = s.store.RunInTx(ctx, func(tx Store) error {
		if err := tx.CreateItem(ctx, item); err != nil {
			return err
		}
		if s.events == nil {
			return nil
		}
		return s.events.Emit(ctx, tx.EventDB(), integrations.Event{Type: integrations.TypeItemCreated, ItemID: item.ID,
			WorkspaceID: item.WorkspaceID, Data: map[string]any{"title": item.Title}})
	})
	if err != nil {
		return nil, err
	}
	if s.publisher != nil {
		s.publisher.Publish(events.Event{Type: events.TypeInbox, Workspace: item.WorkspaceID})
	}
	if start == "" {
		return &item, nil
	}
	// Created, then started: a failed start leaves the item open and says
	// why, so the caller knows it exists (POST /queue or /review retries).
	startFn := s.Queue
	if start == StartReview {
		startFn = s.ReviewBranch
	}
	started, err := startFn(ctx, item.ID, input.Via)
	if err != nil {
		item.StartError = err.Error()
		return &item, nil
	}
	return started, nil
}

// requireItemScopeQuiet authorizes a by-id operation: foreign items return the
// same not-found error as nonexistent ones — no existence or ownership oracle.
func (s *Service) requireItemScopeQuiet(ctx context.Context, itemID string) error {
	if strings.TrimSpace(itemID) == "" {
		return fmt.Errorf("%w: item_id is required", ErrInvalidInput)
	}
	ws, err := s.store.ItemWorkspace(ctx, itemID)
	if err != nil {
		return err
	}
	if err := auth.RequireWorkspaceQuiet(ctx, ws); err != nil {
		return fmt.Errorf("%w: item %s", ErrNotFound, itemID)
	}
	// A distil's item reads as not found to anyone but its person (and
	// root and internal callers): it is about their captures.
	kind, person, err := s.store.ItemOwner(ctx, strings.TrimSpace(itemID))
	if err != nil {
		return err
	}
	if kind == KindDistil && !auth.PrincipalFromContext(ctx).SeesPersonal(person) {
		return fmt.Errorf("%w: item %s", ErrNotFound, itemID)
	}
	return nil
}

func (s *Service) GetItem(ctx context.Context, id string) (*Item, error) {
	if err := s.requireItemScopeQuiet(ctx, id); err != nil {
		return nil, err
	}
	item, err := s.store.GetItem(ctx, strings.TrimSpace(id))
	if err != nil {
		return nil, err
	}
	item.ContentHTML = RenderMarkdown(item.Content)
	return item, nil
}

// ReadItem is GetItem without the HTML rendering, for readers that use the
// raw content (the state endpoint).
func (s *Service) ReadItem(ctx context.Context, id string) (*Item, error) {
	if err := s.requireItemScopeQuiet(ctx, id); err != nil {
		return nil, err
	}
	return s.store.GetItem(ctx, strings.TrimSpace(id))
}

// ResolveByPriority turns a workspace + priority pair into the item it names —
// the by-number reference for agents ("claim item #2 in <workspace>"). The
// number addresses open/in_progress items (the renumbered set); a miss returns
// not-found with a pointer to inbox_list, since numbers shift on every reorder.
// The workspace is an explicit target: out-of-scope keeps the actionable 403
// flavor, unlike by-id lookups' uniform 404.
func (s *Service) ResolveByPriority(ctx context.Context, workspaceID string, priority int) (*Item, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return nil, fmt.Errorf("%w: workspace_id is required when addressing an item by priority", ErrInvalidInput)
	}
	if priority < 1 || priority > maxPriority {
		return nil, fmt.Errorf("%w: priority must be between 1 and %d", ErrInvalidInput, maxPriority)
	}
	if err := auth.RequireWorkspace(ctx, workspaceID); err != nil {
		return nil, err
	}
	items, err := s.store.ItemsByPriority(ctx, workspaceID, priority)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("%w: no open or in-progress item with priority %d in this workspace — run inbox_list for current numbers (unprioritized items have no number)", ErrNotFound, priority)
	}
	if len(items) > 1 {
		return nil, fmt.Errorf("%w: %d items share priority %d — address them by item_id", ErrInvalidInput, len(items), priority)
	}
	return &items[0], nil
}

// ListItems returns rows for the dashboard and agents: an excerpt instead of
// the full content (detail is a GetItem away), plus the linked plan summary.
func (s *Service) ListItems(ctx context.Context, workspaceID, status, tag, query string) ([]Item, error) {
	return s.ListItemsFilter(ctx, ListFilter{WorkspaceID: workspaceID, Status: status, Tag: tag, Query: query})
}

// ListItemsFilter is ListItems with every filter: Ref finds the items of
// one external job (an integration's lookup), in any status.
func (s *Service) ListItemsFilter(ctx context.Context, f ListFilter) ([]Item, error) {
	f.WorkspaceID = strings.TrimSpace(f.WorkspaceID)
	f.Status = strings.TrimSpace(f.Status)
	if f.Status != "" && !ValidStatus(Status(f.Status)) {
		return nil, fmt.Errorf("%w: invalid status %q. Use: open, in_progress, converted, done, discarded, a workflow phase, workflow, or needs_you", ErrInvalidInput, f.Status)
	}
	f.Tag = strings.ToLower(strings.TrimSpace(f.Tag))
	f.Query = strings.TrimSpace(f.Query)
	f.Ref = strings.TrimSpace(f.Ref)
	f.needs, f.needsAny = nil, false
	switch f.Needs = strings.TrimSpace(f.Needs); f.Needs {
	case "":
	case NeedsAny:
		f.needsAny = true
	default:
		list, err := NormalizeNeeds(strings.Split(f.Needs, ","))
		if err != nil {
			return nil, fmt.Errorf("%w (or %s for every item that needs a label)", err, NeedsAny)
		}
		f.needs = list
	}
	if f.WorkspaceID != "" {
		if err := auth.RequireWorkspace(ctx, f.WorkspaceID); err != nil {
			return nil, err
		}
	}
	items, err := s.listAcrossScope(ctx, f)
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].Excerpt = Excerpt(items[i].Content)
		items[i].Content = ""
	}
	return items, nil
}

// listAcrossScope reads across the caller's scope: an explicit workspace uses
// one query; a scoped key with no filter enumerates its workspaces so the
// unscoped read returns exactly the key's slice, never other tenants' data.
func (s *Service) listAcrossScope(ctx context.Context, f ListFilter) ([]Item, error) {
	if f.WorkspaceID != "" || !auth.ScopedContext(ctx) {
		return s.store.ListFiltered(ctx, f)
	}
	var merged []Item
	seen := map[string]bool{}
	for _, ws := range auth.PrincipalFromContext(ctx).WorkspaceList() {
		f.WorkspaceID = ws
		items, err := s.store.ListFiltered(ctx, f)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			if !seen[it.ID] {
				seen[it.ID] = true
				merged = append(merged, it)
			}
		}
	}
	return merged, nil
}

// UpdateItem enriches an item (title/content/tags/priority) and files (or
// re-files) it when WorkspaceID is set. Open, in-progress and workflow items
// are editable; converted/done/discarded are frozen, mirroring the plan
// freeze semantics. Workflow items carry extra rules (review M7):
//   - they cannot move workspace — their runs, plan and branch live there;
//   - once the plan gate has passed (approved and beyond, or any item with a
//     recorded plan approval), title changes and content REWRITES require
//     the approver permission — the implementer prompt reads them, so an
//     agent key must not rewrite what the approver approved. Pure appends (the
//     existing content kept as a prefix) stay open: the worker records
//     review verdicts, amendment reasons and re-plan enrichment that way
//     with its executor key, and there is no executor role to tell it apart;
//   - every effective edit is audit-logged ("inbox.edit").
func (s *Service) UpdateItem(ctx context.Context, itemID string, input UpdateInput) error {
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return err
	}
	itemID = strings.TrimSpace(itemID)
	if input.Title != "" {
		input.Title = strings.TrimSpace(input.Title)
	}
	input.WorkspaceID = strings.TrimSpace(input.WorkspaceID)
	if input.Agents != nil {
		agents, err := NormalizeAgents(*input.Agents)
		if err != nil {
			return err
		}
		input.Agents = &agents
	}
	if input.Branch != nil {
		branch, err := NormalizeBranch(*input.Branch)
		if err != nil {
			return err
		}
		input.Branch = &branch
	}
	if input.Ref != nil {
		ref, err := NormalizeRef(*input.Ref)
		if err != nil {
			return err
		}
		input.Ref = &ref
	}
	if input.ExternalURL != nil {
		externalURL, err := NormalizeExternalURL(*input.ExternalURL)
		if err != nil {
			return err
		}
		input.ExternalURL = &externalURL
	}
	if input.Needs != nil {
		needs, err := NormalizeNeeds(*input.Needs)
		if err != nil {
			return err
		}
		input.Needs = &needs
	}
	// Filing names an explicit target workspace: an out-of-scope target is
	// the actionable 403 flavor (the item itself was already scope-checked).
	if input.WorkspaceID != "" {
		if err := auth.RequireWorkspace(ctx, input.WorkspaceID); err != nil {
			return err
		}
	}
	// The approval log is append-only, so reading it before the transaction
	// cannot miss a gate the fresh status inside it would not also show.
	approverErr := auth.RequireApprover(ctx)
	everApproved := approverErr != nil && s.planApproved(ctx, itemID)
	var item *Item
	var changed []string
	appended := "" // what an append-only content edit added
	autoEdit := false
	err := s.store.RunInTx(ctx, func(tx Store) error {
		var err error
		item, err = tx.GetItem(ctx, itemID)
		if err != nil {
			return err
		}
		if !editable(item.Status) {
			return fmt.Errorf("%w: item is %s; only open, in-progress and workflow items can be edited", ErrFrozen, statusLabel(item.Status))
		}
		title, content, tags, workspace := item.Title, item.Content, item.Tags, item.WorkspaceID
		if input.Title != "" {
			title = input.Title
		}
		// Re-sending the current content (a form saving only its tags) is
		// not a content edit, whatever its surrounding whitespace.
		if input.Content != "" && strings.TrimSpace(input.Content) != strings.TrimSpace(item.Content) {
			content = strings.TrimSpace(input.Content)
		}
		if input.Tags != nil {
			tags = NormalizeTags(*input.Tags)
		}
		if input.WorkspaceID != "" {
			workspace = input.WorkspaceID
		}
		priority, err := resolvePriority(input.Priority, item.Priority)
		if err != nil {
			return err
		}
		changed = changedFields(item, title, content, workspace, tags, priority)
		agentsChanged := input.Agents != nil && *input.Agents != item.Agents
		if agentsChanged {
			changed = append(changed, "agents")
		}
		branch, ref := item.Branch, item.Ref
		if input.Branch != nil {
			branch = *input.Branch
		}
		if input.Ref != nil {
			ref = *input.Ref
		}
		branchChanged := branch != item.Branch || ref != item.Ref
		if branch != item.Branch {
			changed = append(changed, "branch")
		}
		if ref != item.Ref {
			changed = append(changed, "ref")
		}
		needsChanged := input.Needs != nil && !slices.Equal(*input.Needs, item.Needs)
		if needsChanged {
			changed = append(changed, "needs")
		}
		// The automatic plan approval hands over the approver's gate: an
		// approver's call on every item, in the workflow or not.
		autoChanged := input.AutoApprovePlan != nil && *input.AutoApprovePlan != item.AutoApprovePlan
		if autoChanged {
			autoEdit = true
			if approverErr != nil {
				return fmt.Errorf("%w: approving the plan automatically", approverErr)
			}
			by := ""
			if *input.AutoApprovePlan {
				by, _ = auth.Actor(ctx)
				changed = append(changed, "auto_approve_plan (on)")
			} else {
				changed = append(changed, "auto_approve_plan (off)")
			}
			if err := tx.SetAutoApprove(ctx, itemID, by, s.now().UTC()); err != nil {
				return err
			}
		}
		if IsWorkflowStatus(item.Status) {
			if workspace != item.WorkspaceID {
				return fmt.Errorf("%w: item is in the agent workflow (%s) — its runs, plan and branch live in %s; it cannot move workspace", ErrInvalidInput, statusLabel(item.Status), item.WorkspaceID)
			}
			rewrite := title != item.Title || (content != item.Content && !appendsTo(content, item.Content))
			if rewrite && approverErr != nil && (postApproval(item.Status) || everApproved) {
				return fmt.Errorf("%w: the plan for this item is approved — editing its title or content changes what the implementer reads", approverErr)
			}
			// One agent vs a panel decides how many reviewers check the
			// work — a human call, never an agent key's.
			if agentsChanged && approverErr != nil {
				return fmt.Errorf("%w: switching an agent-workflow item between one agent and a panel", approverErr)
			}
			// Which branch the agents work on (and push to) is a human
			// call too.
			if branchChanged && approverErr != nil {
				return fmt.Errorf("%w: changing an agent-workflow item's branch or reference", approverErr)
			}
			// Which workers may take the item's runs — where its code
			// runs and whose data it is tested on — is a human call too.
			if needsChanged && approverErr != nil {
				return fmt.Errorf("%w: changing the labels an agent-workflow item needs of its worker", approverErr)
			}
		}
		if content != item.Content && appendsTo(content, item.Content) {
			appended = content[len(strings.TrimSpace(item.Content)):]
		}
		if branchChanged {
			if err := tx.SetBranchRef(ctx, itemID, branch, ref, s.now().UTC()); err != nil {
				return err
			}
		}
		if agentsChanged {
			if err := tx.SetAgents(ctx, itemID, *input.Agents, s.now().UTC()); err != nil {
				return err
			}
		}
		if needsChanged {
			if err := tx.SetNeeds(ctx, itemID, *input.Needs, s.now().UTC()); err != nil {
				return err
			}
		}
		if input.ExternalURL != nil && *input.ExternalURL != item.ExternalURL {
			changed = append(changed, "external_url")
			if err := tx.SetExternalURL(ctx, itemID, *input.ExternalURL, s.now().UTC()); err != nil {
				return err
			}
		}
		return tx.UpdateItem(ctx, itemID, workspace, title, content, tagsJSON(tags), priority, s.now().UTC())
	})
	if err != nil {
		return err
	}
	s.publishItem(ctx, itemID)
	// A change of the automatic plan approval is audited on any item: it
	// is who handed over the gate.
	if (IsWorkflowStatus(item.Status) || autoEdit) && len(changed) > 0 {
		s.auditItem(ctx, itemID, "inbox.edit", input.Via, "edited "+strings.Join(changed, ", "), "")
	}
	// An older worker appends its questions by editing the item instead of
	// posting them to its run: record them from the edit.
	if s.questions != nil && strings.Contains(appended, "## Questions — ") {
		if err := s.questions.ImportAppended(ctx, itemID, item.WorkspaceID, appended); err != nil {
			s.auditItem(ctx, itemID, "question.record_failed", input.Via, err.Error(), "")
		}
	}
	return nil
}

// ImportQuestions records the questions and answers of items written before
// the record existed, once per item: an item with rows is skipped. Internal
// caller (startup).
func (s *Service) ImportQuestions(ctx context.Context) (int, error) {
	if s.questions == nil {
		return 0, nil
	}
	var items []Item
	seen := map[string]bool{}
	for _, q := range []string{"## Questions — ", "## Answers"} {
		rows, err := s.store.ListItems(ctx, "", "", "", q)
		if err != nil {
			return 0, err
		}
		for _, r := range rows {
			if !seen[r.ID] {
				seen[r.ID] = true
				items = append(items, r)
			}
		}
	}
	n := 0
	for _, row := range items {
		item, err := s.store.GetItem(ctx, row.ID)
		if err != nil {
			continue
		}
		ok, err := s.questions.ImportItem(ctx, item.ID, item.WorkspaceID, item.Content, item.CreatedAt)
		if err != nil {
			return n, fmt.Errorf("importing the questions of item %s: %w", item.ID, err)
		}
		if ok {
			n++
		}
	}
	return n, nil
}

// SearchQuestions is the decision log across items (internal/qa Search),
// scoped like every read: a scoped key sees exactly its workspaces' rows
// (a foreign workspace or item reads as empty). Rows carry their item's
// title.
func (s *Service) SearchQuestions(ctx context.Context, f qa.Filter) ([]qa.Row, error) {
	if s.questions == nil {
		return []qa.Row{}, nil
	}
	p := auth.PrincipalFromContext(ctx)
	scoped := auth.ScopedContext(ctx)
	if scoped && f.WorkspaceID != "" && !p.CanAccess(f.WorkspaceID) {
		return []qa.Row{}, nil
	}
	rows, err := s.questions.Search(ctx, f)
	if err != nil {
		return nil, err
	}
	titles := map[string]string{}
	out := make([]qa.Row, 0, len(rows))
	for _, r := range rows {
		if scoped && !p.CanAccess(r.WorkspaceID) {
			continue
		}
		t, ok := titles[r.ItemID]
		if !ok {
			if item, err := s.store.GetItem(ctx, r.ItemID); err == nil {
				t = item.Title
			}
			titles[r.ItemID] = t // "" for a deleted item: the record outlives it
		}
		r.ItemTitle = t
		out = append(out, r)
	}
	return out, nil
}

// Questions is the item's question-and-answer record (internal/qa): every
// set in order, each question with its state and answers, and the free
// answers given when no question was open.
func (s *Service) Questions(ctx context.Context, itemID string) (*qa.Record, error) {
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return nil, err
	}
	if _, err := s.store.GetItem(ctx, strings.TrimSpace(itemID)); err != nil {
		return nil, err
	}
	if s.questions == nil {
		return &qa.Record{Sets: []qa.Set{}}, nil
	}
	return s.questions.Record(ctx, strings.TrimSpace(itemID))
}

// AppendSection appends "## heading" + body to an item's content inside one
// transaction — the system path for server-written sections (a stage
// group's summary). Read-modify-write over the API would race a worker's
// concurrent append; here the append is atomic. Audited as inbox.edit.
func (s *Service) AppendSection(ctx context.Context, itemID, heading, body, via string) error {
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return err
	}
	itemID = strings.TrimSpace(itemID)
	var item *Item
	err := s.store.RunInTx(ctx, func(tx Store) error {
		var err error
		item, err = tx.GetItem(ctx, itemID)
		if err != nil {
			return err
		}
		content := strings.TrimSpace(item.Content) + "\n\n## " + strings.TrimSpace(heading) + "\n\n" + strings.TrimSpace(body)
		return tx.UpdateItem(ctx, itemID, item.WorkspaceID, item.Title, content, tagsJSON(item.Tags), item.Priority, s.now().UTC())
	})
	if err != nil {
		return err
	}
	s.publishItem(ctx, itemID)
	s.auditItem(ctx, itemID, "inbox.edit", via, "appended "+heading, "")
	return nil
}

// appendsTo reports whether next keeps prev intact as its prefix — an
// append, which leaves everything already approved in place.
func appendsTo(next, prev string) bool {
	return strings.HasPrefix(next, strings.TrimSpace(prev))
}

// postApproval reports the statuses that only exist after the plan gate.
func postApproval(st Status) bool {
	return st == StatusApproved || st == StatusImplementing || st == StatusInReview
}

// planApproved reports whether the item's plan gate was ever passed — it
// covers blocked/failed items and amendments back at the gate, where the
// status alone does not tell. Lookup errors fail closed.
func (s *Service) planApproved(ctx context.Context, itemID string) bool {
	if s.approvals == nil {
		return false
	}
	entries, err := s.approvals.List(ctx, strings.TrimSpace(itemID))
	if err != nil {
		return true
	}
	for _, e := range entries {
		if e.Gate == approvals.GatePlan && e.Decision == approvals.DecisionApproved {
			return true
		}
	}
	return false
}

// changedFields names the fields an update actually changes (audit notes).
func changedFields(item *Item, title, content, workspace string, tags []string, priority *int) []string {
	var out []string
	if title != item.Title {
		out = append(out, "title")
	}
	if content != item.Content {
		out = append(out, "content")
	}
	if workspace != item.WorkspaceID {
		out = append(out, "workspace")
	}
	if strings.Join(tags, ",") != strings.Join(item.Tags, ",") {
		out = append(out, "tags")
	}
	if (priority == nil) != (item.Priority == nil) || (priority != nil && *priority != *item.Priority) {
		out = append(out, "priority")
	}
	return out
}

// Reorder assigns priorities 1..N to the listed ids, in order (the board's
// drag-and-drop renumbering). Every id must exist, be in scope, and be
// open/in_progress — priorities order actionable work.
func (s *Service) Reorder(ctx context.Context, input ReorderInput) error {
	if len(input.IDs) == 0 {
		return fmt.Errorf("%w: ids must list at least one item", ErrInvalidInput)
	}
	if len(input.IDs) > maxReorder {
		return fmt.Errorf("%w: reorder accepts at most %d ids", ErrInvalidInput, maxReorder)
	}
	seen := map[string]bool{}
	ws := ""
	err := s.store.RunInTx(ctx, func(tx Store) error {
		for _, id := range input.IDs {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				return fmt.Errorf("%w: ids must be unique non-empty item ids", ErrInvalidInput)
			}
			seen[id] = true
			item, err := tx.GetItem(ctx, id)
			if err != nil {
				return err
			}
			// Uniform not-found for foreign items (no existence oracle).
			if err := auth.RequireWorkspaceQuiet(ctx, item.WorkspaceID); err != nil {
				return fmt.Errorf("%w: item %s", ErrNotFound, id)
			}
			if !editable(item.Status) {
				return fmt.Errorf("%w: item %s is %s; only open and in-progress items can be reordered", ErrInvalidInput, id, statusLabel(item.Status))
			}
			// Reorder is a board operation: one workspace per call (the SSE
			// event is attributed to it). Unfiled items share "" — a
			// root-only board of their own.
			if ws == "" {
				ws = item.WorkspaceID
			} else if item.WorkspaceID != ws {
				return fmt.Errorf("%w: reorder spans multiple workspaces — reorder one board at a time", ErrInvalidInput)
			}
		}
		return tx.ReorderItems(ctx, input.IDs, s.now().UTC())
	})
	if err != nil {
		return err
	}
	if s.publisher != nil && ws != "" {
		s.publisher.Publish(events.Event{Type: events.TypeInbox, Workspace: ws})
	}
	return nil
}

// Claim moves an open item to in_progress under the claiming agent
// (compare-and-swap; a foreign claim on an in_progress item is a 409
// conflict). An empty agent_id releases an in_progress item back to open.
func (s *Service) Claim(ctx context.Context, itemID, agentID string) (*Item, error) {
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return nil, err
	}
	itemID = strings.TrimSpace(itemID)
	agentID = strings.TrimSpace(agentID)
	if itemID == "" {
		return nil, fmt.Errorf("%w: item_id is required", ErrInvalidInput)
	}
	err := s.store.RunInTx(ctx, func(tx Store) error {
		item, err := tx.GetItem(ctx, itemID)
		if err != nil {
			return err
		}
		if agentID != "" {
			switch {
			case item.Status == StatusOpen:
				if err := tx.ClaimItem(ctx, itemID, agentID, claimKey(ctx), s.now().UTC()); err != nil {
					return err
				}
				return s.emitStatus(ctx, tx, item, StatusInProgress, actorAgent, "")
			case item.Status == StatusInProgress && item.ClaimedByAgentID == agentID:
				return nil // idempotent re-claim by the same agent
			case item.Status == StatusInProgress:
				return fmt.Errorf("%w: item is in progress (claimed by %q)", ErrClaimConflict, item.ClaimedByAgentID)
			default:
				return fmt.Errorf("%w: item is %s; only open items can be claimed", ErrInvalidInput, statusLabel(item.Status))
			}
		}
		// Release.
		switch item.Status {
		case StatusOpen:
			return nil // nothing to release
		case StatusInProgress:
			if err := mayRelease(ctx, tx, item); err != nil {
				return err
			}
			if err := tx.ReleaseItem(ctx, itemID, s.now().UTC()); err != nil {
				return err
			}
			return s.emitStatus(ctx, tx, item, StatusOpen, actorAgent, "")
		default:
			return fmt.Errorf("%w: only open and in-progress items can be claimed or released (item is %s)", ErrInvalidInput, statusLabel(item.Status))
		}
	})
	if err != nil {
		return nil, err
	}
	s.publishItem(ctx, itemID)
	return s.store.GetItem(ctx, itemID)
}

// claimKey names the key a claim comes with: the agent id is the caller's
// word, the key is what authenticated it.
func claimKey(ctx context.Context) string {
	p := auth.PrincipalFromContext(ctx)
	switch {
	case p == nil:
		return "system"
	case p.Root:
		return "root"
	}
	return p.KeyID
}

// mayRelease: a claim is released by the key that made it, or by a person
// who may act on the workflow (an approver, root, the server). Anyone else
// would take the item from the agent working on it. A claim from before
// keys were recorded is released by an approver only.
func mayRelease(ctx context.Context, tx Store, item *Item) error {
	if item.ClaimedByAgentID == "" || auth.RequireApprover(ctx) == nil {
		return nil
	}
	key, ok, err := tx.ClaimedByKey(ctx, item.ID)
	if err != nil {
		return err
	}
	if ok && key == claimKey(ctx) {
		return nil
	}
	return fmt.Errorf("%w: item is claimed by %q; only the key that claimed it, or an approver, can release it", ErrClaimConflict, item.ClaimedByAgentID)
}

// Convert links an existing plan to the item and moves it to converted. The
// plan is authored separately with the plan tools; this only validates the
// link (plan exists, same workspace) and records it.
func (s *Service) Convert(ctx context.Context, itemID string, input ConvertInput) (*Item, error) {
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return nil, err
	}
	itemID = strings.TrimSpace(itemID)
	planID := strings.TrimSpace(input.PlanID)
	if itemID == "" {
		return nil, fmt.Errorf("%w: item_id is required", ErrInvalidInput)
	}
	if planID == "" {
		return nil, fmt.Errorf("%w: plan_id is required", ErrInvalidInput)
	}
	err := s.store.RunInTx(ctx, func(tx Store) error {
		item, err := tx.GetItem(ctx, itemID)
		if err != nil {
			return err
		}
		if item.PlanID != "" || item.Status == StatusConverted || item.Status == StatusDone {
			return fmt.Errorf("%w (plan %s)", ErrAlreadyConverted, item.PlanID)
		}
		if err := refuseWorkflow(item); err != nil {
			return err
		}
		if item.Status == StatusDiscarded {
			return fmt.Errorf("%w: item is discarded", ErrInvalidInput)
		}
		if item.WorkspaceID == "" {
			return fmt.Errorf("%w: file the item into a workspace before converting", ErrInvalidInput)
		}
		planWS, err := tx.PlanWorkspace(ctx, planID)
		if err != nil {
			return err
		}
		// A foreign-workspace plan must be indistinguishable from a missing
		// one (no existence/location oracle across tenants); the mismatch
		// detail is reserved for plans the caller can already see.
		if err := auth.RequireWorkspaceQuiet(ctx, planWS); err != nil {
			return fmt.Errorf("%w: plan %s", ErrNotFound, planID)
		}
		if planWS != item.WorkspaceID {
			return fmt.Errorf("%w: plan %s belongs to a different workspace than the item — convert within one workspace",
				ErrInvalidInput, planID)
		}
		if err := tx.ConvertItem(ctx, itemID, planID, s.now().UTC()); err != nil {
			return err
		}
		return s.emitStatus(ctx, tx, item, StatusConverted, actorPerson, "")
	})
	if err != nil {
		return nil, err
	}
	s.publishItem(ctx, itemID)
	return s.store.GetItem(ctx, itemID)
}

// Restore brings a discarded item back to open — the undo for an
// accidental discard (a real risk now that the board supports drag-to-
// discarded). Done stays terminal: it is derived from the linked plan.
func (s *Service) Restore(ctx context.Context, itemID string) error {
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return err
	}
	itemID = strings.TrimSpace(itemID)
	err := s.store.RunInTx(ctx, func(tx Store) error {
		item, err := tx.GetItem(ctx, itemID)
		if err != nil {
			return err
		}
		if item.Status != StatusDiscarded {
			return fmt.Errorf("%w: only discarded items can be restored (item is %s)", ErrInvalidInput, statusLabel(item.Status))
		}
		if err := tx.RestoreItem(ctx, itemID, s.now().UTC()); err != nil {
			return err
		}
		return s.emitStatus(ctx, tx, item, StatusOpen, actorPerson, "")
	})
	if err != nil {
		return err
	}
	s.publishItem(ctx, itemID)
	return nil
}

// Discard retires an item without a plan (won't do / superseded). Done items
// are terminal.
func (s *Service) Discard(ctx context.Context, itemID string) error {
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return err
	}
	itemID = strings.TrimSpace(itemID)
	err := s.store.RunInTx(ctx, func(tx Store) error {
		item, err := tx.GetItem(ctx, itemID)
		if err != nil {
			return err
		}
		if err := refuseWorkflow(item); err != nil {
			return err
		}
		switch item.Status {
		case StatusDone, StatusDiscarded:
			return fmt.Errorf("%w: item is %s (terminal)", ErrInvalidInput, statusLabel(item.Status))
		default:
			if err := tx.SetStatus(ctx, itemID, StatusDiscarded, s.now().UTC()); err != nil {
				return err
			}
			return s.emitStatus(ctx, tx, item, StatusDiscarded, actorPerson, "")
		}
	})
	if err != nil {
		return err
	}
	s.publishItem(ctx, itemID)
	return nil
}

// Complete manually marks an item done — the operator path for work that
// finished without a plan, or ahead of it. Allowed from open, in_progress,
// and converted (the plan-completion hook remains the automatic route for
// converted items; completing early is safe — the later hook flip targets
// status='converted' and no-ops). Done and discarded are terminal: restore
// a discarded item first. The linked plan, if any, is untouched.
func (s *Service) Complete(ctx context.Context, itemID string) error {
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return err
	}
	itemID = strings.TrimSpace(itemID)
	err := s.store.RunInTx(ctx, func(tx Store) error {
		item, err := tx.GetItem(ctx, itemID)
		if err != nil {
			return err
		}
		if err := refuseWorkflow(item); err != nil {
			return err
		}
		switch item.Status {
		case StatusDone:
			return fmt.Errorf("%w: item is already done", ErrInvalidInput)
		case StatusDiscarded:
			return fmt.Errorf("%w: item is discarded — restore it before completing", ErrInvalidInput)
		default:
			if err := tx.SetStatus(ctx, itemID, StatusDone, s.now().UTC()); err != nil {
				return err
			}
			return s.emitStatus(ctx, tx, item, StatusDone, actorPerson, "")
		}
	})
	if err != nil {
		return err
	}
	s.publishItem(ctx, itemID)
	return nil
}

// Reopen brings a done item back to open — the undo for a wrong manual
// complete (done is no longer strictly terminal for humans; the automatic
// plan-completion flip still never reopens anything). Fresh cycle: claim,
// plan link, and priority are cleared, so the item re-enters the actionable
// pool unclaimed and can be re-converted.
func (s *Service) Reopen(ctx context.Context, itemID string) error {
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return err
	}
	itemID = strings.TrimSpace(itemID)
	err := s.store.RunInTx(ctx, func(tx Store) error {
		item, err := tx.GetItem(ctx, itemID)
		if err != nil {
			return err
		}
		if item.Status != StatusDone {
			return fmt.Errorf("%w: only done items can be reopened (item is %s)", ErrInvalidInput, statusLabel(item.Status))
		}
		if err := tx.ReopenItem(ctx, itemID, s.now().UTC()); err != nil {
			return err
		}
		return s.emitStatus(ctx, tx, item, StatusOpen, actorPerson, "")
	})
	if err != nil {
		return err
	}
	s.publishItem(ctx, itemID)
	return nil
}

// Purge bulk-deletes items in one workspace — every status, or one status
// when set (the board's per-lane "clear"). The workspace is required for
// every principal, root included; there is deliberately no cross-workspace
// variant, and unfiled items (NULL workspace) are never matched. Returns
// the number of items deleted.
func (s *Service) Purge(ctx context.Context, workspaceID string, status Status) (int, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	status = Status(strings.TrimSpace(string(status)))
	if workspaceID == "" {
		return 0, fmt.Errorf("%w: workspace_id is required (derive it with `skopos workspace` or the git remote)", ErrInvalidInput)
	}
	// The aggregate list filters (workflow, needs_you) are not statuses: a
	// purge with one would match nothing and report success.
	if status != "" && (!ValidStatus(status) || status == "workflow" || status == StatusNeedsYou) {
		return 0, fmt.Errorf("%w: invalid status %q. Use: open, in_progress, converted, done, discarded, or one workflow phase", ErrInvalidInput, status)
	}
	if err := auth.RequireWorkspace(ctx, workspaceID); err != nil {
		return 0, err
	}
	n, err := s.store.DeleteByFilter(ctx, workspaceID, status)
	if err != nil {
		return 0, err
	}
	if s.publisher != nil && n > 0 {
		s.publisher.Publish(events.Event{Type: events.TypeInbox, Workspace: workspaceID})
	}
	return int(n), nil
}

func (s *Service) DeleteItem(ctx context.Context, itemID string) error {
	if err := s.requireItemScopeQuiet(ctx, itemID); err != nil {
		return err
	}
	itemID = strings.TrimSpace(itemID)
	if itemID == "" {
		return fmt.Errorf("%w: item_id is required", ErrInvalidInput)
	}
	if err := s.store.DeleteItem(ctx, itemID); err != nil {
		return err
	}
	s.publishItem(ctx, itemID)
	return nil
}

// CompleteForPlan flips every converted item linked to planID to done. It is
// wired to the plans completion hook (background context, system principal)
// and is best-effort: completion of the plan itself must never fail because
// an inbox update did.
func (s *Service) CompleteForPlan(ctx context.Context, planID string) (int64, error) {
	planID = strings.TrimSpace(planID)
	if planID == "" {
		return 0, fmt.Errorf("%w: plan_id is required", ErrInvalidInput)
	}
	var n int64
	err := s.store.RunInTx(ctx, func(tx Store) error {
		// The converted items the plan finishes, for their status events.
		linked, err := tx.ItemsByPlan(ctx, planID)
		if err != nil {
			return err
		}
		if n, err = tx.CompleteForPlan(ctx, planID, s.now().UTC()); err != nil {
			return err
		}
		for i := range linked {
			if linked[i].Status == StatusConverted {
				if err := s.emitStatus(ctx, tx, &linked[i], StatusDone, actorSystem, "its plan is complete"); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return n, err
	}
	if n > 0 && s.publisher != nil {
		// Attribute to the plan's workspace; a deleted plan leaves the event
		// unattributed (root/internal subscribers only) rather than wrong.
		ws, wsErr := s.store.PlanWorkspace(ctx, planID)
		if wsErr != nil {
			ws = ""
		}
		s.publisher.Publish(events.Event{Type: events.TypeInbox, Workspace: ws})
	}
	return n, nil
}

func editable(status Status) bool {
	// Workflow items stay editable for content: enrichment, review notes and
	// change requests travel on the item through the run (agent-pipeline §1)
	// — UpdateItem never changes status, and the workflow actions are the
	// only way its status moves. Past the plan gate those edits are
	// approver-only and audited (UpdateItem). The terminal manual states
	// stay frozen.
	return status == StatusOpen || status == StatusInProgress || IsWorkflowStatus(status)
}

// refuseWorkflow is the manual path's guard against the agent workflow
// (review fix 1): workflow items move only through the gated actions — the
// manual complete/discard/convert would bypass both approval gates, and
// agents hold the MCP tools for exactly these three.
func refuseWorkflow(item *Item) error {
	if IsWorkflowStatus(item.Status) {
		return fmt.Errorf("%w: item is in the agent workflow (%s) — use the workflow actions (approve, reject, retry, transition)", ErrInvalidInput, statusLabel(item.Status))
	}
	return nil
}

// statusLabel renders a status for human-facing error messages ("in
// progress"); messages that enumerate valid INPUT values keep the raw
// slugs, since that is what callers must type.
func statusLabel(s Status) string {
	if s == StatusInProgress {
		return "in progress"
	}
	return string(s)
}

func ValidStatus(s Status) bool {
	switch s {
	case StatusOpen, StatusInProgress, StatusConverted, StatusDone, StatusDiscarded:
		return true
	case StatusQueued, StatusPlanning, StatusAwaitingApproval, StatusApproved,
		StatusImplementing, StatusInReview, StatusFailed, StatusBlocked:
		return true // agent-pipeline workflow phases (docs/design/agent-pipeline.md §1)
	case Status("workflow"), StatusNeedsYou:
		return true // the dashboard's aggregate chips (storage expands them)
	}
	return false
}

// Tag normalization (docs/design/inbox.md, decision 7): lowercase, charset
// [a-z0-9][a-z0-9._/-], <= 40 chars, deduped, capped at 10 tags. Invalid
// tokens are dropped, never rejected — tags are advisory metadata.
var tagPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*$`)

const (
	maxTags     = 10
	maxTagLen   = 40
	excerptMax  = 200
	maxPriority = 100000
	maxReorder  = 500
	// maxAnswerLen caps one retry answer (review M6): it is appended to the
	// item content every stage prompt reads.
	maxAnswerLen = 16 << 10
)

// resolvePriority validates a create/update priority value. Create: 0 means
// unprioritized; update: 0 clears, >= 1 sets, nil keeps the current value.
func resolvePriority(in *int, current *int) (*int, error) {
	if in == nil {
		return current, nil
	}
	if *in == 0 {
		return nil, nil
	}
	if *in < 0 || *in > maxPriority {
		return nil, fmt.Errorf("%w: priority must be between 1 and %d (0 clears)", ErrInvalidInput, maxPriority)
	}
	return in, nil
}

func NormalizeTags(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, raw := range in {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "" || len(t) > maxTagLen || !tagPattern.MatchString(t) {
			continue
		}
		if seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
		if len(out) == maxTags {
			break
		}
	}
	return out
}

// Excerpt collapses content to a single-line plain-text preview for list rows.
func Excerpt(content string) string {
	flat := strings.Join(strings.Fields(content), " ")
	r := []rune(flat)
	if len(r) <= excerptMax {
		return flat
	}
	return string(r[:excerptMax]) + "…"
}
