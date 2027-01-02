package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/martinsuchenak/skopos/internal/srvurl"
	"github.com/martinsuchenak/skopos/internal/worker"
	"github.com/paularlott/cli"
)

func init() {
	Register(workerCmd())
}

// workerCmd is `skopos worker`: the execution plane as a subcommand of the
// same binary (the nomad/consul one-binary pattern). Deployment-agnostic —
// systemd, a container entrypoint, or Nomad all work; it needs only skopos
// over HTTP, a local clone per repo, and the agent CLIs on the host.
// Invoked bare it runs the daemon; `worker init/install/uninstall` manage
// the config and the launchd/systemd service.
func workerCmd() *cli.Command {
	return &cli.Command{
		Name:  "worker",
		Usage: "Run the execution worker: claim run stages from skopos and execute them (long-running daemon)",
		Flags: []cli.Flag{
			// No ConfigPath on these two (review N1): the CLI library cannot
			// tell a config value from an explicit flag, which made the
			// config silently beat the env file. The command resolves
			// flag -> environment (incl. the env file) -> [client] itself.
			&cli.StringFlag{Name: "server-url", DefaultValue: "http://localhost:8080", Usage: "Skopos server URL (also read from [client] as the last fallback)", EnvVars: []string{"SKOPOS_SERVER_URL"}},
			&cli.StringFlag{Name: "api-key", Usage: "Skopos API key, worker scope (also read from [client] as the last fallback)", EnvVars: []string{"SKOPOS_API_KEY"}},
			&cli.StringFlag{Name: "agent-key", Usage: "MCP-only key agent runs reach skopos with (skopos key create --preset agent); unset = runs get no skopos tools", EnvVars: []string{"SKOPOS_AGENT_KEY"}},
			&cli.StringFlag{Name: "worker-id", Usage: "Worker identity (defaults to worker-<hostname>)", EnvVars: []string{"SKOPOS_WORKER_ID"}},
			&cli.StringFlag{Name: "state-dir", Usage: "Worktrees, logs and session state", EnvVars: []string{"SKOPOS_WORKER_STATE"}, DefaultValue: defaultStateDir},
			&cli.StringSliceFlag{Name: "workspace", Usage: "Workspace ID this worker serves (repeatable; must have a local clone configured)"},
			&cli.StringFlag{Name: "env-file", Usage: "KEY=VALUE file loaded before the config (secrets for service installs; real env wins)", EnvVars: []string{"SKOPOS_WORKER_ENV"}},
		},
		Commands: []*cli.Command{
			workerInitCmd(),
			workerRunnerCmd(),
			workerInstallCmd(),
			workerCheckCmd(),
			workerPauseCmd(),
			workerResumeCmd(),
			workerLabelCmd(),
			workerUninstallCmd(),
		},
		Run: func(ctx context.Context, cmd *cli.Command) error {
			// The env file loads FIRST (review H1): flag env vars were
			// resolved at parse time, so anything it provides must be
			// picked up explicitly below, flag → environment → config.
			shell := readShellEnv()
			fileKeys, warnings, err := loadWorkerEnvFile(workerEnvFileFlag(cmd))
			if err != nil {
				return err
			}
			// The env file may name the DNS server for srv+ URLs.
			if err := srvurl.SetDNSServer(resolveWorkerSetting(cmd.GetString("dns-server"), "SKOPOS_DNS_SERVER", "")); err != nil {
				return err
			}
			cfgPath := findWorkerConfigFile(cmd)
			clientCfg, err := readClientSection(cfgPath)
			if err != nil {
				return err
			}
			home, _ := os.UserHomeDir()
			serverURL := resolveClientSetting(cmd.GetString("server-url"), "SKOPOS_SERVER_URL", "http://localhost:8080", clientCfg.ServerURL)
			key, foreignKey := workerKey(cmd.GetString("api-key"), serverURL, clientCfg, fileKeys)
			if stdinIsTerminal() {
				if n := shell.shellNote(workerEnvFileFlag(cmd), clientCfg, serverURL, key, "skopos worker"+configArg(cfgPath)); n != "" {
					_, _ = fmt.Fprintln(os.Stderr, "WARNING: "+n)
				}
			}
			if key == "" {
				// A server on this machine without authentication takes no
				// key. One that is not up yet may be such a server (both
				// start at boot), so only one that asks for a key is a
				// reason to stop.
				open, oerr := serverOpen(ctx, expandTilde(serverURL, home))
				switch {
				case oerr != nil:
					warnings = append(warnings, fmt.Sprintf("no API key, which only a server without authentication accepts, and %s can't be asked yet: %v", serverURL, oerr))
				case !open:
					why := ""
					if foreignKey {
						why = ", and " + foreignKeyNote(clientCfg)
					}
					return fmt.Errorf("--api-key or SKOPOS_API_KEY is required: %s asks for a key%s (mint a worker-scoped one: skopos key create --name <host> --workspace <id> --worker)", serverURL, why)
				}
			}
			cfg := &worker.Config{
				ID:         resolveWorkerSetting(cmd.GetString("worker-id"), "SKOPOS_WORKER_ID", ""),
				StateDir:   resolveWorkerSetting(cmd.GetString("state-dir"), "SKOPOS_WORKER_STATE", defaultStateDir),
				Workspaces: cmd.GetStringSlice("workspace"),
			}
			// Flags carry the minimum; the TOML [worker] section (repos,
			// accounts, timeouts, MCP deny) rides on top when present.
			// StateDir stays unexpanded here so the config comparison sees
			// the flag default — Default() expands ~ for everything (H2).
			if err := loadWorkerConfigFile(cfg, cfgPath); err != nil {
				return err
			}
			if err := cfg.Default(home); err != nil {
				return err
			}
			if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
				return err
			}
			// What a kit's sandboxed commands may not read: this worker's
			// own env file and config.
			cfg.SetSecretFiles(workerEnvFileFlag(cmd), cfgPath)

			// The log output (--log-output-url): the worker's own lines and
			// every run's log go there too. Read through the env file, like
			// the keys.
			logOut := logOutputFrom(cmd, resolveWorkerSetting)
			ship, err := openLogOutput(logOut)
			if err != nil {
				return err
			}
			defer closeLogOutput(ship)
			out, _ := logWriter(ship, "json")
			log := slog.New(slog.NewJSONHandler(out, nil)).With("worker", cfg.ID)
			for _, warn := range append(warnings, cfg.AccountWarnings()...) {
				log.Warn(warn)
			}
			// Not a reason to stop: the worker may have run this way for long
			// (see workerKey). `worker check` and `worker install` refuse it.
			if foreignKey && key != "" {
				log.Error("the worker has no key of its own: "+foreignKeyNote(clientCfg)+", and is sent there all the same. Set SKOPOS_API_KEY in skopos-worker.env", "server", serverURL)
			}
			for _, warn := range cfg.WrapperWarnings() {
				log.Warn(warn)
			}
			client := worker.NewClient(expandTilde(serverURL, home), key)
			client.SetPollInterval(cfg.PollEvery)
			w := worker.New(cfg, client, log)
			// Env-file values never reach agent runs (review low): the
			// scrubber drops every key the file provided.
			w.SetEnvFileKeys(fileKeys)
			// Run logs never carry the worker's own credentials.
			w.AddSecrets(key, resolveWorkerSetting(cmd.GetString("agent-key"), "SKOPOS_AGENT_KEY", ""))
			w.AddSecrets(logOut.secrets()...)
			if ship != nil {
				w.SetLogOutput(ship)
				log.Info("logs also go to the log output", "format", logOut.Format, "stream", logOut.Stream)
			}

			// Fail closed: every runner the accounts feed must be usable with
			// its lockdown (e.g. claude's flags) — a CLI that can't would fail
			// every run, so refuse to start instead.
			if problems := cfg.CheckRunners(ctx, ""); len(problems) > 0 {
				return fmt.Errorf("agent runners not ready: %s", strings.Join(problems, "; "))
			}
			// An account that was never logged in fails its first run. Not
			// a reason to stop: a worker that upgraded itself with a file the
			// release before accepted would never come back. `worker check`
			// and `worker install` refuse it.
			for _, p := range cfg.LoginProblems() {
				log.Error("account login: " + p)
			}
			// What the worker tells the server about its runners decides
			// which runs the policy lets it take, so it must be true. A
			// config whose facts would not be (a proxy in an account's env,
			// accounts of one runner on different models or providers, a
			// declared provider the endpoint contradicts) reports none: the
			// worker then takes runs only where no runner policy applies,
			// as a release before runner facts did. Not a reason to stop —
			// a worker that upgraded itself with a file the release before
			// accepted would never come back. `worker check` and `worker
			// install` refuse such a file.
			if problems := cfg.FactProblems(); len(problems) > 0 {
				for _, p := range problems {
					log.Error("runner facts: " + p)
				}
				log.Error("this worker reports no runner facts until that is fixed: it takes runs only for workspaces without a runner policy")
				w.WithholdFacts(problems)
			} else {
				for _, f := range cfg.RunnerFacts() {
					log.Info("runner", "name", f.Name, "kind", f.Kind, "provider", f.Provider, "endpoint", f.Endpoint, "model", f.Model)
				}
			}
			// What contains a run here (a policy rule may require it).
			for ws, facts := range cfg.ExecutorFacts() {
				log.Info("executors", "workspace", ws, "runs_in", worker.DescribeExecutors(facts))
			}
			for _, note := range cfg.ExecutorNotes() {
				log.Warn(note)
			}
			// The worker's own key must not be able to change policy or
			// configuration (the admin permission).
			keyWarnings, err := worker.CheckWorkerKey(ctx, expandTilde(serverURL, home), key)
			if err != nil {
				return err
			}
			for _, warn := range keyWarnings {
				log.Warn(warn)
			}
			// Agent runs reach skopos (the code index, the blackboard, their
			// plan) with their run's own token, which the server mints at
			// the claim. The agent key is the fallback for a server from
			// before run tokens — refused unless it is MCP-only, so an agent
			// never holds the REST API the worker key can use.
			if agentKey := resolveWorkerSetting(cmd.GetString("agent-key"), "SKOPOS_AGENT_KEY", ""); agentKey != "" {
				base := expandTilde(serverURL, home)
				if err := worker.CheckAgentKey(ctx, base, agentKey); err != nil {
					return err
				}
				path, err := worker.WriteAgentMCPConfig(cfg.StateDir, base, agentKey, cfg.MCPConfig)
				if err != nil {
					return err
				}
				var refresh func() error
				if srvurl.IsSRV(base) {
					refresh = func() error {
						_, err := worker.WriteAgentMCPConfig(cfg.StateDir, base, agentKey, cfg.MCPConfig)
						return err
					}
				}
				w.EnableAgentMCP(path, refresh)
				log.Info("agent runs get the skopos MCP tools (their run token, or this agent key on a server that issues none)", "mcp_config", path)
			} else {
				log.Info("no agent key: agent runs get the skopos tools from their run token (a server before run tokens gives them none)")
			}
			runCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			log.Info("worker starting", "workspaces", cfg.Workspaces, "runners", cfg.Runners, "state", cfg.StateDir)
			// A cancelled context is a clean stop (SIGTERM from the service
			// manager) — exit 0 so Restart=on-failure stays quiet.
			loopErr := w.Loop(runCtx)
			// Goodbye: presence shows the worker offline at once instead of
			// after its silence window (best effort; a crash skips it).
			byeCtx, cancelBye := context.WithTimeout(context.Background(), 5*time.Second)
			if err := client.Offline(byeCtx, cfg.ID); err != nil {
				log.Warn("could not mark the worker offline", "err", err)
			}
			cancelBye()
			if errors.Is(loopErr, worker.ErrRestartForUpgrade) {
				// The binary was replaced: the service manager (systemd
				// Restart=on-failure, launchd KeepAlive, a supervisor loop)
				// starts the new one.
				log.Info("restarting on the upgraded binary", "exit_code", worker.ExitUpgrade)
				closeLogOutput(ship) // os.Exit skips the deferred close
				os.Exit(worker.ExitUpgrade)
			}
			if loopErr != nil && !errors.Is(loopErr, context.Canceled) {
				return loopErr
			}
			return nil
		},
	}
}

