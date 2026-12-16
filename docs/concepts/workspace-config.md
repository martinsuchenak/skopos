# Workspace config on the server

The part of a workspace's configuration that every worker serving it shares
can live on the server: branches, setup and check commands, timeouts, push
settings, the MCP lists and what each stage's agent is given. Workers keep
only what is true of their own machine. Runner and wrapper definitions live
on the server too, so a runner name means the same model on every worker.

Nothing changes until you save a config for a workspace: a workspace without
one keeps using each worker's file.

## What lives where

| On the server | In each worker's file |
|---|---|
| `default_branch`, `branch_prefix`, `branch_template`, `checkout`, `protected_branches` | `id`, `state_dir`, the server URL and the worker's key |
| `setup`, `checks`, `check_fix_rounds`, `preflight`, `preflight_interval` | per repo: the clone's `path` (none: the worker clones it — [The clone](../deployment/worker.md#the-clone)), `setup_env`, `push.token_env`, `redact_files` |
| `setup_timeout`, `check_timeout`, `quiet_timeout`, `plan_timeout`, `impl_timeout`, `qa_timeout` | accounts: name, kind, credentials, priority |
| `push.kind`, `push.remote_url`, `push.pull_request`, `push.steps`; `clone_url`, where a worker clones from when it makes the clone itself | `contained_by`, `server_commands`, `auto_upgrade` |
| `mcp_deny`, `mcp_servers`; `mcp`: which MCP servers the runs get | `mcp_config`, for workspaces whose config sets no `mcp` |
| `kits`: the repository's toolchain, for every stage | `sandbox_nested`, and the toolchain itself installed on the host |
| `stages`: each stage's tools, env and settings, and which wrapper goes around it | what contains a stage on this host: `contained_by`, a profile's `wrapper` and sandbox settings; `vars` |
| runner definitions, wrapper definitions, MCP server definitions and their secrets | |

The fields mean what they mean in a worker's file; see
[Configuration](../configuration.md#worker).

## Managed workspaces

A workspace is **managed** when it has a config of its own on the server.

```sh
skopos workspace config set --workspace github.com/you/repo \
  --set default_branch=main \
  --set 'setup=["npm ci"]' \
  --set 'checks=["npm run lint", "npm test"]' \
  --set push.kind=github \
  --set push.remote_url=https://github.com/you/repo.git \
  --set push.pull_request=draft
```

- **Every shared field then comes from the server.** A field the server
  does not set has its default, not the value in a worker's file. The
  worker logs once which fields of its file it ignores for the workspace.
- **`--set field=value`** changes one field of the stored config; the value
  is JSON (`'["a", "b"]'`, `3`, `false`) or plain text. **`--unset field`**
  stops setting it. **`--file config.toml`** replaces the whole config.
- **A save that changes single fields is refused when someone else saved in
  between** (run it again). A field name the server does not know is an
  error, in `--set`, in a file and over REST.
- **An empty list is a value:** `--set 'checks=[]'` means no checks, where
  leaving `checks` out means the group's checks, or none.
- **`skopos workspace config show`** prints what applies and where each
  field comes from; `--toml` prints the stored config in the form `--file`
  takes.
- **`skopos workspace config clear`** removes the config: the workspace is
  no longer managed and its workers go back to their own files.
- **In the dashboard:** Workspaces → Settings → **Server config** is a form
  with one control per field, in folds (branches, the commands the workers
  run, timeouts, push and pull requests, MCP), and a form per stage for
  the stage blocks. The one JSON box left is a stage's sandbox settings.
  - **Hold this workspace's config on the server** makes the workspace
    managed; unticked and saved, it goes back to its workers' files.
  - **A field is set here only when its box is ticked.** Unticked, it shows
    what applies instead and where that comes from: a group, or the default.
    A list ticked and left empty is set to nothing, which is not the same
    as not set.
  - **Every edit is checked by the server** before anything is saved. Each
    problem shows under its field, all at once, and its fold opens. Save
    stores the config only when the check finds nothing.
  - **A config someone else changed** since the form was loaded is not
    overwritten: the save is refused and says so.

### Proposed from the repository

`skopos workspace config propose` reads a checkout of the repository and
proposes the config its workers need, with the file each field comes from:

```sh
skopos workspace config propose --workspace github.com/you/repo --dir ~/src/repo
```

- **Kits** for the toolchains it finds: `go.mod`, a golangci-lint config,
  `package.json` with its lockfile (bun, npm, pnpm, yarn), `composer.json`,
  `mago.toml` (the kit only: add `mago lint` to the checks yourself),
  `pyproject.toml` with `uv.lock` or `requirements.txt`, a .NET solution or
  project, scripts that import scriptling's libraries, a Taskfile or a
  Makefile, GitHub workflows. A tool the task runner's file calls
  (golangci-lint, bun, npm, composer, uv, dotnet, scriptling) adds its kit.
- **Setup** that installs the dependencies by the lockfile (`go mod
  download`, `bun install --frozen-lockfile`, `npm ci`, `composer install`,
  `uv sync`, `dotnet restore`), in the folder the project is in
  (`cd web && …`).
- **Checks** from the repository's own task runner: its `check` task (or
  `ci`), else its `vet`, `lint` and `test` tasks. Without one, each
  toolchain's own: `go build`, `vet` and `test`; a package's `lint`,
  `typecheck`, `test` and `build` scripts; `composer test`, PHPUnit,
  PHPStan; ruff and pytest; `dotnet build` and `dotnet test`.
