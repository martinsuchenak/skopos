package cmd

import (
	"context"
	"fmt"
	"os"

	"github.com/paularlott/cli"

	"github.com/martinsuchenak/skopos/internal/install"
)

func init() {
	Register(installCmd())
}

func installCmd() *cli.Command {
	return &cli.Command{
		Name:  "install",
		Usage: "Install the skopos MCP server (and steering/skill) into an AI agent's config",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "agent",
				Usage:   "Agent: claude-code, codex, gemini-cli, github-copilot, kiro, opencode, zcode, or all",
				EnvVars: []string{"SKOPOS_INSTALL_AGENT"},
			},
			&cli.StringFlag{
				Name:         "url",
				DefaultValue: install.DefaultURL,
				Usage:        "MCP server URL (override for a remote skopos, e.g. https://skopos.example.com/mcp)",
				EnvVars:      []string{"SKOPOS_MCP_URL"},
			},
			&cli.StringFlag{
				Name:    "api-key",
				Usage:   "API key sent as Authorization: Bearer (env SKOPOS_API_KEY)",
				EnvVars: []string{"SKOPOS_API_KEY"},
			},
			&cli.StringFlag{
				Name:         "profile",
				DefaultValue: "full",
				Usage:        "Install profile: full (code intelligence + coordination: memory, status, heartbeats) or index (code intelligence only — no session ceremony; for benchmark arms and single-purpose agents)",
				EnvVars:      []string{"SKOPOS_INSTALL_PROFILE"},
			},
			&cli.StringFlag{
				Name:    "workflow",
				Usage:   "Client workflow: remote (the hooks and the skopos CLI use this server: its address in ~/.config/skopos, this agent's key in its hooks) or local (per-repo indexing without a server, no client config written). Default: remote for a global install, keeping a client config that already names another server",
				EnvVars: []string{"SKOPOS_INSTALL_WORKFLOW"},
			},
			&cli.StringFlag{
				Name:         "scope",
				DefaultValue: "global",
				Usage:        "Config scope: global (default) or project (writes into the current directory)",
				EnvVars:      []string{"SKOPOS_INSTALL_SCOPE"},
			},
			&cli.BoolFlag{
				Name:  "dry-run",
				Usage: "Print what would change without writing anything",
			},
			&cli.BoolFlag{
				Name:  "hooks",
				Usage: "Install the Claude Code hook suite for claude-code (session briefing, search nudges, memory reminders; default on)",
			},
			&cli.BoolFlag{
				Name:  "no-hooks",
				Usage: "Skip hook installation (MCP + prompt files only)",
			},
		},
		Run: func(ctx context.Context, cmd *cli.Command) error {
			agent := cmd.GetString("agent")
			if agent == "" {
				return fmt.Errorf("--agent is required (one of: claude-code, codex, gemini-cli, github-copilot, kiro, opencode, zcode, all)")
			}
			var hooks *bool
			if cmd.GetBool("no-hooks") {
				hooks = ptrBool(false)
			} else if cmd.GetBool("hooks") {
				hooks = ptrBool(true)
			}
			results, err := install.Install(install.Options{
				Agent:    agent,
				URL:      cmd.GetString("url"),
				APIKey:   cmd.GetString("api-key"),
				Scope:    cmd.GetString("scope"),
				Workflow: cmd.GetString("workflow"),
				Profile:  cmd.GetString("profile"),
				DryRun:   cmd.GetBool("dry-run"),
				Hooks:    hooks,
			})
			if err != nil {
				return err
			}
			for _, r := range results {
				_, _ = fmt.Fprintf(os.Stdout, "=== %s ===\n", r.Agent)
				for _, a := range r.Actions {
					_, _ = fmt.Fprintf(os.Stdout, "  - %s\n", a)
				}
			}
			return nil
		},
	}
}

func ptrBool(b bool) *bool { return &b }
