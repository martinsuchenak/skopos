package runs

import (
	"encoding/json"
	"errors"
	"github.com/martinsuchenak/skopos/internal/findings"
	"github.com/martinsuchenak/skopos/internal/policy"
	"slices"
	"time"
)

var (
	ErrInvalidInput = errors.New("invalid runs input")
	ErrNotFound     = errors.New("not found")
	// ErrLeaseHeld is returned when a report or transition arrives for a run
	// whose lease another worker now holds (the previous owner timed out).
	ErrLeaseHeld = errors.New("run lease held by another worker")
	// ErrRunCancelled answers the owning worker's heartbeat once its run was
	// cancelled (the item was rejected or marked done): the worker stops it.
	ErrRunCancelled = errors.New("run cancelled")
	// ErrDuplicateActive is returned when queueing a stage an item already
	// has an active (queued/claimed/running/paused) run for — the inbox
	// hooks treat it as a no-op (idempotent re-queue).
	ErrDuplicateActive = errors.New("item already has an active run for that stage")
)

// Phases a running implement run reports with its heartbeats, so the
// dashboard can show the Checks step running: the worker is running the
// repo's checks, or the implementer is fixing the ones that failed. A claim
// and a report clear it.
const (
	PhaseChecks = "checks"
	PhaseFixing = "fixing"
	// PhaseReviewing: a review-only item's branch_review run, past its
	// checks, is reviewing.
	PhaseReviewing = "reviewing"
)

// Status is a run's lifecycle state.
//
//	queued       waiting for a matching worker
//	claimed      a worker took it (lease running); running is the same lease
//	running      the agent is executing (set by the worker's first heartbeat)
//	paused       amendment or quota: keeps its worker (affinity), resumable
//	succeeded    the stage completed; the queue chains the next stage
//	failed       the stage failed (fail_reason set)
//	interrupted  the lease expired or the worker died; affinity kept — the
//	             owner re-claims with its session, others only via branch
//	cancelled    the item was rejected or done while the run was queued
type Status string

const (
	StatusQueued      Status = "queued"
	StatusClaimed     Status = "claimed"
	StatusRunning     Status = "running"
	StatusPaused      Status = "paused"
	StatusSucceeded   Status = "succeeded"
	StatusFailed      Status = "failed"
	StatusInterrupted Status = "interrupted"
	StatusCancelled   Status = "cancelled"
)

// Stages of the pipeline. The sequence per workspace is configurable; these
// are the names stages may take.
const (
	StagePlan      = "plan"
	StageImplement = "implement"
	StageReview    = "review"
	StageQA        = "qa"
	// Advisory plan stages (multi-agent planning, design §4): after a plan
	// group's candidates, an optional merge (synthesize, which writes one
	// more candidate) and then an optional judge (compare). Single runner each;
	// a failure never blocks — the gate opens without them.
	StageCompare    = "compare"
	StageSynthesize = "synthesize"
	// StageSecondOpinion is an advisory review the approver asks for on an item
	// at in_review (or blocked by its review): one run, pinned to the
	// runner he picked and to the head it reviews. Its result is appended
	// to the item; it never moves or blocks it.
	StageSecondOpinion = "second_opinion"
	// StageBranchReview reviews a review-only item's existing branch: the
	// repository's checks at its head, then a review. One run on the
	// workspace's review runner; whatever the verdict, the item goes to the
	// approver at in_review.
	StageBranchReview = "branch_review"
	// StageWatch reads a closed item's record and proposes changes that
	// would have avoided its friction (the watcher). Advisory: it never
	// moves the item; its result is recorded by the watch package in the
	// report's transaction (WatchRecorder).
	StageWatch = "watch"
	// StageDistil reads a person's captured prompts and gate decisions in
	// one workspace and proposes candidate preferences (internal/prefs).
	// Advisory like a watch: it runs on a hidden item (kind "distil") and
	// its result is recorded in the report's transaction (DistilRecorder).
	StageDistil = "distil"
)

// Advisory reports whether a stage only reads and records: it never moves
// an item, never resumes with an amendment, and is never routed.
func Advisory(stage string) bool {
	return stage == StageSecondOpinion || stage == StageWatch || stage == StageDistil
}