// resolveWorkerSetting picks the flag value when one was given explicitly,
// else the environment (which now includes the env file), else the flag's
// default. Flag values equal to the default cannot be distinguished from
// unset — an explicit flag matching the default loses to the environment,
// which is the safe direction (nobody types the default on purpose).
func resolveWorkerSetting(flagVal, envName, flagDefault string) string {
	if flagVal != "" && flagVal != flagDefault {
		return flagVal
	}
	if v := os.Getenv(envName); v != "" {
		return v
	}
	if flagVal != "" {
		return flagVal
	}
	return flagDefault
}

// workerEnvFileFlag resolves the env file: an explicit --env-file, else the
// skopos-worker.env next to the config when it exists (the service installs
// never embed secrets in the unit/plist — the daemon pulls them in itself).
func workerEnvFileFlag(cmd *cli.Command) string {
	return defaultWorkerEnvFile(findWorkerConfigFile(cmd), cmd.GetString("env-file"))
}

// defaultWorkerEnvFile is the shared lookup for the daemon, check and
// install (review N1 low: a custom --env-file must not make them disagree).
func defaultWorkerEnvFile(configPath, explicit string) string {
	if explicit != "" {
		return explicit
	}
	p := filepath.Join(filepath.Dir(configPath), "skopos-worker.env")
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return ""
}

