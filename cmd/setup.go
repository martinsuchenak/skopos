package cmd

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/martinsuchenak/skopos/internal/codeindex"
	"github.com/martinsuchenak/skopos/internal/codeindex/parse"
	"github.com/martinsuchenak/skopos/internal/install"
	"github.com/paularlott/cli"
)

func init() {
	Register(setupCmd())
}

const configFileName = "skopos-config.toml"

func setupCmd() *cli.Command {
	return &cli.Command{
		Name:  "setup",
		Usage: "Interactive setup: choose a local-only or remote workflow, configure it, and index your first repo",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:  "global",
				Usage: "Write the client config to ~/.config/skopos instead of this repo (applies to every checkout)",
			},
		},
		Run: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.GetBool("global") {
				home, err := os.UserHomeDir()
				if err != nil {
					return err
				}
				return runSetup(ctx, bufio.NewReader(os.Stdin), filepath.Join(home, ".config", "skopos"))
			}
			return runSetup(ctx, bufio.NewReader(os.Stdin), filepath.Dir(configFileFor(cmd)))
		},
	}
}

// GlobalConfigPath returns ~/.config/skopos (the search-path fallback used
// when no repo-local skopos-config.toml exists).
func GlobalConfigPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "skopos")
}

// configFileFor resolves the config path the same way the CLI does.
func configFileFor(cmd *cli.Command) string {
	if p := cmd.GetString("config"); p != "" {
		return p
	}
	return configFileName
}

// findConfigFile is configFileFor for a command that reads a config that is
// already there: the file --config names, else skopos-config.toml here, else
// in ~/.config/skopos, where the installer puts a worker's and
// `skopos install` the client's. The same order main.go reads flags from.
func findConfigFile(cmd *cli.Command) string {
	return findConfig(configFileFor(cmd))
}

func findConfig(cfgPath string) string {
	if !fileExists(cfgPath) && !filepath.IsAbs(cfgPath) {
		if global := filepath.Join(GlobalConfigPath(), cfgPath); fileExists(global) {
			return global
		}
	}
	return cfgPath
}

// setupOut is the output sink (an io.Writer, swapped in tests).
var setupOut io.Writer = os.Stdout

func setupPrint(format string, args ...any) {
	_, _ = fmt.Fprintf(setupOut, format, args...)
}

// runSetup drives the wizard. configDir is where skopos-config.toml lives.
func runSetup(ctx context.Context, in *bufio.Reader, configDir string) error {
	setupPrint(`skopos setup
============
This configures skopos for how you work: code index access, and optionally
running the server (dashboard + MCP for agents).

  1) Local only    — index into .skopos/indexes in this repo, no server needed
                     (CLI queries only: no MCP, no semantic search)
  2) Remote        — push to and query a skopos server (URL + API key)
  3) Run server    — write an annotated skopos-config.toml for running
                     'skopos serve' here (dashboard, REST, and MCP for agents)

`)

	mode := prompt(in, "Choose a workflow [1-3]", "1")
	switch strings.TrimSpace(mode) {
	case "2":
		return setupRemote(ctx, in, configDir)
	case "3":
		return setupServer(in, configDir)
	default:
		return setupLocal(ctx, in)
	}
}