// ResumeKind: how a takeover may continue (affinity's escape hatch).
const (
	ResumeSession = "session" // same worker only — the agent session lives there
	ResumeBranch  = "branch"  // any worker, fresh context from the pushed branch
)

// takeoverGrace: an interrupted run becomes branch-resumable after this long
// without its owner reclaiming it (review M1).
const takeoverGrace = 30 * time.Minute

// preferGrace: how long a run queued again for an item waits for the worker
// that ran its stage before, while that worker is online (busy with another
// run, say). Its clone holds the branch, the setup and anything the last
// run left uncommitted; after this, any worker takes it.
const preferGrace = 15 * time.Minute

// Retryable failures: up to maxRetries requeues after the first failure, each
// after its back-off; from the second retry on the failing worker is kept off
// the run for avoidWindow past the back-off, so another worker gets the first
// go. The window is short: a workspace often has one worker, and then the
// last attempt waits it out (back-off + window = 10 minutes).
const (
	maxRetries  = 2
	avoidWindow = 5 * time.Minute
)

var retryBackoff = [maxRetries]time.Duration{time.Minute, 5 * time.Minute}

// Run is one stage of one item's lifecycle on the queue.
type Run struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	ItemID      string `json:"item_id"`
	PlanRevID   string `json:"plan_rev_id,omitempty"`
	Stage       string `json:"stage"`
	// Needs: the labels the run's item needs of the worker that takes it
	// (the item's own, read with the run: a change applies to runs still
	// waiting). Empty = any worker.
	Needs []string `json:"needs,omitempty"`
	// Runner: the runner the run is for. Set at queue time from the stage
	// preference (or named outright: a panel member, a second opinion); the
	// claim then resolves the one runner the worker runs, checks it against
	// the workspace's policy and writes it here (policy.go).
	Runner string `json:"runner,omitempty"`
	// RunnerPicked: the server chose the runner of a run nothing pinned (a
	// requeue clears the choice). PolicyRev: the effective policy the claim
	// decided with ("" = none applied). Facts: what the claiming worker
	// reported about the runner, the policy revisions matched and the rule
	// in each that allowed it.
	RunnerPicked bool            `json:"runner_picked,omitempty"`
	PolicyRev    string          `json:"policy_rev,omitempty"`
	Facts        json.RawMessage `json:"facts,omitempty"`
	// Observed: what the run saw, recorded for later rules and analyses
	// (observed.go): an implementation's change, a plan's size and impact.
	// Read only by GetFull (GET /api/runs/{id}); lists leave it out.
	Observed *Observed `json:"observed,omitempty"`
	// AdoptFrom: an implement run that takes in the commits pushed to the
	// branch after this commit (adopt.go): it runs setup and the checks on
	// the branch as it is, with no agent turn unless a check fails.
	AdoptFrom string `json:"adopt_from,omitempty"`
	// ConfigRev: the workspace's effective config the claim named
	// (internal/wsconfig; "" = the workspace is not managed, the worker
	// uses its own file). The worker fetches exactly this revision and runs
	// under it.
	ConfigRev string `json:"config_rev,omitempty"`
	// Stranded: why no worker may take this queued run under the policy
	// ("" = not stranded).
	Stranded string `json:"stranded,omitempty"`
	WorkerID string `json:"worker_id,omitempty"` // affinity owner
	// LeaseToken is the fencing token (M5): set ONLY in the claim
	// response, never stored or listed. LeaseTokenHash/ClaimedKeyID are
	// the stored forms.
	LeaseToken string `json:"lease_token,omitempty"`
	// AgentToken is the run's own credential for skopos over MCP
	// (tokens.go): set ONLY in the claim response, valid while this
	// attempt is being executed, scoped to the run's workspace.
	AgentToken string `json:"agent_token,omitempty"`
	// Preferences: in the claim answer only (RunPreferences).
	Preferences *RunPreferences `json:"preferences,omitempty"`
	// MCP is the MCP servers the run's agent gets, with their credentials:
	// set ONLY in the claim response, for the run's workspace, never
	// stored. nil = the server does not hold the workspace's MCP servers.
	MCP *RunMCP `json:"mcp,omitempty"`
	// Brief is the brief the server holds for the run's focus: set ONLY in
	// the claim response, never stored. nil = the server holds none, the
	// worker reads the repository's file.
	Brief          *RunBrief `json:"brief,omitempty"`
	LeaseTokenHash string    `json:"-"`
	ClaimedKeyID   string    `json:"-"`
	Status         Status    `json:"status"`
	ResumeKind     string    `json:"resume_kind,omitempty"`
	LeaseExpires   time.Time `json:"lease_expires_at,omitzero"`
	// ResumeAfter is the quota reset (round 7): a paused run with a
	// resume_after is reclaimable by its owner via any claim once it
	// passes. Deliberately separate from LeaseExpires — one column, one
	// meaning; the sweep reads were dual-purpose before.
	ResumeAfter   time.Time `json:"resume_after,omitzero"`
	Attempt       int       `json:"attempt"`
	Branch        string    `json:"branch,omitempty"`
	BaseSHA       string    `json:"base_sha,omitempty"`
	HeadSHA       string    `json:"head_sha,omitempty"`
	ResultSummary string    `json:"result_summary,omitempty"`
	Diffstat      string    `json:"diffstat,omitempty"`
	Checks        []Check   `json:"checks,omitempty"`
	LogRef        string    `json:"log_ref,omitempty"`
	FailReason    string    `json:"fail_reason,omitempty"`
	// Executor is what contained the agent on the worker: "local",
	// "host:<name>", "wrapper:<name>:<hash>", "sandbox:<hash>" or
	// "runner:<kind>" (policy/executor.go). Grants: a hash of the
	// capabilities the stage profile gave the run (extra tools, env names,
	// settings allow rules), "" when none.
	Executor string `json:"executor,omitempty"`
	Grants   string `json:"grants,omitempty"`
	// GroupID is set when the run is one member of a stage group (several
	// agents on one stage); Focus names the member's brief
	// (.skopos/focus/<name>.md, read at the approved base). Both empty for
	// an ordinary run.
	GroupID string `json:"group_id,omitempty"`
	Focus   string `json:"focus,omitempty"`
	// CostUSD is what the agent run cost, when the runner reports it.
	CostUSD *float64 `json:"cost_usd,omitempty"`
	// Usage: what the run's agents used, as their runners reported it
	// (usage.go).
	Usage *Usage `json:"usage,omitempty"`
	// WorkMS: how long workers spent on the run, every attempt from its
	// claim to its end added up (nil = none recorded: the run never ended
	// an attempt, or ran before skopos kept it). StartedAt: when the
	// attempt in progress was claimed (nil = no worker has it).
	WorkMS    *int64     `json:"work_ms,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	// Findings are a review/QA member's structured findings: what this
	// run found that no earlier review had (the record, internal/findings,
	// follows each one afterwards).
	Findings []Finding `json:"findings,omitempty"`
	// StillOpen: earlier blocking findings this review checked and found
	// not fixed. They count against it like its own blocking findings.
	StillOpen int `json:"still_open,omitempty"`
	// Pushed: whether an implement run pushed its branch to the remote; nil
	// when the worker did not say (older workers, other stages).
	Pushed *bool `json:"pushed,omitempty"`
	// PRURL: the pull request the worker opened (or reused) for the
	// implement branch, when the repo asks for one.
	PRURL string `json:"pr_url,omitempty"`
	// Setup: the setup commands an implement run ran in its fresh worktree
	// (none when the worktree was reused from an earlier round).
	Setup []Check `json:"setup,omitempty"`
	// FixRounds: implement only — the check fix rounds the run used.
	FixRounds int `json:"fix_rounds,omitempty"`
	// NothingToDo: a plan run whose planner found nothing to do.
	NothingToDo bool `json:"nothing_to_do,omitempty"`
	// Phase: what a running implement run is doing past its first turn
	// (PhaseChecks / PhaseFixing), from its heartbeats; '' otherwise.
	Phase string `json:"phase,omitempty"`
	// Retries: how often a retryable failure sent the run back to the
	// queue; RetryAfter: not claimable before; AvoidWorker: the worker that
	// failed it last, kept off it until RetryAfter + avoidWindow.
	Retries     int       `json:"retries,omitempty"`
	RetryAfter  time.Time `json:"retry_after,omitzero"`
	AvoidWorker string    `json:"avoid_worker,omitempty"`
	// PreferWorker: the worker that ran this item's stage before (a Retry,
	// a change-requests round); until PreferUntil, while it is online, only
	// it claims the run (preferGrace).
	PreferWorker string    `json:"prefer_worker,omitempty"`
	PreferUntil  time.Time `json:"prefer_until,omitzero"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Finding is one review/QA observation. Blocking findings fail the member;