// readClientSection reads [client] from the config file (the last fallback
// for the server URL and API key).
func readClientSection(configPath string) (clientConfig, error) {
	var out clientConfig
	var file struct {
		Client struct {
			ServerURL string `toml:"server_url"`
			APIKey    string `toml:"api_key"`
		}
	}
	if _, err := toml.DecodeFile(configPath, &file); err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return out, fmt.Errorf("parsing %s: %w", configPath, err)
	}
	out.ServerURL, out.APIKey = file.Client.ServerURL, file.Client.APIKey
	return out, nil
}

// resolveClientSetting is the ONE precedence chain for settings that can
// also come from [client]: explicit flag, then environment (which includes
// the env file by the time this runs), then the config, then the default.
func resolveClientSetting(flagVal, envName, flagDefault, cfgVal string) string {
	if flagVal != "" && flagVal != flagDefault {
		return flagVal
	}
	if v := os.Getenv(envName); v != "" {
		return v
	}
	if cfgVal != "" {
		return cfgVal
	}
	if flagVal != "" {
		return flagVal
	}
	return flagDefault
}

// loadWorkerEnvFile applies KEY=VALUE lines via os.Setenv for keys not
// already set — the real environment always wins. It accepts the usual
// dotenv forms (quoted values, `export` prefixes, spaces around `=`) and
// returns the keys it set (the scrubber drops them from agent runs) plus
// warnings (a group/world-readable file holds secrets). A line with no value
// gives way to a later one that has a value.
func loadWorkerEnvFile(path string) (keys []string, warnings []string, err error) {
	if path == "" {
		return nil, nil, nil
	}
	vars, err := readEnvFile(path)
	if err != nil {
		return nil, nil, err
	}
	if st, serr := os.Stat(path); serr == nil && st.Mode().Perm()&0o077 != 0 {
		warnings = append(warnings, fmt.Sprintf("%s is group/world readable (chmod 600 %s) — it holds secrets", path, path))
	}
	for _, kv := range vars {
		k, v := kv[0], kv[1]
		if cur, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
			keys = append(keys, k)
		} else if cur == "" && slices.Contains(keys, k) {
			_ = os.Setenv(k, v)
		}
	}
	return keys, warnings, nil
}