// setupServer writes an annotated full config template for running
// 'skopos serve' on this machine (absorbed from the former 'skopos init').
func setupServer(in *bufio.Reader, configDir string) error {
	cfgPath := configFileName
	if configDir != "" {
		cfgPath = filepath.Join(configDir, configFileName)
	}
	if _, err := os.Stat(cfgPath); err == nil {
		setupPrint("skopos-config.toml already exists — leaving it untouched (%s)\n", cfgPath)
		setupPrint("Edit it directly, or review the annotated template in skopos-config.example.toml.\n")
		return nil
	}

	wsID := workspaceOrDefault("")
	if wsID != "" {
		setupPrint("Workspace for this directory: %s (pass --workspace to CLI commands)\n", wsID)
	}

	// Mirrors skopos-config.example.toml: every flag with a ConfigPath is
	// represented so the generated file is a complete starting point.
	defaultConfig := `# skopos configuration. All keys are optional; flags and env vars
# (SERVER_HOST, SERVER_PORT, DATABASE_PATH, SKOPOS_API_KEY, ...) override them.

[server]
# Loopback by default. Set "0.0.0.0" to expose the server on all interfaces
# (make sure to set an auth.api_key when doing so).
host = "127.0.0.1"
port = 8080

[database]
# Default: ~/.local/share/skopos/skopos.db, the same from whichever directory
# the server is started in (an existing ./skopos.db is used first).
# path = "/var/lib/skopos/skopos.db"

[auth]
# API key; when set, required by every endpoint (REST, MCP, SSE). Empty disables
# authentication and is only allowed on loopback binds unless the server is
# started with --insecure-no-api-key.
api_key = ""

[health]
# Minutes before an active agent is marked stuck (0 disables the checker).
stuck_threshold_minutes = 15

[cleanup]
# Days to retain data before automatic cleanup (0 disables the cleanup worker).
retention_days = 30
# Days a done or discarded item (with its plan) is kept after it closed, and
# the logs of its runs (0 keeps them).
items_days = 400
run_logs_days = 120

[codeindex]
# Directory for per-workspace code index databases. Default: next to the
# database in ~/.local/share/skopos.
# dir = "/var/lib/skopos/indexes"

[log]
level = "info"
format = "text"
`
	// The operator may paste a real auth.api_key into this file, so it must
	// be owner-only from creation.
	if err := os.WriteFile(cfgPath, []byte(defaultConfig), 0o600); err != nil {
		return fmt.Errorf("writing config file: %w", err)
	}
	if err := os.Chmod(cfgPath, 0o600); err != nil {
		return fmt.Errorf("setting config file permissions: %w", err)
	}
	setupPrint("Wrote %s (0600). Start the server from this directory:\n", cfgPath)
	setupPrint("  skopos serve\n")
	setupPrint("\nThen connect your agent (claude-code, codex, gemini-cli, github-copilot, kiro, opencode, zcode):\n")
	setupPrint("  skopos install --agent claude-code\n")
	setupPrint("(set auth.api_key only to reach the server from other machines; then add --api-key <key> here)\n")
	setupPrint("Dashboard: http://127.0.0.1:8080\n")
	return nil
}

func setupLocal(ctx context.Context, in *bufio.Reader) error {
	workspace := workspaceOrDefault("")
	if workspace == "" {
		workspace = prompt(in, "Workspace ID for this repo (e.g. github.com/you/repo)", "")
		if workspace == "" {
			return fmt.Errorf("a workspace ID is required (run inside a git repo or provide one)")
		}
	} else {
		setupPrint("Workspace: %s (from the git remote)\n", workspace)
		if alt := prompt(in, "Override", ""); alt != "" {
			workspace = alt
		}
	}

	dir := prompt(in, "Local index directory", ".skopos/indexes")
	store, err := codeindex.NewStore(dir)
	if err != nil {
		return err
	}
	defer store.Close()

	setupPrint("Indexing current directory...\n")
	results, head, err := codeindex.BuildWithCache(ctx, parse.NewExtractor(), ".", "", nil, store.AsBuildCache(workspace))
	if err != nil {
		return err
	}
	branch := gitBranch(".")
	if branch == "" {
		branch = "main"
	}
	host, _ := os.Hostname()
	if err := codeindex.CommitLocal(store, workspace, branch, "local-setup:"+host, results, head); err != nil {
		return err
	}
	symbols := 0
	for _, r := range results {
		symbols += len(r.Symbols)
	}
	setupPrint("\nDone. Indexed %d files (%d symbols) into %s for %s@%s.\n", len(results), symbols, dir, workspace, branch)
	if _, err := os.Stat(".git"); err == nil {
		setupPrint("Tip: add %s to .gitignore — it is a rebuildable local artifact.\n", dir)
	}
	setupPrint("\n")
	printLocalExamples()
	return nil
}

