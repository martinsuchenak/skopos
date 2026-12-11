package cmd

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/martinsuchenak/skopos/internal/audit"
	"github.com/martinsuchenak/skopos/internal/pipeline"
	"github.com/paularlott/cli"
)

// pipelineCmd is `skopos workspace pipeline …` / `skopos group pipeline …`:
// which agents run each stage.
func pipelineCmd(kind string) *cli.Command {
	ownerFlag := &cli.StringFlag{Name: "workspace", Usage: "Workspace ID (default: resolved from this checkout's git remote)"}
	if kind == pipeline.KindGroup {
		ownerFlag = &cli.StringFlag{Name: "group", Usage: "Group name or id"}
	}
	flags := func(extra ...cli.Flag) []cli.Flag { return append(append(keyClientFlags(), ownerFlag), extra...) }
	return &cli.Command{
		Name:  "pipeline",
		Usage: "Which agents run each stage (plan, synthesize, compare, implement, review, qa)",
		Commands: []*cli.Command{
			{
				Name:  "show",
				Usage: "Show the settings (for a workspace: the effective ones, with where each comes from)",
				Flags: flags(),
				Run: func(ctx context.Context, cmd *cli.Command) error {
					v, err := pipelineGet(ctx, cmd, kind)
					if err != nil {
						return err
					}
					printPipeline(v)
					return nil
				},
			},
			{
				Name:  "set",
				Usage: "Set one stage's agents (and decision rule), or the agents default",
				Flags: flags(
					&cli.StringFlag{Name: "stage", Usage: "plan, synthesize, compare, implement, review or qa"},
					&cli.StringFlag{Name: "runners", Usage: "[focus@]runner list, e.g. security@claude,tests@opencode-glm (several only on plan, review, qa)"},
					&cli.StringFlag{Name: "policy", Usage: "review/qa with several agents: any-blocks (default), majority or all-pass"},
					&cli.BoolFlag{Name: "early-exit", Usage: "review/qa: decide as soon as the outcome is certain"},
					&cli.StringFlag{Name: "timeout", Usage: "plan/review/qa with several agents: decide at this deadline (e.g. 45m)"},
					&cli.StringFlag{Name: "agents-default", Usage: "What items without their own switch get: panel, solo or default"},
					&cli.StringFlag{Name: "second-opinion", Usage: "Default runner for second opinions (none to clear)"},
					&cli.StringFlag{Name: "code-index", Usage: "Workspaces: on = idle workers keep the code index fresh, off = they don't"},
					&cli.StringFlag{Name: "needs-stages", Usage: "Stages in which an item's needed labels bind its runs to a labelled worker: plan, implement, review, qa (comma-separated); all = every stage, which is the default"},
					&cli.StringFlag{Name: "watch", Usage: "The watcher (an agent reads a closed item's record and proposes changes): a comma list of close (when an item closes), outcome (also when its pull request's outcome differs from the sign-off) and period (Mondays, over the items closed the week before), off, or none = not set here (a workspace then takes its group's)"},
					&cli.StringFlag{Name: "watch-runner", Usage: "Runner the watcher uses (empty: the first review runner)"},
					&cli.Float64Flag{Name: "watch-budget", Usage: "Dollars a day the automatic watches of a workspace may cost (default 5)"},
				),
				Run: func(ctx context.Context, cmd *cli.Command) error {
					v, err := pipelineGet(ctx, cmd, kind)
					if err != nil {
						return err
					}
					own := v.Own
					if own.Stages == nil {
						own.Stages = map[string]pipeline.StageSetting{}
					}
					stage := strings.ToLower(strings.TrimSpace(cmd.GetString("stage")))
					changed := false
					if stage != "" {
						ms, err := pipeline.ParseMembers(cmd.GetString("runners"))
						if err != nil {
							return fmt.Errorf("--runners: %w", err)
						}
						st := pipeline.StageSetting{Members: ms, Policy: cmd.GetString("policy"), EarlyExit: cmd.GetBool("early-exit")}
						if t := strings.TrimSpace(cmd.GetString("timeout")); t != "" {
							d, err := time.ParseDuration(t)
							if err != nil {
								return fmt.Errorf("--timeout: %w", err)
							}
							st.TimeoutMS = d.Milliseconds()
						}
						own.Stages[stage] = st
						changed = true
					}
					if a := strings.TrimSpace(cmd.GetString("agents-default")); a != "" {
						own.AgentsDefault = a
						changed = true
					}
					if so := strings.TrimSpace(cmd.GetString("second-opinion")); so != "" {
						own.SecondOpinionRunner = so
						changed = true
					}
					switch ci := strings.ToLower(strings.TrimSpace(cmd.GetString("code-index"))); ci {
					case "":
					case "on", "off":
						on := ci == "on"
						own.CodeIndex = &on
						changed = true
					default:
						return fmt.Errorf("--code-index is on or off, not %q", ci)
					}
					if ns := strings.TrimSpace(cmd.GetString("needs-stages")); ns != "" {
						// Checked here too: the server reads an unknown word as
						// an error, but "all" has to become the empty list.
						list, err := pipeline.NormalizeNeedsStages(strings.Split(ns, ","))
						if err != nil {
							return fmt.Errorf("--needs-stages: %w", err)
						}
						own.NeedsStages = list
						changed = true
					}
					switch wm := strings.ToLower(strings.TrimSpace(cmd.GetString("watch"))); wm {
					case "":
					case "none":
						own.Watch = nil
						changed = true
					default:
						if own.Watch == nil {
							own.Watch = &pipeline.WatchSettings{}
						}
						own.Watch.Mode = wm
						changed = true
					}
					if r := strings.TrimSpace(cmd.GetString("watch-runner")); r != "" || cmd.GetFloat64("watch-budget") > 0 {
						if own.Watch == nil {
							return fmt.Errorf("--watch-runner and --watch-budget need the watcher set here: pass --watch close or --watch off")
						}
						if r != "" {
							own.Watch.Runner = r
						}
						if b := cmd.GetFloat64("watch-budget"); b > 0 {
							own.Watch.BudgetUSD = b
						}
						changed = true
					}
					if !changed {
						return fmt.Errorf("nothing to set: pass --stage with --runners, --agents-default, --second-opinion, --code-index, --needs-stages and/or --watch")
					}
					return pipelinePut(ctx, cmd, kind, v.OwnerID, own)
				},
			},
			{
				Name:  "clear",
				Usage: "Clear one stage at this level (a workspace then inherits its group's), or everything",
				Flags: flags(
					&cli.StringFlag{Name: "stage", Usage: "The stage to clear"},
					&cli.BoolFlag{Name: "all", Usage: "Clear every stage and the agents default"},
				),
				Run: func(ctx context.Context, cmd *cli.Command) error {
					v, err := pipelineGet(ctx, cmd, kind)
					if err != nil {
						return err
					}
					own := v.Own
					switch stage := strings.ToLower(strings.TrimSpace(cmd.GetString("stage"))); {
					case cmd.GetBool("all"):
						// Routing only: the code index switch is not routing.
						own = pipeline.Settings{Stages: map[string]pipeline.StageSetting{}, CodeIndex: own.CodeIndex, Watch: own.Watch}
					case stage != "":
						if _, ok := own.Stages[stage]; !ok {
							return fmt.Errorf("%s is not set at this level", stage)
						}
						delete(own.Stages, stage)
					default:
						return fmt.Errorf("pass --stage <stage> or --all")
					}
					return pipelinePut(ctx, cmd, kind, v.OwnerID, own)
				},
			},
			pipelineBriefCmd(kind, flags),
		},
	}
}