// readEnvFile is the file's KEY=VALUE lines, in order.
func readEnvFile(path string) ([][2]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading env file: %w", err)
	}
	var vars [][2]string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("%s: not KEY=VALUE: %q", path, line)
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			v = v[1 : len(v)-1]
		}
		vars = append(vars, [2]string{k, v})
	}
	return vars, nil
}

func expandTilde(p, home string) string {
	if len(p) > 1 && p[0] == '~' {
		return filepath.Join(home, p[1:])
	}
	return p
}

// loadWorkerConfigFile reads the optional [worker] TOML section and makes
// it the config, with the flags (already in cfg) on top where they were
// given. Missing file/section is fine — the flags carry the minimum.
// Whole-section, not a field whitelist: the whitelist silently dropped
// every field added later (profiles, runner_config, mcp_config — found by
// the end-to-end run: `worker check` accepted a config the daemon then
// refused), and `worker check` reads the section whole too.
func loadWorkerConfigFile(cfg *worker.Config, path string) error {
	if path == "" {
		path = "skopos-config.toml"
	}
	if _, err := os.Stat(path); err != nil {
		return nil // absent config: flags only
	}
	var file struct {
		Worker *worker.Config `toml:"worker"`
	}
	if _, err := toml.DecodeFile(path, &file); err != nil {
		return fmt.Errorf("parsing %s: %w", path, err)
	}
	if file.Worker == nil {
		return nil
	}
	merged := *file.Worker
	// Flags win where given (precedence: flags > environment > env file >
	// config). StateDir's flag default cannot be told from "unset", so only
	// a non-default flag value overrides the file.
	if cfg.ID != "" {
		merged.ID = cfg.ID
	}
	if cfg.StateDir != "" && (cfg.StateDir != defaultStateDir || merged.StateDir == "") {
		merged.StateDir = cfg.StateDir
	}
	if len(cfg.Workspaces) > 0 {
		merged.Workspaces = cfg.Workspaces
	}
	*cfg = merged
	return nil
}

const defaultStateDir = "~/.local/state/skopos-worker"
