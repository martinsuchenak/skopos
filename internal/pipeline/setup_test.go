package pipeline

import (
	"strings"
	"testing"
)

func runner(name, provider string, stages ...string) SetupRunner {
	r := SetupRunner{Name: name, Provider: provider, Stages: map[string]bool{}}
	for _, s := range stages {
		r.Stages[s] = true
	}
	return r
}

func choices(p SetupProposal) map[string]string {
	out := map[string]string{}
	for _, c := range p.Choices {
		switch {
		case strings.HasPrefix(c.Name, "stages."):
			st := strings.TrimPrefix(c.Name, "stages.")
			out[c.Name] = c.Settings.Stages[st].Members[0].Runner
		case c.Name == "second_opinion_runner":
			out[c.Name] = c.Settings.SecondOpinionRunner
		case c.Name == "code_index":
			out[c.Name] = "on"
		}
		if c.Why == "" {
			out["missing why"] = c.Name
		}
	}
	return out
}

func TestProposeSetup(t *testing.T) {
	all := []string{"plan", "implement", "review", "qa", "second_opinion"}
	// Review goes to another provider; QA follows the reviewer only when
	// the repository has something to test with; a third provider gives
	// the second opinion.
	got := choices(ProposeSetup(SetupInput{
		Runners: []SetupRunner{
			runner("claude", "anthropic", all...),
			runner("codex", "openai", "plan", "review", "qa", "second_opinion"), // read-only: cannot implement
			runner("glm", "zhipu", all...),
		},
		Testing:   []string{"playwright.config.ts configures an end-to-end tool"},
		Indexable: true,
	}))
	want := map[string]string{"stages.implement": "claude", "stages.plan": "claude", "stages.review": "codex", "stages.qa": "codex", "second_opinion_runner": "glm", "code_index": "on"}
	if len(got) != len(want) {
		t.Fatalf("choices: %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %q, want %q (%v)", k, got[k], v, got)
		}
	}

	// One provider only: it does everything; QA off without tests; no
	// second opinion; no index without a worker that keeps one.
	p := ProposeSetup(SetupInput{Runners: []SetupRunner{runner("claude", "anthropic", all...)}})
	got = choices(p)
	if got["stages.review"] != "claude" || got["stages.qa"] != "" || got["second_opinion_runner"] != "" || got["code_index"] != "" {
		t.Fatalf("one provider: %v", got)
	}
	if !strings.Contains(strings.Join(p.Notes, " "), "QA is left off") {
		t.Fatalf("notes: %v", p.Notes)
	}

	// A policy that allows implementing to nobody here: said, and nothing
	// chosen for it.
	p = ProposeSetup(SetupInput{Runners: []SetupRunner{runner("codex", "openai", "plan", "review")}})
	got = choices(p)
	if got["stages.implement"] != "" || got["stages.plan"] != "codex" || !strings.Contains(strings.Join(p.Notes, " "), "No runner may implement") {
		t.Fatalf("nothing implements: %v %v", got, p.Notes)
	}

	// No worker reports runners: nothing to choose from.
	if p := ProposeSetup(SetupInput{}); len(p.Choices) != 0 || len(p.Notes) != 1 {
		t.Fatalf("no runners: %+v", p)
	}
}