func pipelinePath(kind string, cmd *cli.Command) (string, error) {
	if kind == pipeline.KindGroup {
		g := strings.TrimSpace(cmd.GetString("group"))
		if g == "" {
			return "", fmt.Errorf("--group is required")
		}
		return "/api/groups/" + url.PathEscape(g) + "/pipeline", nil
	}
	ws := workspaceOrDefault(cmd.GetString("workspace"))
	if ws == "" {
		return "", fmt.Errorf("--workspace is required (no git remote to resolve it from)")
	}
	return "/api/workspaces/" + url.PathEscape(ws) + "/pipeline", nil
}

func pipelineGet(ctx context.Context, cmd *cli.Command, kind string) (*pipeline.View, error) {
	p, err := pipelinePath(kind, cmd)
	if err != nil {
		return nil, err
	}
	var v pipeline.View
	if err := keysCall(ctx, cmd, http.MethodGet, p, nil, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

func pipelinePut(ctx context.Context, cmd *cli.Command, kind, ownerID string, own pipeline.Settings) error {
	p, err := pipelinePath(kind, cmd)
	if err != nil {
		return err
	}
	body := map[string]any{"stages": own.Stages, "agents_default": own.AgentsDefault,
		"second_opinion_runner": own.SecondOpinionRunner, "needs_stages": own.NeedsStages, "via": audit.ViaCLI}
	// The save replaces the owner's settings: a switch left out of it is
	// cleared, so the code-index switch travels with every save (it was
	// left out, and each `pipeline set` turned the index off).
	if own.CodeIndex != nil {
		body["code_index"] = *own.CodeIndex
	}
	if own.Watch != nil {
		body["watch"] = own.Watch
	}
	var v pipeline.View
	if err := keysCall(ctx, cmd, http.MethodPut, p, body, &v); err != nil {
		return err
	}
	fmt.Printf("saved %s %s\n", kind, ownerID)
	printPipeline(&v)
	return nil
}

// printPipeline: one line per stage. A workspace shows its effective
// routing with the source; a group shows its own settings.
func printPipeline(v *pipeline.View) {
	for _, stage := range pipeline.Stages {
		var st pipeline.StageSetting
		source := ""
		if v.OwnerKind == pipeline.KindWorkspace {
			e, ok := v.Effective[stage]
			if !ok {
				fmt.Printf("%-11s —\n", stage)
				continue
			}
			st, source = e.StageSetting, e.Source
		} else {
			own, ok := v.Own.Stages[stage]
			if !ok {
				fmt.Printf("%-11s —\n", stage)
				continue
			}
			st = own
		}
		line := fmt.Sprintf("%-11s %s", stage, pipeline.FormatMembers(st.Members))
		var extra []string
		if st.Policy != "" {
			extra = append(extra, st.Policy)
		}
		if st.EarlyExit {
			extra = append(extra, "early exit")
		}
		if st.TimeoutMS > 0 {
			extra = append(extra, "timeout "+(time.Duration(st.TimeoutMS)*time.Millisecond).String())
		}
		if len(extra) > 0 {
			line += "  (" + strings.Join(extra, ", ") + ")"
		}
		if source != "" && source != pipeline.KindWorkspace {
			line += "  ← " + strings.Replace(source, "group:", "group ", 1)
		}
		fmt.Println(line)
	}
	agents, source := v.Own.AgentsDefault, ""
	if v.OwnerKind == pipeline.KindWorkspace {
		agents, source = v.EffectiveAgentsDefault, v.AgentsDefaultSource
	}
	if agents == "" {
		agents = "panel (default)"
	}
	line := "agents default: " + agents
	if source != "" && source != pipeline.KindWorkspace {
		line += "  ← " + strings.Replace(source, "group:", "group ", 1)
	}
	fmt.Println(line)
	second, secondSource := v.Own.SecondOpinionRunner, ""
	if v.OwnerKind == pipeline.KindWorkspace {
		second, secondSource = v.EffectiveSecondOpinionRunner, v.SecondOpinionSource
	}
	if second == "" {
		second = "— (name one with each request)"
	}
	line = "second opinion: " + second
	if secondSource != "" && secondSource != pipeline.KindWorkspace {
		line += "  ← " + strings.Replace(secondSource, "group:", "group ", 1)
	}
	fmt.Println(line)
	needs, needsSource := v.Own.NeedsStages, ""
	if v.OwnerKind == pipeline.KindWorkspace {
		needs, needsSource = v.EffectiveNeedsStages, v.NeedsStagesSource
	}
	line = "an item's labels bind: every stage (default)"
	if len(needs) > 0 {
		line = "an item's labels bind: " + strings.Join(needs, ", ")
	}
	if needsSource != "" && needsSource != pipeline.KindWorkspace {
		line += "  ← " + strings.Replace(needsSource, "group:", "group ", 1)
	}
	fmt.Println(line)
	if v.OwnerKind == pipeline.KindWorkspace {
		state := "off"
		if v.Own.CodeIndex != nil && *v.Own.CodeIndex {
			state = "on"
		}
		able := "no worker can fetch this repo now"
		if len(v.IndexableBy) > 0 {
			able = "can index: " + strings.Join(v.IndexableBy, ", ")
		}
		fmt.Printf("code index: %s  (%s)\n", state, able)
	}
	for _, c := range v.Conflicts {
		fmt.Println("conflict: " + c)
	}
	if len(v.UnknownRunners) > 0 {
		fmt.Printf("warning: no worker serving this workspace offers %s yet; those runs will wait\n", strings.Join(v.UnknownRunners, ", "))
	}
}