// nits are reported but never block.
type Finding struct {
	// ID names the finding in the record (internal/findings); set by the
	// server when the run reports, empty on runs from before the record.
	ID       string `json:"id,omitempty"`
	Severity string `json:"severity"` // blocking | nit
	Text     string `json:"text"`
	File     string `json:"file,omitempty"`
}

const (
	SeverityBlocking = "blocking"
	SeverityNit      = "nit"
)

// Group is N runs of one stage for one item, decided once by Policy.
type Group struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	ItemID      string    `json:"item_id"`
	Stage       string    `json:"stage"`
	Round       int       `json:"round"`
	Size        int       `json:"size"`
	Policy      string    `json:"policy"`
	EarlyExit   bool      `json:"early_exit"`
	State       string    `json:"state"`             // open | decided | cancelled
	Outcome     string    `json:"outcome,omitempty"` // pass | fail | candidates | timeout
	BaseSHA     string    `json:"base_sha,omitempty"`
	Deadline    time.Time `json:"deadline_at"`
	DecidedAt   time.Time `json:"decided_at,omitzero"`
	CreatedAt   time.Time `json:"created_at"`
}

// Group states and outcomes.
const (
	GroupOpen      = "open"
	GroupDecided   = "decided"
	GroupCancelled = "cancelled"

	OutcomePass       = "pass"
	OutcomeFail       = "fail"
	OutcomeCandidates = "candidates"
	OutcomeTimeout    = "timeout"
)

