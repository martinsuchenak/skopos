// Package pipeline stores which agents run each workflow stage, per
// workspace or per workspace group, and resolves the effective routing the
// run queue reads at every queue. Resolution per stage: the workspace's own
// setting, else its group's, else not set.
package pipeline

import (
	"errors"
	"strings"

	"github.com/martinsuchenak/skopos/internal/runs"
)

// Owner kinds: settings belong to a workspace or to a workspace group.
const (
	KindWorkspace = "workspace"
	KindGroup     = "group"
)

// Stages lists the configurable stages in workflow order.
var Stages = []string{runs.StagePlan, runs.StageSynthesize, runs.StageCompare, runs.StageImplement, runs.StageReview, runs.StageQA}

var (
	ErrInvalidInput = errors.New("invalid pipeline settings")
	ErrNotFound     = errors.New("not found")
	// ErrConflict: a workspace would get the same stage from two groups.
	ErrConflict = errors.New("pipeline conflict")
)

// StageSetting is one stage's routing: its members (a list only on plan,
// review and qa) and, for a group stage, how it is decided.
type StageSetting struct {
	Members   []runs.Member `json:"members"`
	Policy    string        `json:"policy,omitempty"`
	EarlyExit bool          `json:"early_exit,omitempty"`
	TimeoutMS int64         `json:"timeout_ms,omitempty"`
}

// Settings is everything one owner stores. A stage missing from Stages is
// not set at this level (a workspace then inherits its group's).
type Settings struct {
	Stages        map[string]StageSetting `json:"stages"`
	AgentsDefault string                  `json:"agents_default,omitempty"`
	// SecondOpinionRunner is the runner a plain "second opinion" request
	// uses (dashboard preselect, Slack `second`); "" = none at this level.
	SecondOpinionRunner string `json:"second_opinion_runner,omitempty"`
	// CodeIndex: idle workers keep this workspace's code index fresh.
	// Workspace owners only; nil = off.
	CodeIndex *bool `json:"code_index,omitempty"`
	// NeedsStages: the stages in which an item's needed labels bind its
	// runs to a labelled worker (runs.NeedsStageKeys: plan, implement,
	// review, qa). Empty = not set at this level; nothing set anywhere =
	// every stage.
	NeedsStages []string `json:"needs_stages,omitempty"`
	// Watch: the watcher (tmp design, part 1) — whether a finished item's
	// record is read by an agent that proposes changes. nil = not set at
	// this level; set at the workspace it replaces the group's as a whole.
	Watch *WatchSettings `json:"watch,omitempty"`
}

// Watch modes.
// Watch modes: "off", or a comma-separated set of when watches run by
// themselves, written in this order (normalizeWatch):
//   - close: each item that went through the pipeline, when it closes;
//   - outcome: again when its pull request's outcome is not "merged as
//     signed off" (closed unmerged, still open at 30 days, commits added
//     after sign-off) — only with close;
//   - period: once a week over every item the workspace closed in the
//     week before (Mondays, UTC);
//   - distil: once a week per person, their captured prompts and gate
//     decisions in the workspace into candidate preferences
//     (internal/prefs).
const (
	WatchOff   = "off"
	WatchClose = "close"
	// WatchOutcome is close and outcome.
	WatchOutcome = "close,outcome"
	WatchPeriod  = "period"
)

// watchParts is the order a mode's parts are written in.
var watchParts = []string{"close", "outcome", "period", "distil"}

// DefaultWatchBudgetUSD is what a workspace's automatic watches may cost a
// day when the setting names no budget.
const DefaultWatchBudgetUSD = 5.0

// WatchSettings: when a watch runs by itself, on which runner, and what the
// automatic ones may cost a day. A watch asked for by hand ignores the mode
// and the budget.
type WatchSettings struct {
	// Mode: off | close (when the item closes: done or discarded) |
	// close,outcome (and when its outcome differs from the sign-off).
	Mode string `json:"mode" toml:"mode"`
	// Runner: "" = the workspace's first review runner.
	Runner string `json:"runner,omitempty" toml:"runner,omitempty"`
	// BudgetUSD per workspace per day for the automatic watches; 0 = the
	// default (DefaultWatchBudgetUSD).
	BudgetUSD float64 `json:"budget_usd,omitempty" toml:"budget_usd,omitempty"`
}