- **Push**, for a workspace on github.com: its https address and draft pull
  requests. Each worker still sets the token's variable (`push.token_env`
  in its file).

What it cannot decide is listed under notes (a project in a subfolder,
two lockfiles, scripts with no checks). It reads the files git tracks, as
a worker's clone holds them (a downloaded copy or generated folder in your
checkout is not read), three folders deep, and skips dependencies, build
output and hidden folders. A manifest counts at the root, one folder down,
or in a folder the task runner works in (`cd embed/web && bun install`);
examples, fixtures, tests and documentation sites are left out.

Nothing is saved without `--save`, and `--save` adds only the fields
neither the workspace nor its groups set: it never replaces a field someone
chose. A workspace with no config on the server still takes its fields from
its workers' files, so `--save` refuses it: a config of its own makes the
workspace managed, and the files' fields (default branch, checkout,
timeouts) would no longer apply. Take them over first with
[`skopos workspace config import`](#moving-a-workers-settings-to-the-server),
or pass `--manage` to start the config from the proposal alone. Read the proposal first: a kit gives the stages' agents its tools
and network hosts. Then `skopos worker check` on a worker shows whether the
host has what the proposal needs.

### Setting up a new workspace

A workspace with no config and no pipeline stages has a **Setup** tab in
its Settings dialog, which opens on it. It lists proposals, each with why:

- **The config**, from the repository: an idle worker that has a clone of
  the workspace reads origin's default branch (the files git tracks, no
  checkout, nothing run) and reports what `propose` would, or
  `skopos workspace config propose --send` sends it from your checkout. The
  fields that run commands or widen what an agent may use (kits, setup,
  checks) are one proposal, the push block another.
- **The pipeline**, from the workers serving the workspace and its runner
  policy: implement on the first runner a worker may implement with, plan
  on the same runner, review on a runner of another provider when one is
  allowed (else the implementer), QA only when the repository has
  end-to-end tests or a tool to drive them (Playwright, Cypress,
  WebdriverIO, an `e2e` folder), a second opinion on a third provider when
  there is one, and the code index when a worker can keep it. One runner
  per stage: add a panel once you have seen solo results.

Each proposal is applied like a watcher's (**Review & apply**), and only
these may give a workspace its first config of its own. **Apply ticked**
applies the ticked ones one after another, each checked first; a proposal
that sets commands or grants cannot be ticked and is applied on its own.
**Propose again** reads the fleet now and replaces the open proposals. A
worker key is needed to read the repository (`skopos key edit <id>
--worker`); the API is `GET|POST /api/workspaces/{id}/setup`.

### Groups

A group can hold a config too: `skopos group config set --group acme …`.
`skopos group config show --group acme` prints it, and
`skopos group config clear --group acme` removes it.

- **A group's values are defaults for its managed workspaces,** field by
  field. The workspace's own value wins.
- **A group never makes a workspace managed.** A group config reaches only
  the workspaces that have a config of their own, so adding a pattern to a
  group never switches a dozen repositories at once. A workspace becomes
  managed by saving a config for it, even one that sets nothing:
  `skopos workspace config set --workspace <id>`, or the switch on the
  dashboard's Server config tab.
- **Two groups may not set the same field** for a workspace both contain:
  the second save is refused. If a membership change creates that later,
  the first group by name keeps the field and the conflict is shown.

### What is refused

- A value the worker would refuse: an unknown `checkout`, a branch template
  without `{tail}` or `{ref}`, a timeout outside its range.
- A result that cannot work: `push.kind` without `push.remote_url`, a pull
  request without a push. This is checked on the merged config, so a group
  save, or removing a group's config, that would break a managed member is
  refused as well.
- A body with a field the server does not know, or without the `config`
  wrapper: it would otherwise read as a config that sets nothing.
- A `push.remote_url` with credentials in it. The token comes from the
  worker's environment (`push.token_env` in its file).

## Commands from the server

`setup`, `checks` and `preflight` are commands. A worker runs them on its
own host. Each stage's block ([Stages](#stages)) counts with them: the
tools and env it gives an agent, and the wrapper it names, decide what
executes there.

- **A worker takes them from the server only with
  `server_commands = true`** in its `[worker]` section. Without it those
  fields stay the file's, even for a managed workspace; the other fields
  still come from the server. `skopos worker init` sets it for a new
  worker.
- **Whoever may change a workspace's config can run commands on every
  worker serving it** that has `server_commands` on. That is the admin
  permission, held by the root key and by keys created with `--admin`.
- **Their values are recorded:** in full in the revision, and in the audit
  note up to 1,500 characters per field. Keep secrets out of them: use
  `${VAR}` from the worker's environment.
- **A worker logs every command change it applies,** and the workers view
  shows which workers take commands from the server.
- **A run on a worker that keeps its own commands says so** at the top of
  its log: the run's config revision does not describe those fields
  there.

`mcp_deny` works the other way round: a deny list in the worker's file
stays in force for a managed workspace, added to the workspace's. The
operator of a host can always forbid a tool there.