// Review/QA group policies (plan groups use PolicyCandidates).
const (
	PolicyAnyBlocks  = "any-blocks" // any blocking finding fails the group (default)
	PolicyMajority   = "majority"   // more than half of the members fail
	PolicyAllPass    = "all-pass"   // like any-blocks, but never exits early
	PolicyCandidates = "candidates" // plan: every member's result is a candidate
)

// DefaultGroupTimeout bounds how long a group waits for its members.
const DefaultGroupTimeout = 60 * time.Minute

// Check is one verification result reported by the worker.
type Check struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Output string `json:"output,omitempty"`
	// Stopped: it never finished (check_timeout / quiet_timeout).
	Stopped bool `json:"stopped,omitempty"`
}

// ClaimInput is what a worker brings to the queue: who it is and what it can
// run. ClaimNext matches it against the oldest queued run it may serve.
type ClaimInput struct {
	WorkerID   string   `json:"worker_id"`
	Runners    []string `json:"runners"`
	Workspaces []string `json:"workspaces"`
	KeyID      string   `json:"-"` // the claiming key (M5 binding)
	// Presence: the worker's release and idle poll interval (decides when a
	// silent worker counts as offline).
	Version string `json:"version,omitempty"`
	PollMS  int64  `json:"poll_ms,omitempty"`
	// Unhealthy: offered workspaces whose preflight fails on the worker
	// (workspace → reason). The claim hands it none of their runs — not
	// even its own interrupted ones, which age into takeovers for other
	// workers.
	Unhealthy map[string]string `json:"unhealthy,omitempty"`
	// Indexable: offered workspaces whose repo the worker can fetch and
	// index.
	Indexable []string `json:"indexable,omitempty"`
	// RunnerFacts: what the worker says about every runner it has
	// configured — kind, model, provider, endpoint, the stages it can run. In
	// the worker's order of preference: the server picks the first that fits
	// for a run nothing pinned. A worker from before runner facts sends none;
	// it then gets runs only from workspaces without a policy.
	RunnerFacts []policy.Facts `json:"runner_facts,omitempty"`
	// Executors: what contains a run on this worker, per offered workspace
	// and then by stage and runner (policy.ExecutorFact; phase 1c). A rule
	// with `executor` matches on it. A worker that sends none gets no run
	// whose rule needs one.
	Executors map[string][]policy.ExecutorFact `json:"executors,omitempty"`
	// ServerCommands: the worker takes a managed workspace's setup, check
	// and preflight commands from the server (worker.server_commands; nil =
	// a worker that does not say). FleetRev: the runner definitions it
	// holds.
	ServerCommands *bool  `json:"server_commands,omitempty"`
	FleetRev       string `json:"fleet_rev,omitempty"`
	// Features: what the worker's release can do that an older one cannot
	// (FeatureRunMCP). A workspace that needs a feature gives a worker
	// without it none of its runs.
	Features []string `json:"features,omitempty"`

	// mayTake says whether this caller may be handed a run of a workspace
	// it did not offer — its own interrupted run there (ClaimNext sets it):
	// the workspace is in the key's scope, and the worker's release can do
	// what the workspace needs. nil = any.
	mayTake func(workspaceID string) bool
}