// Budget is the day's budget in dollars.
func (w *WatchSettings) Budget() float64 {
	if w == nil || w.BudgetUSD <= 0 {
		return DefaultWatchBudgetUSD
	}
	return w.BudgetUSD
}

// has reports whether the mode holds part.
func (w *WatchSettings) has(part string) bool {
	if w == nil {
		return false
	}
	for _, p := range strings.Split(w.Mode, ",") {
		if p == part {
			return true
		}
	}
	return false
}

// On reports whether watches run by themselves at close.
func (w *WatchSettings) On() bool { return w.has("close") }

// OnOutcome reports whether watches also run when the outcome differs from
// the sign-off.
func (w *WatchSettings) OnOutcome() bool { return w.has("outcome") }

// OnPeriod reports whether a weekly watch runs over the workspace's closed
// items.
func (w *WatchSettings) OnPeriod() bool { return w.has("period") }

// OnDistil reports whether a weekly distil runs per person.
func (w *WatchSettings) OnDistil() bool { return w.has("distil") }

// Empty reports whether the document sets nothing.
func (st Settings) Empty() bool {
	return len(st.Stages) == 0 && st.AgentsDefault == "" && st.SecondOpinionRunner == "" && st.CodeIndex == nil && len(st.NeedsStages) == 0 && st.Watch == nil
}

// EffectiveStage is a resolved stage with where it came from:
// "workspace" or "group:<name>".
type EffectiveStage struct {
	StageSetting
	Source string `json:"source"`
}

// GroupRef names a group that contains a workspace.
type GroupRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// View is the read model: the owner's own settings plus, for a workspace,
// the effective routing with sources, the groups it inherits from, and any
// stage two groups both set (resolved by group name until fixed).
type View struct {
	OwnerKind              string                    `json:"owner_kind"`
	OwnerID                string                    `json:"owner_id"`
	Own                    Settings                  `json:"own"`
	Effective              map[string]EffectiveStage `json:"effective,omitempty"`
	EffectiveAgentsDefault string                    `json:"effective_agents_default,omitempty"`
	AgentsDefaultSource    string                    `json:"agents_default_source,omitempty"`
	// Effective default second-opinion runner, and where it comes from.
	EffectiveSecondOpinionRunner string `json:"effective_second_opinion_runner,omitempty"`
	SecondOpinionSource          string `json:"second_opinion_source,omitempty"`
	// The stages an item's needed labels bind, and where the setting comes
	// from. Empty = every stage (nothing sets it).
	EffectiveNeedsStages []string `json:"effective_needs_stages,omitempty"`
	NeedsStagesSource    string   `json:"needs_stages_source,omitempty"`
	// The watcher's settings in force, and where they come from.
	EffectiveWatch *WatchSettings `json:"effective_watch,omitempty"`
	WatchSource    string         `json:"watch_source,omitempty"`
	Groups         []GroupRef     `json:"groups,omitempty"`
	Conflicts      []string       `json:"conflicts,omitempty"`
	// UnknownRunners: effective runners no worker serving this workspace
	// offers yet — their runs wait until one does.
	UnknownRunners []string `json:"unknown_runners,omitempty"`
	// Policy: every runner policy that applies to the workspace, with
	// where each comes from (policy.go); PolicyRefused: configured runners
	// the policy does not allow on any worker that offers them — their
	// runs would wait for a worker that may not take them.
	Policy        *EffectivePolicyView `json:"policy,omitempty"`
	PolicyRefused []string             `json:"policy_refused,omitempty"`
	// IndexableBy: the workers that can fetch this workspace's repo now
	// (their last claim said so) — the code_index switch needs one.
	IndexableBy []string `json:"indexable_by"`
}
