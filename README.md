# skopos

A coordination dashboard for AI coding agents — shared memory (blackboard), plans with dependencies, an inbox for unprocessed work, real-time status, and live updates via SSE — plus an optional agent pipeline that takes an inbox item from idea to a reviewed, pushed branch with you approving at two gates. Single binary, SQLite, no external dependencies.

## Features

| Feature | Status |
|---------|--------|
| CLI | ✅ `serve`, `setup`, `report`, `blackboard`, `plan`, `inbox`, `workspace`, `mode`, `index`, `search`, `symbol`, `who-calls`, `call-tree`, `impact`, `outline`, `dead-code`, `cycles`, `branch-diff`, `install`, `key`, `group`, `whoami`, `worker`, `cleanup`, `completion` |
| REST API | ✅ Sessions, blackboard, plans, inbox, workspaces |
| MCP | ✅ 45 tools at `/mcp` (same port as HTTP), incl. code-index queries |
| Agent pipeline | ✅ Inbox item → plan → **you approve** → implement → (agent review/QA) → **you approve the head**; approvals bind to the exact plan revision / commit; full audit trail |
| Workers | ✅ `skopos worker`: runs stages with Claude Code, opencode, or any CLI inside your wrapper; locked-down agent runs, per-stage models, quota-aware account pools; `worker runner add` wizard |
| Slack relay | ✅ Gate notifications and approvals from Slack DMs (Socket Mode) |
| Dashboard | ✅ Dark/light/system theme, sidebar nav, modals, SSE live updates |
| Real-time | ✅ SSE at `/api/events/stream` |
| Database | ✅ SQLite (WAL, FK-enforced, transactional) |
| Auth | ✅ API keys (Bearer): a root key from config plus scoped per-workspace keys (`skopos key create`) — every endpoint (REST, MCP, SSE) checks the key's workspace scope |
| Agent integration | ✅ `skopos install` for Claude Code, Codex, Gemini, Copilot, Kiro, opencode, ZCode |
| Agent hooks | ✅ Claude Code: session briefing, prompt-time code pre-fetch, search nudges, memory reminders (`--no-hooks` to skip) |
| Code index | ✅ Central, branch-aware symbol/call-graph index (all languages, optional semantic search) |
| Docker | ✅ |
| Nomad | ✅ |

## Quick start

On Linux or macOS, with one agent on the same machine:

```bash
# 1. Install (it says so if ~/.local/bin isn't on your PATH yet)
curl -fsSL https://github.com/martinsuchenak/skopos/releases/latest/download/install.sh | sh

# 2. Start the server: dashboard, REST and MCP on http://localhost:8080
skopos serve

# 3. In another terminal, connect your agent
skopos install --agent claude-code

# 4. In your repository (one with a git remote), give the agent its code index
skopos index push
```

Start a new agent session in that repository: it appears on the dashboard,
and what the agent records on the blackboard is there for the next session.
The Claude Code hooks need `jq`; `skopos install` warns when it's missing.
Other agents: `codex`, `gemini-cli`, `github-copilot`, `kiro`, `opencode`,
`zcode`.

The data is in `~/.local/share/skopos`, whichever directory the server is
started in. No key is needed on one machine; to reach the server from others,
see the [remote guide](docs/guides/remote.md).

The script puts the release binary for your machine in `~/.local/bin`,
checked against the release's checksums (and its signature, when `cosign` is
installed); run it again to upgrade. Or `brew install --cask
martinsuchenak/tap/skopos`, or build it: `task build-local`.

A worker machine in one command (installs, configures, checks, starts the
service; see [Deploying a worker](docs/deployment/worker.md#quick-start)):

```bash
curl -fsSL https://github.com/martinsuchenak/skopos/releases/latest/download/install.sh | sh -s -- \
  --worker --server-url https://skopos.example.com --workspace github.com/you/repo
```

## Connect an agent to a server elsewhere

```bash
skopos install --agent claude-code --url https://skopos.example.com/mcp --api-key "$SKOPOS_API_KEY"
# Tip: prefer minting a scoped key per machine (skopos key create) over
# sharing the root key — see docs/concepts/api-keys.md.
```

No server at all, only the code index from the command line: `skopos setup`,
choice 1 ([local-only guide](docs/guides/local.md)).

See [Agent integration](docs/getting-started.md#connecting-an-agent) and [Integration guides](docs/integrations/).

## Documentation

| Topic | Link |
|-------|------|
| Getting started (install, first run, tour) | [docs/getting-started.md](docs/getting-started.md) |
| Configuration (flags, env vars, log levels) | [docs/configuration.md](docs/configuration.md) |
| Blackboard (memory, scopes, search) | [docs/concepts/blackboard.md](docs/concepts/blackboard.md) |
| Code index (symbols, call graph, impact) | [docs/concepts/code-index.md](docs/concepts/code-index.md) |
| Plans (items, dependencies, auto-block) | [docs/concepts/plans.md](docs/concepts/plans.md) |
| Inbox (capture → enrich → convert to plan) | [docs/concepts/inbox.md](docs/concepts/inbox.md) |
| Status (reporting, health checker) | [docs/concepts/status.md](docs/concepts/status.md) |
| Workspaces (scoping, registry) | [docs/concepts/workspaces.md](docs/concepts/workspaces.md) |
| Runner policy (which models may work on which repositories) | [docs/concepts/runner-policy.md](docs/concepts/runner-policy.md) |
| Workspace config, stage capabilities, MCP servers and their secrets, runner and wrapper definitions on the server, one file to apply | [docs/concepts/workspace-config.md](docs/concepts/workspace-config.md) |
| Events (SSE, real-time) | [docs/concepts/events.md](docs/concepts/events.md) |
| Guide: local-only workflow | [docs/guides/local.md](docs/guides/local.md) |
| Guide: remote/central workflow | [docs/guides/remote.md](docs/guides/remote.md) |
| **Tutorial: the agent pipeline (server + workers, end to end)** | [docs/guides/pipeline.md](docs/guides/pipeline.md) |
| Guide: connecting another system (create, follow, decide over REST) | [docs/guides/external-systems.md](docs/guides/external-systems.md) |
| Guide: templates and schedules (work that repeats) | [docs/guides/templates-schedules.md](docs/guides/templates-schedules.md) |
| Deployment (Docker, Nomad) | [docs/deployment/](docs/deployment/) |
| Workers (runners, lockdown, profiles, service install) | [docs/deployment/worker.md](docs/deployment/worker.md) |
| Integration guides (7 agents) | [docs/integrations/](docs/integrations/) |
| API spec (OpenAPI) | [openapi.yaml](openapi.yaml) |
| Development (CI, releasing, macOS signing) | [docs/development.md](docs/development.md) |
| Changelog | [CHANGELOG.md](CHANGELOG.md) |

## Shell completion

`skopos completion <shell>` emits a completion script covering all commands,
subcommands, and flags. Install once:

```sh
# bash — add to ~/.bashrc
eval "$(skopos completion bash)"

# zsh — add to ~/.zshrc
eval "$(skopos completion zsh)"

# fish
skopos completion fish | source

# PowerShell
Invoke-Expression (skopos completion powershell | Out-String)
```

## License

MIT — see [LICENSE](LICENSE).
