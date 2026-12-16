package pipeline

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/martinsuchenak/skopos/internal/runs"
)

// A workspace's first setup: who plans, implements and reviews, chosen from
// what the workers serving it offer under its runner policy. Proposed, never
// saved here: a person accepts each choice (internal/watch, the setup item).

// SetupRunner is one runner the fleet offers a workspace: its provider and,
// per stage, whether some worker serving the workspace may run it there
// (it can, and the policy allows it).
type SetupRunner struct {
	Name     string          `json:"name"`
	Provider string          `json:"provider,omitempty"`
	Stages   map[string]bool `json:"stages"`
}

// SetupInput is what a setup is chosen from.
type SetupInput struct {
	// Runners in the order the workers offer them (their first is the one
	// each worker would pick by itself).
	Runners []SetupRunner
	// Testing: what the repository has to test a running build with (the
	// repository probe); none = QA is left off.
	Testing []string
	// Indexable: a worker serving the workspace can keep its code index.
	Indexable bool
}

// SetupChoice is one proposed setting, with why.
type SetupChoice struct {
	// Name: the setting ("stages.implement", "second_opinion_runner",
	// "code_index").
	Name string `json:"name"`
	// Settings: a partial pipeline document holding only this setting.
	Settings Settings `json:"settings"`
	Why      string   `json:"why"`
}

// SetupProposal is the pipeline proposed for a workspace: the choices, and
// what it could not choose.
type SetupProposal struct {
	Choices []SetupChoice `json:"choices"`
	Notes   []string      `json:"notes,omitempty"`
}

// setupStages are the stages a setup chooses for, in order. second_opinion
// is the policy's name for the default second-opinion runner.
const stageSecondOpinion = "second_opinion"

// ProposeSetup chooses a pipeline from what the fleet offers. One runner per
// stage (panels are a choice to make once solo results are in):
//   - implement: the first runner a worker may implement with;
//   - plan: the implementer, else the first runner allowed to plan;
//   - review: a runner of another provider than the implementer's, else
//     the implementer, else the first allowed;
//   - qa: only when the repository has something to test a running build
//     with — the reviewer, else the first allowed;
//   - second opinion: a provider neither the implementer nor the reviewer
//     uses, else none;
//   - code index: on when a worker can keep it.
func ProposeSetup(in SetupInput) SetupProposal {
	out := SetupProposal{Choices: []SetupChoice{}}
	allowed := func(stage string) []SetupRunner {
		var rs []SetupRunner
		for _, r := range in.Runners {
			if r.Stages[stage] {
				rs = append(rs, r)
			}
		}
		return rs
	}
	stage := func(name string, r SetupRunner, why string) {
		out.Choices = append(out.Choices, SetupChoice{
			Name:     "stages." + name,
			Settings: Settings{Stages: map[string]StageSetting{name: {Members: []runs.Member{{Runner: r.Name}}}}},
			Why:      why,
		})
	}
	provider := func(r SetupRunner) string {
		if r.Provider == "" {
			return "an unknown provider"
		}
		return r.Provider
	}
	if len(in.Runners) == 0 {
		out.Notes = append(out.Notes, "No worker serving the workspace reports its runners yet: start a worker for it (or update it), then set up again.")
		return out
	}

	var impl *SetupRunner
	if rs := allowed(runs.StageImplement); len(rs) > 0 {
		impl = &rs[0]
		why := impl.Name + " is the first runner a worker serving the workspace may implement with"
		if len(rs) > 1 {
			why += " (also possible: " + names(rs[1:]) + ")"
		}
		stage(runs.StageImplement, *impl, why+".")
	} else {
		out.Notes = append(out.Notes, "No runner may implement here: "+refusedText(in.Runners, runs.StageImplement)+". The workspace can plan and review, not change code, until one can.")
	}

	if rs := allowed(runs.StagePlan); len(rs) > 0 {
		pick, why := rs[0], ""
		if impl != nil && impl.Stages[runs.StagePlan] {
			pick, why = *impl, "the implementer plans too: it carries out the plan it wrote."
		} else {
			why = pick.Name + " is the first runner allowed to plan."
		}
		stage(runs.StagePlan, pick, why)
	}

	var review *SetupRunner
	if rs := allowed(runs.StageReview); len(rs) > 0 {
		pick, why := rs[0], pick0Why(rs[0], "review")
		switch {
		case impl != nil && impl.Provider != "":
			if other := firstOtherProvider(rs, impl.Provider); other != nil {
				pick, why = *other, other.Name+" ("+provider(*other)+") reviews the work of "+impl.Name+" ("+provider(*impl)+"): a model of another provider catches what the implementer's would not."
			} else if impl.Stages[runs.StageReview] {
				pick, why = *impl, "only "+provider(*impl)+" may review here, so the implementer reviews too."
			}
		case impl != nil && impl.Stages[runs.StageReview]:
			pick, why = *impl, "the implementer's provider is not known, so no reviewer of another provider can be told apart."
		}
		review = &pick
		stage(runs.StageReview, pick, why)
	}

	if len(in.Testing) > 0 {
		if rs := allowed(runs.StageQA); len(rs) > 0 {
			pick := rs[0]
			if review != nil && review.Stages[runs.StageQA] {
				pick = *review
			}
			stage(runs.StageQA, pick, "the repository has something to test a running build with: "+strings.Join(in.Testing, "; ")+".")
		}
	} else {
		out.Notes = append(out.Notes, "QA is left off: the repository has no end-to-end tests or tool for a QA run to drive.")
	}

	if rs := allowed(stageSecondOpinion); len(rs) > 0 && impl != nil && review != nil {
		var pick *SetupRunner
		for i := range rs {
			p := rs[i].Provider
			if p != "" && p != impl.Provider && p != review.Provider {
				pick = &rs[i]
				break
			}
		}
		if pick != nil {
			out.Choices = append(out.Choices, SetupChoice{
				Name:     "second_opinion_runner",
				Settings: Settings{Stages: map[string]StageSetting{}, SecondOpinionRunner: pick.Name},
				Why:      pick.Name + " (" + provider(*pick) + ") is a provider neither the implementer nor the reviewer uses, for a second opinion when you ask for one.",
			})
		}
	}

	if in.Indexable {
		on := true
		out.Choices = append(out.Choices, SetupChoice{
			Name:     "code_index",
			Settings: Settings{Stages: map[string]StageSetting{}, CodeIndex: &on},
			Why:      "a worker serving the workspace can keep its code index, which plans and reviews search.",
		})
	}
	return out
}