func setupRemote(ctx context.Context, in *bufio.Reader, configDir string) error {
	serverURL := ""
	for {
		serverURL = strings.TrimRight(prompt(in, "skopos server URL", "http://localhost:8080"), "/")
		if serverURL == "" {
			continue
		}
		if err := checkServerAlive(ctx, serverURL); err != nil {
			setupPrint("  cannot reach the server: %v\n", err)
			again, ended := promptEnd(in, "Try again? [Y/n]", "y")
			if ended || strings.EqualFold(again, "n") {
				return fmt.Errorf("no skopos server at %s: start one with skopos serve, then run skopos setup again", serverURL)
			}
			continue
		}
		break
	}

	apiKey := ""
	for {
		var ended bool
		apiKey, ended = promptEnd(in, "API key (empty if the server runs without auth)", "")
		code, err := checkServerAuth(ctx, serverURL, apiKey)
		if ended && (err != nil || code == http.StatusUnauthorized) {
			return fmt.Errorf("the server at %s needs an API key", serverURL)
		}
		if err != nil {
			setupPrint("  auth check failed: %v\n", err)
			continue
		}
		switch code {
		case http.StatusOK:
			setupPrint("  connection OK%s\n", authNote(apiKey))
		case http.StatusUnauthorized:
			setupPrint("  the server rejected this key\n")
			continue
		}
		break
	}

	// Persist [client] into skopos-config.toml (creating the file if needed).
	cfgPath := filepath.Join(configDir, configFileName)
	if configDir == "" {
		cfgPath = configFileName
	}
	if err := writeClientConfig(cfgPath, serverURL, apiKey); err != nil {
		return err
	}
	setupPrint("Saved %s (server URL and API key; flags and SKOPOS_* env vars still override)\n", cfgPath)
	if _, err := os.Stat(".git"); err == nil {
		setupPrint("Tip: add %s to .gitignore — it holds the API key.\n", filepath.Base(cfgPath))
	}

	// Offer to index the current directory.
	if strings.HasPrefix(strings.ToLower(prompt(in, "\nIndex the current directory now? [y/N]", "n")), "y") {
		workspace := workspaceOrDefault("")
		if workspace == "" {
			workspace = prompt(in, "Workspace ID for this repo", "")
			if workspace == "" {
				return fmt.Errorf("a workspace ID is required (run inside a git repo or provide one)")
			}
		}
		branch := gitBranch(".")
		if branch == "" {
			branch = "main"
		}
		uploaded, total, err := PushToServer(ctx, serverURL, apiKey, workspace, branch, ".")
		if err != nil {
			return err
		}
		setupPrint("Pushed %d files (%d uploaded) for %s@%s.\n", total, uploaded, workspace, branch)
	}

	setupPrint("\n")
	printRemoteExamples(serverURL)
	setupPrint("\nAgents: 'skopos install --agent claude-code --url %s/mcp", serverURL)
	if apiKey != "" {
		setupPrint(" --api-key <key>")
	}
	setupPrint("' connects Claude Code to this server (--agent takes the others too).\n")
	return nil
}

func authNote(apiKey string) string {
	if apiKey == "" {
		return " (server runs without authentication)"
	}
	return ""
}

// checkServerAlive verifies something skopos-like answers at /health.
func checkServerAlive(ctx context.Context, serverURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, serverURL+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("/health returned %s", resp.Status)
	}
	return nil
}

// checkServerAuth verifies the key against an auth-protected endpoint.
func checkServerAuth(ctx context.Context, serverURL, apiKey string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, serverURL+"/api/sessions", nil)
	if err != nil {
		return 0, err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, nil
}

// writeClientConfig creates or updates the [client] section, preserving the
// rest of the file. New files are owner-only (they may hold an API key).
func writeClientConfig(path, serverURL, apiKey string) error {
	return install.WriteClientConfig(path, serverURL, apiKey)
}

func prompt(in *bufio.Reader, label, def string) string {
	answer, _ := promptEnd(in, label, def)
	return answer
}

// promptEnd is prompt that also reports that the input has ended (a script's
// answers ran out, or stdin is closed): a question in a loop must stop then,
// since its default would answer it for ever.
func promptEnd(in *bufio.Reader, label, def string) (answer string, ended bool) {
	if def != "" {
		setupPrint("%s [%s]: ", label, def)
	} else {
		setupPrint("%s: ", label)
	}
	line, err := in.ReadString('\n')
	line = strings.TrimRight(line, "\r\n")
	if err != nil && line == "" {
		return def, true
	}
	if strings.TrimSpace(line) == "" {
		return def, false
	}
	return strings.TrimSpace(line), false
}

func printLocalExamples() {
	setupPrint("Example commands (from this repo):\n\n" +
		"  skopos search <query>          # symbol search (camelCase-aware)\n" +
		"  skopos who-calls <name>        # call sites\n" +
		"  skopos impact <name>           # what a change affects\n" +
		"  skopos outline <file>          # a file's definitions\n" +
		"  skopos index status            # what's indexed\n\n" +
		"Re-run 'skopos index build' after pulling changes to refresh the index.\n" +
		"See docs/guides/local.md for the full walkthrough.\n")
}

func printRemoteExamples(serverURL string) {
	setupPrint(`Example commands (configured against %s):

  skopos index push              # from any checkout of a repo
  skopos search <query>          # queries the central index
  skopos index refresh --wait    # server re-indexes a registered repo
  skopos index status            # indexed branches

See docs/guides/remote.md for the full walkthrough.
`, serverURL)
}
