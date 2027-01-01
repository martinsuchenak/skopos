# Guide: Remote (central server) workflow

One skopos server holds the index for a team (or for all your machines).
Agents and people query the same central index.

## 1. Run the server (once, somewhere shared)

```sh
skopos serve --api-key mysecret
# binds 127.0.0.1:8080 by default; expose it with --server-host 0.0.0.0
# (a key is mandatory for non-loopback binds)
```

Optional: enable semantic search (see
[the concepts guide](../concepts/code-index.md#semantic-search-optional-off-by-default)):

```sh
skopos serve --api-key mysecret \
  --embeddings-url http://localhost:11434/v1 \
  --embeddings-model nomic-embed-text \
  --vector-store qdrant --qdrant-url https://qdrant.example.com   # monorepo scale
```

## 2. Connect a machine (per workstation)

From any repo checkout:

```sh
skopos setup
```

Choose **2) Remote**. The wizard asks for the server URL and API key, tests
the connection, saves them to `skopos-config.toml`, and offers to push this
repo's index. After that, every index/query command talks to the server
automatically — flags and `SKOPOS_SERVER_URL`/`SKOPOS_API_KEY` still override.

Manual equivalent (nothing hidden):

```sh
skopos index push --server-url https://skopos.internal --api-key mysecret
```

## 3. Getting indexes in

**Push from any checkout** (captures your working copy, including uncommitted
changes — usually what you want while developing):

```sh
cd ~/code/myproject
skopos index push            # workspace = git remote, branch = current branch
skopos index push            # again: uploads nothing new (content dedup)
```

**Or let the server index the repo itself** (committed state; good for the
default branch):

```sh
curl -X POST $SKOPOS/api/workspaces \
  -H 'Authorization: Bearer mysecret' \
  -d '{"id":"github.com/me/myproject","git_url":"git@github.com:me/myproject.git"}'

skopos index refresh --workspace github.com/me/myproject --wait
```

The server clones/pulls using its own git credentials. Only one build per
workspace runs at a time; `GET /api/codeindex/{ws}/refresh` reports progress.

## 4. Queries

Same commands as local — they route to the configured server:

```sh
skopos search send email          # keyword; add --semantic for vector search
skopos who-calls Handler
skopos impact Handler --depth 5
skopos search "private retry" --path app/Actions   # by visibility, in one tree
skopos branch-diff feat/search
skopos index status               # all indexed branches + freshness
```

Branch semantics: queries take `--branch`; an unindexed branch answers from
the default branch **with a fallback note** in the output.

## 5. Agents

Wire MCP clients (Claude Code, Codex, Gemini, …) to the server:

```sh
skopos install --agent claude-code --url https://skopos.internal/mcp --api-key mysecret
```

This also points the `skopos` command line and the agent's hooks at the server
(`~/.config/skopos/skopos-config.toml`), so step 2 isn't needed on a machine
where you do this. A client config that names another server is kept, unless you
add `--workflow remote`.

Agents get the `code_*` tools: `code_search`, `code_symbol`, `code_outline`,
`code_callers`, `code_callees`, `code_impact`, `code_call_tree`, `code_dead`,
`code_cycles`, `code_branch_diff`, `code_index_status` — plus the blackboard,
plans, and status tools.

Each agent gets the integration written in its own config format and
location (global scope shown; `--scope project` writes the repo-level
equivalents):

| Agent | MCP config | Behavioral block |
| --- | --- | --- |
| claude-code | `~/.claude.json` → `mcpServers.skopos` (project: `.mcp.json`) | `~/.claude/CLAUDE.md` + hooks + `/skopos`, `/skopos-report` commands |
| codex | `~/.codex/config.toml` → `[mcp_servers.skopos]` (auth in `http_headers`) | `~/AGENTS.md` |
| gemini-cli | `~/.gemini/settings.json` → `mcpServers.skopos` (`httpUrl` for streamable HTTP) | `~/.gemini/GEMINI.md` |
| github-copilot | VS Code user `mcp.json` → `servers.skopos` | `~/.github/copilot-instructions.md` |
| kiro | `~/.kiro/settings/mcp.json` → `mcpServers.skopos` | `.kiro/steering/skopos.md` (project-only, `alwaysApply` frontmatter) |
| opencode | `~/.config/opencode/opencode.json` → `mcp.skopos` (type `remote`) | `~/.config/opencode/AGENTS.md` |
| zcode | `~/.zcode/cli/config.json` → `mcp.servers.skopos` | `~/.zcode/AGENTS.md` + hooks (`hooks.events`, needs `hooks.enabled: true`) + `~/.zcode/commands/` |

Every prompt block is managed between `<!-- skopos:begin -->` /
`<!-- skopos:end -->` markers (re-running install refreshes it in place; a
`skopos:version` comment inside tracks the block revision). The block
carries the standing rules in mandatory terms: skopos first for code
exploration — no grep/find or search sub-agents until skopos has been
tried; proactive blackboard writes during the session; status reporting
cadence. It is also mode-aware: it tells the agent to check `skopos mode`
once per session and use the MCP tools when remote, the CLI when local.

For Claude Code, `skopos install` also installs a hook suite that makes agents
actually use skopos (opt out with `--no-hooks`):

- **SessionStart** — project briefing: indexed branches, branch blackboard
  entries, active plans, and the tool mandate
- **UserPromptSubmit** — keyword extraction from the prompt; for
  exploration-shaped questions, pre-fetches matching symbols from the index
  (3-minute dedup cache) and injects them as context; every 10 turns a
  checkpoint reminds the agent to record findings to the blackboard; with
  capture on, the prompt goes to the server ([below](#capturing-your-corrections))
- **PreToolUse (Grep/Agent/Bash)** — nudges symbol-shaped greps and Explore
  dispatches toward `code_*` tools; literal-string and exhaustive greps are
  left alone
- **PostToolUse (Edit/Write)** — after source edits, a throttled (5 min)
  reminder to record the decision on the blackboard
- **Stop** — end-of-session reminder to extract durable facts (decisions,
  rejected approaches, contracts, conventions, bugs/debt) and archive plans

The hooks are **mode-aware** (via `skopos mode`, which reads the client
config): with a server configured they steer agents to the MCP tools; in
local-only mode — no server, so no MCP exists — they steer agents to the
CLI through Bash (`skopos search/symbol/who-calls/impact`) instead, and say
so explicitly. The ready-guard also adapts: a hook stays silent whenever
the index is unreachable in the active mode.

### Capturing your corrections

When you steer an agent by hand ("no, not like that", "always run the
checks first"), the correction usually ends with the session. With capture
on, the prompt hook sends every prompt you type to the server, with the
end of the agent's message it answered. A distil run reads them and
proposes preferences, which you confirm on the dashboard's Preferences
page before any agent is handed them ([preferences](../configuration.md#preferences-distilled-from-your-corrections)).

Capture is off until you switch it on, per machine:

```toml
[client]
capture = true
```

or `SKOPOS_CAPTURE=1` in the agent's environment (`SKOPOS_CAPTURE=0` turns
it off for one session). A prompt that starts with `#nocapture` is never
sent.

Which agents send them:

- **Claude Code**: the prompt hook `skopos install` sets up.
- **codex**: `skopos install --agent codex` writes `~/.codex/hooks/skopos-capture.sh`
  and registers it under `[[hooks.UserPromptSubmit]]` in `~/.codex/config.toml`.
  Codex asks you to trust a new hook once before it runs it.
- **opencode**: no prompt hook; send a finished session from its export. Each
  prompt keeps its own time, prompts older than 30 days are left out, and a
  prompt sent twice is recorded once:

  ```sh
  opencode export <session> | skopos capture transcript -
  ```

A capture is recorded under a **person**: the key's, set by root with
`skopos key create --person <name>` or `skopos key edit <id> --person
<name>`; root's is `server.owner` (`root` when unset, a name no key may
take). A key that names no
person, a worker key and a run's token are refused. Before a capture is
stored, the server masks what reads as a credential (tokens of known
shapes, `Bearer` values, values of password-, token- and key-named
settings, passwords in URLs, private keys, long random words). Captures are
kept `cleanup.captures_days` (90 days), readable by their person and by
root only:

```sh
skopos capture list --since 7d          # your captures, newest first
skopos capture forget --id <capture>    # delete one
skopos capture forget --all             # delete all of yours
```

## 6. Housekeeping

```sh
skopos index drop --branch feat/merged   # remove a merged branch's index
skopos index drop-workspace              # remove a workspace's whole index
                                         # (including external vector collections)
skopos index export --out bundle.ndjson   # portable snapshot from the server
```

## Scripted / agent use

Every query command (and `skopos index status`) accepts `--json`, emitting
the exact shape served by the REST API and MCP tools — same fields, no
parsing ambiguity between surfaces:

```sh
skopos impact Handler --json | jq '.affected[].path'
```

## Notes

- Everything is behind the API key when one is set: REST, MCP, SSE, and the
  index endpoints alike.
- Index data lives in per-workspace SQLite files under the server's
  `--index-dir` (default `.skopos/indexes/`), separate from `skopos.db`.
- Push vs refresh: push sends your **working copy** from any machine; refresh
  builds the **committed state** on the server. Both can coexist — the last
  write per branch wins and the source is recorded in `skopos index status`.