// IndexDuty is what a worker should index while idle: Enabled are its
// workspaces with the code_index switch on (it indexes the item branches
// it implemented there); Default are those whose default branch it keeps
// fresh — one able worker per workspace.
type IndexDuty struct {
	Enabled []string
	Default []string
}

// WorkerHealth is one change in a worker's health for one workspace, for
// the health notifier.
type WorkerHealth struct {
	Worker    string
	Workspace string
	Healthy   bool
	Reason    string // why it is unhealthy ("" when healthy again)
}

// ReportInput is the worker's result for a claimed run.
type ReportInput struct {
	WorkerID string `json:"worker_id"`
	// Status: succeeded | failed (running heartbeats use Heartbeat, not Report)
	Status   Status  `json:"status"`
	Summary  string  `json:"summary"`
	HeadSHA  string  `json:"head_sha"`
	Diffstat string  `json:"diffstat"`
	Checks   []Check `json:"checks"`
	LogRef   string  `json:"log_ref"`
	Reason   string  `json:"reason"` // on failure
	// Branch/BaseSHA may be set by the worker if it resolved them (the plan
	// stage records the branch it will use; implement records the pushed head).
	Branch  string `json:"branch"`
	BaseSHA string `json:"base_sha"`
	// Executor: what contained the agent (see Run.Executor). Grants: the
	// capabilities the stage profile gave it (see Run.Grants).
	Executor string `json:"executor"`
	Grants   string `json:"grants,omitempty"`
	// CostUSD: the agent run's cost when the runner reports one.
	CostUSD *float64 `json:"cost_usd,omitempty"`
	// Usage: what the attempt's agents used (usage.go); added to what the
	// run's earlier attempts reported.
	Usage *Usage `json:"usage,omitempty"`
	// Findings: review/QA structured findings (severity + text) — only what
	// this run found new; what it says about earlier ones is in
	// FindingAnswers.
	Findings []Finding `json:"findings,omitempty"`
	// FindingAnswers: what the run says about earlier findings, by id: an
	// implement run's "fixed" / "not_fixed", a review's "addressed" /
	// "still_open" (internal/findings).
	FindingAnswers []findings.Answer `json:"finding_answers,omitempty"`
	// Observed: what the run saw (observed.go); nil keeps what is stored.
	Observed *Observed `json:"observed,omitempty"`
	// HeadMoved: a review or QA run found commits on the branch after the
	// one it was given; it tested nothing, and the server checks those
	// commits first (adopt.go).
	HeadMoved *HeadMoved `json:"head_moved,omitempty"`
	// FindingsListed: how many earlier findings the run's prompt listed
	// for it to answer (0 when the worker could not read them). Absent
	// from a worker that does not list them by name; only then does a
	// passing review settle what it did not answer.
	FindingsListed *int `json:"findings_listed,omitempty"`
	// Pushed: implement only — false when the repo has no push configured,
	// so the head exists on the worker alone.
	Pushed *bool `json:"pushed,omitempty"`
	// PRURL: implement only — the branch's pull request (http(s) URL).
	PRURL string `json:"pr_url,omitempty"`
	// Setup: implement only — the setup commands run in a fresh worktree.
	Setup []Check `json:"setup,omitempty"`
	// FixRounds: implement only — the check fix rounds used.
	FixRounds int `json:"fix_rounds,omitempty"`
	// NothingToDo: plan only — the planner found nothing to do (a routine
	// update with nothing to update); Summary says why. No plan is written.
	NothingToDo bool `json:"nothing_to_do,omitempty"`
	// Verdict: a second opinion's pass/fail. It reports succeeded either
	// way (the review itself ran); the verdict is advisory.
	Verdict string `json:"verdict,omitempty"`
	// Watch: a watch or distil run's result (internal/watch's Result,
	// internal/prefs' Result), recorded by the WatchRecorder or the
	// DistilRecorder; ignored on other stages.
	Watch json.RawMessage `json:"watch,omitempty"`
	// Retryable: a failure that was the worker's problem (setup, a hung
	// check, git, the push, the provider) — the run goes back to the queue
	// until its retries are spent, instead of blocking the item.
	Retryable bool `json:"retryable,omitempty"`
}