func pick0Why(r SetupRunner, what string) string {
	return r.Name + " is the first runner allowed to " + what + "."
}

func firstOtherProvider(rs []SetupRunner, provider string) *SetupRunner {
	for i := range rs {
		if rs[i].Provider != "" && rs[i].Provider != provider {
			return &rs[i]
		}
	}
	return nil
}

func names(rs []SetupRunner) string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Name)
	}
	return strings.Join(out, ", ")
}

func refusedText(rs []SetupRunner, stage string) string {
	return "none of " + names(rs) + " may run " + stage + " on a worker serving the workspace (the runner policy, or what the worker can contain)"
}

// SetupInputFor reads what the fleet offers a workspace now: each runner
// the workers serving it report, and per stage whether one of them may run
// it there under the workspace's policy. Internal: the caller checks who
// asks.
func (s *Service) SetupInputFor(ctx context.Context, ws string, testing []string) (SetupInput, error) {
	in := SetupInput{Testing: testing}
	eff, err := s.EffectivePolicy(ctx, ws)
	if err != nil {
		return in, fmt.Errorf("reading the runner policy: %w", err)
	}
	workers, err := s.storage.WorkerFacts(ctx, ws, s.now())
	if err != nil {
		return in, err
	}
	stages := []string{runs.StagePlan, runs.StageImplement, runs.StageReview, runs.StageQA, stageSecondOpinion}
	idx := map[string]int{}
	for _, w := range workers {
		for _, base := range w.runners {
			i, ok := idx[base.Name]
			if !ok {
				i = len(in.Runners)
				idx[base.Name] = i
				in.Runners = append(in.Runners, SetupRunner{Name: base.Name, Provider: base.Provider, Stages: map[string]bool{}})
			}
			for _, st := range stages {
				for _, f := range w.at(st) {
					if f.Name != base.Name || !f.CanRun(st) {
						continue
					}
					if eff.AllowAll() || eff.Allows(f, st).Allowed {
						in.Runners[i].Stages[st] = true
					}
				}
			}
		}
	}
	if able, err := s.storage.Indexable(ctx, ws, s.now().Add(-indexableWindow).UnixMilli()); err == nil {
		in.Indexable = len(able) > 0
	}
	return in, nil
}

// SetUp reports whether a workspace has been set up: a config of its own or
// a group's, or a pipeline stage set for it anywhere. Internal.
func (s *Service) SetUp(ctx context.Context, ws string) (bool, error) {
	r, err := s.resolve(ctx, ws)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(Stages, func(st string) bool { return len(r.effective[st].Members) > 0 }), nil
}