## Stages

A stage block says what a stage's agent is given beyond the defaults. In
the dashboard it is a form, one fold per stage under Workspaces → Settings → Server
config → **Stage blocks**: extra tools, environment, the wrapper by runner,
and the permission rules each as fields. Only the agent CLI's own sandbox
settings are JSON, passed through as they are. From the CLI:

```sh
skopos workspace config set \
  --set 'stages.implement={"tools":["Bash(./cli_tools/dothis:*)","Bash(mago:*)"],"env":{"CODECEPTION_ENV":"local"}}' \
  --set 'stages.review={"tools":["Bash(mago:*)"]}'
```

```toml
# the same in a config file (skopos workspace config set --file, or fleet.toml)
[stages.implement]
tools = ["Bash(./cli_tools/dothis:*)", "Bash(mago:*)"]
env = { CODECEPTION_ENV = "local", CACHE = "${CACHE_DIR}/shop" }

[stages.review]
tools = ["Bash(mago:*)"]
```

- **Stages:** `plan`, `implement`, `review`, `qa`. A second opinion and a
  branch review run as a review. Compare and synthesize runs have no block:
  they are given nothing and no rule wraps them.
- **`kits`:** ready-made toolchain parts; see [Kits](#kits).
- **`tools`:** extra allowed tools, such as `Bash(npm run:*)`.
- **`env`:** extra variables for the agent. `${NAME}` is filled in on each
  worker from its `[worker.vars]` table, and from nothing else. A worker
  that does not declare a name the block uses reports the workspace
  unhealthy, with the name.
- **`settings`:** merged into the agent's settings. It may hold
  `permissions` (`allow`, `deny`, `additionalDirectories`) and `sandbox`.
  In JSON it is an object (`"settings":{"permissions":{"allow":[…]}}`); in
  a TOML file it is a string holding that JSON.
- **`wrap`:** which wrapper goes around the stage's runs; see
  [Wrappers](#wrappers).
- **One block per stage.** A workspace's block for a stage replaces its
  group's for that stage whole; the two are never merged. An empty block
  (`stages.review = {}`) gives the stage nothing, whatever the group says.
  That includes the group's `wrap` rules: a workspace's block for the stage
  drops them unless it repeats them.
- **A managed workspace's stages come from the server.** A stage without a
  block is given nothing. The tools, env and settings a worker's file sets
  for the workspace are not used, and `skopos worker check` names them.
- **What contains a stage stays the worker's.** `contained_by`, and a
  `wrapper` or sandbox settings in the worker's file, are kept for a
  managed workspace. So is what the file's settings deny
  (`permissions.deny`): those rules are added to the block's.
- **A stage is given its block only where something contains the run:** a
  wrapper, a host that is a container (`contained_by`), or sandbox settings
  (the worker's file's, or the block's own `sandbox`) for a runner that
  honours them. A worker where nothing contains the stage takes no run of
  it, and says so in its log and in `skopos worker check`. The other stages
  are not affected.
- **A variable of the runner's account wins.** A stage's env never replaces
  a variable the account on the worker sets.
- **A block a worker cannot use stops the workspace there.** When a block
  names a `${NAME}` the worker does not declare, or holds something the
  worker refuses, the worker takes none of the workspace's runs and reports
  why. Its own profiles do not apply instead.
- **`clone_url` is a command field too:** a worker that makes its own
  clone runs setup and checks in what it cloned, so it takes the server's
  `clone_url` (and the push URL as the clone's source) only with
  `server_commands`.
- **Stage blocks are command fields.** A worker takes them only with
  `server_commands = true`; without it the worker's own profiles apply as
  before. Their values are in the revision in full and in the audit note
  (up to 1,500 characters per field), like `setup` and `checks`.

A stage's env is for the repository's own tools. It may not set:

- a proxy or endpoint variable (`HTTPS_PROXY`, `NO_PROXY`,
  `ANTHROPIC_BASE_URL`, `OPENAI_BASE_URL`, `OPENCODE_CONFIG`, …): where a
  runner sends its requests is the runner's, and a policy is checked
  against it;
- a variable that configures the agent CLI or its provider: any
  `ANTHROPIC_`, `CLAUDE_`, `OPENAI_`, `OPENCODE_`, `CODEX_`, `GEMINI_`,
  `GOOGLE_`, `VERTEX_`, `AWS_` or `AZURE_` variable (the model, the
  credentials, the cloud account);
- a variable that selects the agent's login or its own configuration
  (`HOME`, `CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `XDG_CONFIG_HOME`,
  `XDG_DATA_HOME`, `XDG_STATE_HOME`);
- a name that looks like a credential (`*TOKEN*`, `*SECRET*`,
  `*PASSWORD*`, `*_KEY`): the env is recorded;
- a variable that changes what the agent's processes load or how git
  connects (`LD_*`, `DYLD_*`, `NODE_OPTIONS`, `NODE_EXTRA_CA_CERTS`,
  `SSH_AUTH_SOCK`, `GIT_SSH*`, `GIT_CONFIG*`, `BASH_ENV`).

These refusals catch a block that would quietly change which model, login
or provider a run uses. They are not what keeps a server admin out of a
worker: whoever may edit a managed workspace's config can already run
commands on every worker with `server_commands` on.

### Kits

A kit is a ready-made part of a stage block for one toolchain: the commands
the stage may run, the hosts they download from, and the cache folders they
write. Name the repository's toolchain once, for the workspace (or a
group), instead of writing tools and sandbox settings by hand:

```sh
skopos workspace config set --set 'kits=["go","golangci-lint","task","github"]'
skopos kit list
```

- **The workspace's `kits` reach every stage:** plan, implement, review and
  QA. The planner can then look up versions and the reviewer run the tests,
  all inside the sandbox.
- **A stage block's own `kits` add to them** for that stage only:
  `--set 'stages.qa={"kits":["node"]}'`.
- In the dashboard: Server config → Toolchain → Kits for the workspace, and
  the tick boxes in each stage's form.

| Kit | Tools | Hosts | Cache folders |
|---|---|---|---|
| `go` | go, gofmt | the Go module proxy and checksum database, golang.org, go.dev, gopkg.in, GitHub | `go env GOPATH`/pkg, `go env GOCACHE` |
| `golangci-lint` | golangci-lint | — | its cache in the user's cache folder |
| `node` | node, npm, npx | registry.npmjs.org | `~/.npm` |
| `bun` | bun, bunx | registry.npmjs.org | `~/.bun/install/cache` |
| `php` | php, composer, `vendor/bin/*` | Packagist, GitHub | composer's cache |
| `mago` | mago | — | — |
| `python` | uv, uvx, python, python3, pip, pip3, pytest, ruff, mypy | PyPI | `~/.cache/uv`, pip's cache |
| `dotnet` | dotnet | NuGet, the .NET download hosts | `~/.nuget/packages`, `~/.dotnet`, `~/.local/share/NuGet` |
| `scriptling` | scriptling | — | — |
| `task` | task | — | — |
| `make` | make | — | — |
| `github` | `git ls-remote` | GitHub (actions, release downloads) | — |

- **Kits turn on Claude Code's sandbox** for the stage. Its commands can
  reach only the kits' hosts and the hosts in the block's own sandbox
  settings, and none can run outside the sandbox. Credential files under
  the home folder (`~/.ssh`, `~/.config/skopos`, the agent CLIs' logins,
  `~/.config/gh`, `~/.netrc`, `~/.docker`, `~/.aws`, …) are unreadable to
  them.
- **Where the run is already contained, kits give only their tools:** on a
  worker whose host is a container (`contained_by`, such as a knot space)
  or under a wrapper, the container is the boundary and the sandbox is not
  switched on (it seldom starts inside one). The network is then whatever
  the container allows.
- **The worker resolves them for its host:** the real cache folders, which
  it creates, since the sandbox opens only a folder that exists.
- **The block's own fields add to them:** extra tools (a repository's
  script, such as `Bash(./tests/run_tests.sh:*)`), extra hosts and folders in
  its sandbox settings.
- **Kits are for claude:** the sandbox contains only a runner that honours
  its settings. A codex or opencode run of the stage gets no kits and runs
  as it would without them; to give those runners the toolchain, use a
  [wrapper](#wrappers).
- **A sandbox the worker's own file sets for the stage is kept as it is:**
  the kits add their tools, never hosts or folders to the operator's
  sandbox.
- **A planner given commands plans in its own worktree,** never in the
  clone the later runs start from.
- **The worker checks before it takes the workspace's work** that the
  sandbox can start, that every command the stage is given is on the PATH
  runs get, and that the remote takes the push token. See
  [The stage check](../deployment/worker.md#the-stage-check).

### Wrappers

A wrapper is a command a run starts behind, such as `bwrap` with its
arguments. It is defined once on the server and attached to a stage by
rule:

```sh
skopos wrapper set opencode-bwrap \
  --argv '["bwrap","--ro-bind","/","/","--bind","{dir}","{dir}","--bind","{gitdir}","{gitdir}","--bind","{rundir}","{rundir}"]' \
  --check '["bwrap","--ro-bind","/","/","true"]'

skopos group config set --group personal \
  --set 'stages.review={"wrap":[{"kind":"opencode","wrapper":"opencode-bwrap"}]}'
```

- **What goes inside it:** the agent, and the worker's setup and check
  commands of the stage.
- **Rules:** each names a `wrapper` and may match the runner's `kind`,
  `provider`, `model` and `runner` name (the last three as globs). The
  first rule that matches decides. A runner no rule matches gets no
  wrapper. `wrapper = "none"` leaves the runs it matches unwrapped.
- **Placeholders:** `{dir}`, `{gitdir}`, `{login}`, `{rundir}`, `{cli}`,
  `{run}`, `{stage}`, `{workspace}`, filled in for each run, and `${NAME}`
  from the worker's `[worker.vars]`. See
  [Containing agent runs](../deployment/worker.md#containing-agent-runs).
- **What a run records:** executor `wrapper:<name>:<hash>`. The hash covers
  the argv as defined, so it is the same on every worker and changes when
  the argv does. A policy rule can require it:
  `executor=wrapper:opencode-bwrap:*`, or `executor=isolated`.
- **`check`** is a command that shows the wrapper can start on a host. A
  worker runs it when it first needs the wrapper, when the definition
  changes and every five minutes. It shows that the wrapper starts, not
  that it isolates anything.
- **A worker that cannot use the wrapper takes no run it is for:** its
  check fails there, it uses a `${NAME}` the worker does not declare, the
  worker refuses the definition, or the definition is gone. A definition
  the worker refuses stays refused whatever its check says. The worker reports executor `none:wrapper` for
  those runs and the server hands them to another worker. A run nobody can
  take is marked stranded, with the reason. Nothing runs unwrapped
  instead.
- **A worker's own wrapper stays.** Where the worker's file sets a wrapper
  for the stage, that one goes around the run and the rule is not used.
- **Only a worker with `server_commands = true`** runs a wrapper from the
  server.
- **A rule can only name a wrapper that is defined.**
- **`skopos wrapper list`** shows each wrapper with its argv, its check,
  the executor id its runs record, and which workspaces and groups name it.
- **`skopos wrapper delete <name>`** removes one. While stage blocks still
  name it the delete is refused; `--force` deletes it anyway, and the runs
  those rules match then wait.
- **An argv that only sets variables** (`env K=V`) is refused: it puts
  nothing around the run. A worker whose whole host is a container says so
  with `contained_by`. A leading `env K=V …` before the wrapper's command
  may not set what a stage's env may not set.

A rule attaches a wrapper; a [runner policy](runner-policy.md#containment)
requires one. On a worker without `server_commands`, a rule from the server
is not used and the run starts in whatever that worker's file gives it. To
keep such a run from starting, the policy needs a rule with `executor`.

## MCP servers

The MCP servers a workspace's runs may use (a tool router, a search
service) can be defined on the server, with their credentials, and given to
workspaces by name.

**In the dashboard:** Workspaces → **MCP servers for runs** lists the
definitions (admins only), with whether each secret has a value and which
configs name the server. **New MCP server** and **Edit** open its form:
name, kind (http or command), URL and headers or command and environment,
and the workspaces that may be given it. A credential is written as
`${secret:NAME}`; once the server is saved, the form lists the secrets it
names and takes each value. A value is sent to the server and never shown
again. A workspace gets a server by naming it under Settings → Server
config → MCP.

```sh
# define the server; its credential is named, not written
skopos mcp-server set router --url https://router.example.com/mcp \
    --header 'Authorization=Bearer ${secret:token}' --for 'github.com/acme/*'

# store the credential (asked for at the terminal, or piped, or --from-env)
skopos mcp-server set-secret router token

# give it to a group's runs, and allow its tools
skopos group config set --group acme \
    --set 'mcp=["router"]' --set 'mcp_servers=["mcp__router"]'
```

- **Two kinds of server:** `http` (a URL and headers) and `command` (a
  command the worker runs, with env):
  `skopos mcp-server set scripts --command '["scripts","mcp"]'`.
  `${NAME}` in a command server's command and env is filled in on each
  worker from its `[worker.vars]`.
  A command server reaches a run only where its process is contained:
  under a wrapper, on a host that is a container, or where nothing claims
  to contain the run. A run held only by a runner's own sandbox (Claude
  Code's sandbox settings, Codex's sandbox) gets the http servers; see
  [MCP command servers](../deployment/worker.md#mcp-command-servers).
- **A credential is never part of a definition.** It is named
  `${secret:NAME}` in the URL, a header or an env value. A definition is
  stored, exported and recorded as written, so what looks like a credential
  is refused unless it is a secret: a header, variable or query parameter
  named like one (`Authorization`, a token, a key, a password, a session),
  a value that reads as a generated token (in a URL's path too), a URL with
  a user and password, a credential passed as a command argument. The check
  errs on the side of asking for a secret; an id that reads as a token goes
  in a secret as well.
- **A server says which workspaces it is for** (`--for`, `workspaces` in a
  file): patterns on the workspace id, like a workspace group's, and `*`
  for every workspace. A server that names secrets has to say. A config can
  only name a server that is for its workspace (for a group: for every
  workspace in it), so a workspace's own admin cannot pull another team's
  server and its credentials into their runs. The claim checks it again.
- **A secret's value is set apart and never shown.** `set-secret` reads it
  from the terminal without echo, from piped input, or from an environment
  variable (`--from-env`); never from the command line. It is at least 8
  characters. No command, endpoint, export or audit note returns it.
- **Only a worker key is given the servers.** They come with their
  credentials, and every key with the workspace in scope can call the
  claim endpoint. Mark each worker's key: `skopos key edit <id> --worker`
  (or `skopos key create … --worker`). A worker whose key is not marked
  gets no runs of the workspace and shows as unhealthy for it, with that
  command. The root key counts as a worker key.
- **`mcp` says which servers a workspace's runs get;** `mcp_servers` says
  which of their tools a run of any stage may call (`mcp__router` for all
  of them, `mcp__router__search` for one), and `mcp_deny` which it may not.
  Reviews, second opinions and QA get them as plan and implement do. A
  server in `mcp` without an entry in `mcp_servers` that allows its tools
  is refused.
- **Once a workspace's config sets `mcp`, the server holds its runs' MCP
  servers.** The runs get exactly the servers listed, plus skopos itself,
  and nothing from a worker's own `mcp_config`. `mcp = []` gives them
  none. A group can set it for its managed workspaces; a workspace's own
  `mcp` replaces the group's.
- **Not set at any level:** each worker's `mcp_config` applies, as before.
- **A run's servers come with its claim.** The answer to a worker's claim
  carries the servers for that run's workspace, with the secrets filled in.
  They are not part of the config a worker fetches, so a worker holds a
  workspace's credentials only while it runs that workspace's run. The
  worker writes them into the run's own MCP file, keeps their values out of
  the run's log, and removes the file when the run ends.
- **A server that cannot be delivered is left out, and the run's log says
  so:** a secret that is not set, a secret sealed under a key the server no
  longer holds, a `command` server for a worker without
  `server_commands = true`, a `${NAME}` the worker does not declare. The
  worker's own `mcp_config` never takes its place.
- **claude, opencode and codex runs get them.** A codex run gets the http
  servers only: a `command` server is left out of it, and so is a server
  whose address carries a secret (see the worker reference's
  [Codex](../deployment/worker.md#codex) section). A runner that takes no
  MCP servers (antigravity, a `command` runner) gets none.
- **A worker older than this feature gets no runs of a workspace whose
  config sets `mcp`,** and shows as unhealthy for it until it upgrades.
- **A secret is for the server it was set for.** Changing an http server's
  host, or a command server's command, deletes its stored secrets: set
  them again. A change to the path, a header or the workspaces keeps them.
- **`skopos mcp-server list`** shows each server, the workspaces it is
  for, which of its secrets are set (and by whom, never the value), and
  which workspaces and groups name it.
- **`skopos mcp-server unset-secret <server> <name>`** deletes a stored
  value. Runs go without the server until it is set again.
- **`skopos mcp-server delete <name>`** removes a server and its stored
  secrets. While a config still names it the delete is refused; `--force`
  deletes it anyway.

### The secret key

Secrets are stored sealed under the server's secret key,
`integrations.secret_key` (`SKOPOS_INTEGRATIONS_KEY`): the same key that
seals webhook signing secrets.

- **Without it** the server stores no secret. MCP servers that need none
  still work.
- **Keep a copy of the key apart from the database and its replica.**
  Whoever has the database without the key cannot open the secrets, and
  neither can you.
- **`skopos secret-key status`** shows the id of the current key (a
  fingerprint, not the key) and how many stored values each key sealed.
- **To change the key:**
  1. Set the new key as `integrations.secret_key` and the old one as
     `integrations.previous_secret_key`, and restart the server. It opens
     what either key sealed and seals with the new one.
  2. `skopos secret-key rotate`: every stored secret is sealed again under
     the new key, all of them or none.
  3. Remove `integrations.previous_secret_key` and restart.
- **A key changed without those steps** leaves the stored secrets
  unreadable: the server says so when it starts, the servers that need them
  are left out of runs, and webhook deliveries fail. Setting the old key as
  `integrations.previous_secret_key` and rotating puts it right.
- **A webhook's previous signing secret** that is past its day of use is
  dropped by a rotation, not sealed again.
- **An earlier release cannot open what this one seals.** After a webhook
  is created or its secret rotated on this release, going back to an
  earlier release leaves that webhook unable to sign.
- **Root key only** for the status and the rotation.

## Who may change it

| What | Who |
|---|---|
| a workspace's config | a key with the admin permission and the workspace in scope |
| a group's config | an admin key whose scope covers every workspace in the group; for a group with patterns, one that reaches every workspace |
| runner definitions, wrapper definitions | an admin key that reaches every workspace |
| MCP server definitions and their secrets | an admin key that reaches every workspace; any admin key may list them |
| the secret key's status and rotation | the root key |
| reading a workspace's config | any key with the workspace in scope |

The root key passes all of them. A worker's or an agent's key never holds
the admin permission.

## Revisions

Every save is a new revision; nothing is changed in place or removed.

- **What applies to a workspace has a revision of its own:** its groups'
  revisions and its own, in the order they apply.
- **The claim names it.** When a worker claims a run, the run records that
  revision as `config_rev`. The worker fetches exactly that revision and
  runs under it. A change saved while the run is out affects the next
  claim, not this run.
- **It reads back the same later:**
  `GET /api/workspaces/{id}/config/{rev}` returns the config as it was,
  whatever has been saved since.
- **A run whose config cannot be fetched is not run.** The worker gives it
  back and it is retried. It never falls back to the file for a managed
  workspace.
- **Idle work** (preflight, cleanup, indexing) uses the newest revision the
  worker has fetched. Claim answers carry one value for the config of the
  workspaces a worker offers, and the worker refetches when it changes.
- **A worker from before this feature gets no runs of a managed
  workspace.** It would run them from its own file. It shows as unhealthy
  for the workspace until it is upgraded; workers upgrade themselves when
  idle.

## On the worker

- **At start** the worker asks the server for each workspace's config and
  for the runner definitions. It waits for a server it cannot reach: it
  could not claim anything anyway. A server that answers and refuses (the
  worker's key may not read workspaces) is not waited for: the worker says
  so and starts.
- **What it cannot use is reported, not run.** A config that pushes while
  the worker's file names no `push.token_env` for the repo makes the
  workspace unhealthy on that worker, with the reason, and the server hands
  it none of the workspace's runs until that is fixed.
- **`skopos worker check`** asks the server too and checks the merged
  result: which workspaces are managed, which fields of the file are
  ignored, which commands stay local, whether each wrapper the stages name
  starts, and which stages the worker cannot run.
- **A run is compared with its claim after its config is in place.** What
  contains a run depends on the config revision the claim named. When the
  worker would run it in something other than what the claim matched, it
  gives the run back and its next claim reports the new state.

## Runner definitions

A runner definition names a runner once, for every worker:

```sh
skopos runner set claude-opus --kind claude --model opus --effort high --provider anthropic
skopos runner set glm-5-3 --kind opencode --model zai-coding-plan/glm-5.3 --provider zai
skopos runner list
```

A worker's account then only says which CLI it is a login for:

```toml
[[worker.accounts]]
name = "claude-1"
kind = "claude"
priority = 1
env = { CLAUDE_CONFIG_DIR = "/var/lib/skopos/accounts/claude-1" }

[[worker.accounts]]
name = "opencode-zai"
kind = "opencode"
models = ["zai-coding-plan/*"]
```

- **An account with `kind` feeds every defined runner of that kind,** with
  the definition's model and effort. `models` narrows it to the runners
  whose model matches one of the patterns, for a provider that is set up
  only on some hosts.
- **One login, one quota.** A limit hit on `claude-opus` pauses the same
  login's `claude-sonnet` too.
- **An account that names a `runner` keeps working.** When the server
  defines that name, the definition's model and effort replace the
  account's, and the worker says so.
- **The provider is what a [runner policy](runner-policy.md) matches.**
  A worker whose endpoint contradicts the declared provider (declared
  `local`, the endpoint is a cloud API) does not offer the runner.
- **Kinds:** `claude`, `opencode`, `codex`, `antigravity`. A `command`
  runner's argv runs on the worker's host, so it stays in the worker's
  file (`runner_config`).
- **Not offered** when the worker's file gives the name another kind, or
  when the CLI fails its lockdown check there. `skopos worker check` and
  the worker's log say which and why.
- **Workers pick up a change between runs.** Every claim answer names the
  definitions' revision; the workers view shows the revision each worker
  holds. A run already claimed finishes with the definitions it was
  claimed under.
- **`worker.runners`,** when the file sets it, still restricts what the
  worker offers: a defined runner it leaves out is not offered, and the
  worker says so.

Once a runner is defined with a provider, a pipeline save that newly names
it for a stage the workspace's policy never allows is refused. A runner the
server does not define is only warned about, as before.

## One file

Everything the server holds about how runs are configured exports as one
TOML file, and the file applies back:

```sh
skopos config export --out fleet.toml
skopos config apply fleet.toml --plan     # what would change
skopos config apply fleet.toml
```

```toml
[fleet.default]
allow = [{ provider = "anthropic" }, { provider = "local" }]

[runners.claude-opus]
kind = "claude"
model = "opus"
effort = "high"
provider = "anthropic"

[wrappers.opencode-bwrap]
argv = ["bwrap", "--ro-bind", "/", "/", "--bind", "{dir}", "{dir}"]
check = ["bwrap", "--ro-bind", "/", "/", "true"]

[mcp.router]
type = "http"
url = "https://router.example.com/mcp"
headers = { Authorization = "Bearer ${secret:token}" }
workspaces = ["github.com/acme/*"]

[groups.acme]
workspaces = ["github.com/acme/shop"]
patterns = ["github.com/acme/*"]

[groups.acme.policy]
allow = [{ provider = "anthropic" }, { provider = "openai", stages = ["second_opinion"] }]

[workspaces."github.com/acme/shop".config]
setup = ["./cli_tools/dothis setup"]
checks = ["./cli_tools/dothis check"]

[workspaces."github.com/acme/shop".config.stages.implement]
tools = ["Bash(./cli_tools/dothis:*)", "Bash(mago:*)"]
env = { CODECEPTION_ENV = "local" }

[workspaces."github.com/acme/shop".pipeline.stages]
review = { members = "security@claude-opus,tests@claude-opus", policy = "any-blocks" }
```

- **The file is authoritative for what it lists.** A workspace or group in
  the file gets exactly the policy, pipeline and config the file gives it;
  a section left out is cleared.
- **`[fleet]`, `[runners]`, `[wrappers]` and `[mcp]` count only when
  present.** With `[fleet]`, the file states the ceiling and the default
  policy. With `[runners]`, `[wrappers]` or `[mcp]`, it is the full set of
  those definitions: one not in the file is deleted.
- **`[mcp]`, when present, is the full set of MCP server definitions.**
  The file never holds a secret: a definition names its secrets, and
  applying it keeps the values stored for the ones it still names. The plan
  says which named secret has no value yet. A file with a credential
  written into a definition is refused.
- **A wrapper or MCP server the file drops** is deleted after the configs
  in the file have changed. When a workspace or group outside the file
  still names it, the apply is refused. `--drop-in-use` deletes it all the
  same; an MCP server goes with its stored secrets, and the plan says so.
  `--force` does not do this: it only saves a policy that strands runners.
- **What the file does not list is left as it is,** and the plan names it.
- **`--plan`** lists each change (create, update, clear, delete) and makes
  none. It is what the reviewer of a pull request reads.
- **Every change is checked against the server as it is, before anything
  is written:** permission, validation, conflicts between groups, what a
  policy would strand (`--force` to save it anyway). A file with a section
  that fails those checks applies nothing.
- **Two kinds of change are decided when they are applied,** and the plan
  marks them: the settings of a group or workspace the same file creates,
  and a pipeline the current policy refuses when the file also changes a
  policy. The changes are applied in order — runner, wrapper and MCP
  server definitions, groups, policies, config, pipelines, then the
  wrappers and MCP servers the file drops — and an apply that stops says how many were made. Applying the corrected file again continues from there.
- **The apply is recorded** with the file's sha256 and its git commit
  (`--commit`, or the commit of the file's checkout, marked `+modified`
  when the file differs from it). Each change inside it is recorded by its
  own action with the surface `apply`.
- **Each change needs the permission its own save needs.** A key that
  administers one workspace can apply a file that changes only that
  workspace's policy and config; changing its pipeline also needs the
  approver permission, as in the dashboard. Changing a group's members or
  a group's pipeline needs the root key. A section the file leaves as it is
  needs no permission.
- **A key that does not administer every workspace** may only list what it
  administers, and the plan names only its own workspaces as not in the
  file.
- **A key in the file the server does not read is an error,** not
  something applied around.

## Moving a worker's settings to the server

```sh
skopos workspace config import --from skopos-config.toml
skopos workspace config import --from skopos-config.toml --yes
skopos workspace config import --from a.toml --from b.toml --runners --yes
```

- **It proposes** the config for every workspace the file has a repo for:
  the fields the file sets, never the machine's own (`path`, `setup_env`,
  `push.token_env`). What the repo's profile gives each stage (tools, env,
  settings) becomes its stage block. A profile's `wrapper` and the sandbox
  block of its settings stay in the file. With `--runners`, also a definition for each runner
  the file's accounts name. A definition sets that runner's model on every
  worker that offers the name. Its provider is the one the file's accounts
  resolve to on the machine the import runs on; check it in the output.
- **It shows the difference** from what the server holds, and changes
  nothing without `--yes`.
- **Two files that disagree** about a workspace or a runner are a
  conflict: it is shown, and that workspace or runner is not imported.
- **MCP servers are not imported.** A worker's `mcp_config` holds
  credentials; define the servers with `skopos mcp-server set` and set
  their secrets by hand.
- **Then, on each worker:** set `server_commands = true` to take the
  workspace's commands and stage blocks from the server. The fields the
  server now holds can go from the file; the worker ignores them either
  way. A worker inside a container declares it with `contained_by`; a
  `${NAME}` an imported env value uses goes into `[worker.vars]`.

## Audit

| Entity | Actions |
|---|---|
| `workspace_config` | `config.update` (the fields changed, old and new revision, command fields in full), `config.import`, `config.delete` |
| `runner_def` | `runner_def.create`, `runner_def.update`, `runner_def.delete` |
| `wrapper` | `wrapper.create`, `wrapper.update` (the argv and check in full, the executor id), `wrapper.delete` |
| `mcp_server` | `mcp_server.create`, `mcp_server.update` (the definition: secret names, never values), `mcp_server.delete`, `mcp_server.secret_set`, `mcp_server.secret_unset` (the secret's name) |
| `secret_key` | `secret_key.rotate` (how many values, the key ids) |
| `fleet_config` | `config.apply` (file hash, commit, the changes) |
| `worker` | `worker.facts` now includes whether the worker takes commands from the server; `worker.config_applied` when it applies new runner definitions |

## REST

| Method | Path | |
|---|---|---|
| `GET` `PUT` `DELETE` | `/api/workspaces/{id}/config` | a workspace's config |
| `POST` | `/api/workspaces/{id}/config/check` | what a save would be told, field by field; nothing is written |
| `GET` | `/api/workspaces/{id}/config/effective` | what applies now |
| `GET` | `/api/workspaces/{id}/config/{rev}` | what a revision names |
| `GET` `PUT` `DELETE` | `/api/groups/{id}/config` | a group's config |
| `POST` | `/api/groups/{id}/config/check` | the same check for a group's config |
| `GET` | `/api/fleet/config` | the runner and wrapper definitions and their revision |
| `GET` | `/api/fleet/runners` | the runner definitions with their revisions |
| `PUT` `DELETE` | `/api/fleet/runners/{name}` | one runner definition |
| `GET` | `/api/fleet/wrappers` | the wrapper definitions with their revisions |
| `PUT` `DELETE` | `/api/fleet/wrappers/{name}` | one wrapper definition (`DELETE ?force=1` while stage blocks name it) |
| `GET` | `/api/fleet/mcp-servers` | the MCP server definitions and which secrets are set |
| `PUT` `DELETE` | `/api/fleet/mcp-servers/{name}` | one MCP server definition |
| `PUT` `DELETE` | `/api/fleet/mcp-servers/{name}/secrets/{secret}` | a secret's value: set or deleted, never read |
| `GET` | `/api/fleet/secret-key` | which key sealed the stored secrets |
| `POST` | `/api/fleet/secret-key/rotate` | seal them all again under the current key |
| `GET` | `/api/config/export` | everything as one document |
| `POST` | `/api/config/apply` | apply a document, or plan it with `"plan": true` |