// WorkspacePrefs is the per-workspace routing config: which runner each stage
// prefers. Empty = any runner matches. This is the whole routing engine:
// one axis (stage -> runner), per workspace, overridable per item at approval.
type WorkspacePrefs struct {
	Stages map[string]string `json:"stages"` // stage name -> runner name (one member)
	// Groups: stages routed to two or more members (multi-agent stages).
	// Opt-in — a stage listed here never also appears in Stages.
	Groups map[string][]Member `json:"groups,omitempty"`
	// Policies: how a group stage is decided (defaults: any-blocks, no
	// early exit, DefaultGroupTimeout).
	Policies map[string]StagePolicy `json:"policies,omitempty"`
	// AgentsDefault is what an item without its own switch gets for a group
	// stage: AgentsPanel (the default when empty) or AgentsSolo.
	AgentsDefault string `json:"agents_default,omitempty"`
	// CodeIndex: idle workers keep the workspace's code index fresh.
	CodeIndex bool `json:"code_index,omitempty"`
	// NeedsStages: the stages (NeedsStageKeys) in which an item's needed
	// labels bind its runs to a labelled worker. Empty = every stage.
	NeedsStages []string `json:"needs_stages,omitempty"`
	// Policy: which runners may work on the workspace (internal/policy);
	// nil or no layers = no policy.
	Policy *policy.Effective `json:"-"`
}

// CodeIndexOn reports whether idle workers index the workspace (nil prefs =
// off).
func (p *WorkspacePrefs) CodeIndexOn() bool { return p != nil && p.CodeIndex }

// Per-item multi-agent switch values (inbox item "agents").
const (
	AgentsPanel = "panel"
	AgentsSolo  = "solo"
)

// Panel decides whether a group stage runs as a panel for an item whose
// switch is itemAgents ("" = the workspace default).
func (p *WorkspacePrefs) Panel(itemAgents string) bool {
	if itemAgents != "" {
		return itemAgents != AgentsSolo
	}
	return p == nil || p.AgentsDefault != AgentsSolo
}

// Member is one agent of a group stage: a runner, optionally with a focus
// brief.
type Member struct {
	Runner string `json:"runner"`
	Focus  string `json:"focus,omitempty"`
}

// StagePolicy decides a group stage.
type StagePolicy struct {
	Policy    string        `json:"policy"`
	EarlyExit bool          `json:"early_exit"`
	Timeout   time.Duration `json:"timeout"`
}

// StageRunner resolves the preferred runner for a single-member stage;
// "" = no preference (or the stage is a group).
func (p *WorkspacePrefs) StageRunner(stage string) string {
	if p == nil {
		return ""
	}
	return p.Stages[stage]
}

// GroupMembers returns the members of a group stage; nil when the stage
// runs on one agent.
func (p *WorkspacePrefs) GroupMembers(stage string) []Member {
	if p == nil || len(p.Groups[stage]) < 2 {
		return nil
	}
	return p.Groups[stage]
}

// SingleFocus is the focus brief of a stage routed to exactly one focused
// member (review=security@claude); "" otherwise.
func (p *WorkspacePrefs) SingleFocus(stage string) string {
	if p == nil || len(p.Groups[stage]) != 1 {
		return ""
	}
	return p.Groups[stage][0].Focus
}

// Configured: the workspace routes this stage at all (a runner or a group).
// Review/QA run only when configured.
func (p *WorkspacePrefs) Configured(stage string) bool {
	return p.StageRunner(stage) != "" || p.GroupMembers(stage) != nil
}

// PolicyFor returns the stage's group policy with defaults filled in.
func (p *WorkspacePrefs) PolicyFor(stage string) StagePolicy {
	var sp StagePolicy
	if p != nil {
		sp = p.Policies[stage]
	}
	if sp.Policy == "" {
		sp.Policy = PolicyAnyBlocks
		if stage == StagePlan {
			sp.Policy = PolicyCandidates
		}
	}
	if sp.Timeout <= 0 {
		sp.Timeout = DefaultGroupTimeout
	}
	return sp
}

// QueueInput creates a run.
type QueueInput struct {
	WorkspaceID string
	ItemID      string
	PlanRevID   string
	Stage       string
	Branch      string
	BaseSHA     string
	// Runner pins the run to a runner regardless of the workspace
	// preference; Single never opens a group (a seeded plan revise).
	Runner string
	Single bool
	// HeadSHA pins the run to the commit it reviews: a second opinion's
	// is the approver's; a review or QA run left without one gets the
	// item's newest implementation head (Queue).
	HeadSHA string
	// AdoptFrom: see Run.AdoptFrom. PreferWorker: the worker the run waits
	// for (preferGrace), set when the commits exist only in its clone.
	AdoptFrom    string
	PreferWorker string
}

// RunMCP is the MCP servers of one run, as its claim answer carries them. It
// holds credentials: it is never stored, logged or returned by anything but
// the claim.
type RunMCP struct {
	// Servers: by name, in the mcpServers shape agent CLIs read ({"type":
	// "http","url":…,"headers":…} or {"command":…,"args":…,"env":…}), the
	// secrets filled in.
	Servers map[string]json.RawMessage `json:"servers"`
	// Secrets: the secret values inside Servers, for the worker to redact
	// from the run's log.
	Secrets []string `json:"secrets,omitempty"`
	// Notes: servers the workspace's config names and this run does not
	// get, with why.
	Notes []string `json:"notes,omitempty"`
	// Unreadable: the servers could not be resolved. The worker gives the
	// run back instead of running it without them.
	Unreadable bool `json:"unreadable,omitempty"`
}

// RunBrief is a focus brief held on the server (internal/pipeline), as a
// claim answer carries it for the run's member.
type RunBrief struct {
	Name string `json:"name"`
	Body string `json:"body,omitempty"`
	// Rev is the brief's revision, for the run's log.
	Rev string `json:"rev,omitempty"`
	// Source: "workspace" or "group:<name>".
	Source string `json:"source,omitempty"`
	// Unreadable: the server holds a brief for the focus and could not read
	// it; the worker gives the run back rather than use another text.
	Unreadable bool `json:"unreadable,omitempty"`
}

// RunPreferences are the confirmed preferences that apply to a run's work
// (internal/prefs): the item's person's own, the workspace's and its
// groups'. In the claim answer only; the run records Rev.
type RunPreferences struct {
	Text  string `json:"text"`
	Count int    `json:"count"`
	Rev   string `json:"rev"`
}

// FeatureRunPreferences is the claim feature of a worker that puts a run's
// preferences in its agent's prompt. Preferences are guidance: a worker
// without it is handed none and stays healthy.
const FeatureRunPreferences = "run_preferences"

// FeatureRunAdvisory is the claim feature of a worker that runs the watch
// and distil stages. An older worker does not know them and would cancel
// such a run as inadmissible: it is never handed one.
const FeatureRunAdvisory = "run_advisory"

// takesStage: the claiming worker's release can run a run of this stage.
func (in ClaimInput) takesStage(stage string) bool {
	if stage != StageWatch && stage != StageDistil {
		return true
	}
	return slices.Contains(in.Features, FeatureRunAdvisory)
}

// FeatureRunBrief is the claim feature of a worker that takes a run's
// focus brief from the claim answer. One that does not would run a member
// whose brief the server holds with the repository's file instead.
const FeatureRunBrief = "run_brief"

// FeatureRunMCP is the claim feature of a worker that takes a run's MCP
// servers from the claim answer.
const FeatureRunMCP = "run_mcp"
