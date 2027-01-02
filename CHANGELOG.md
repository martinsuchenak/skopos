# Changelog

All notable changes to this project are documented here.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/);
versions follow [Semantic Versioning](https://semver.org/).

## [0.60.0] — 2027-01-02

**Upgrade:** `skopos worker check` now fails in cases it passed before (see
below), and so can a script that runs it or the one-line worker installer,
which now exits with an error when it starts no service. A running worker is
not affected, except one that gets its server from `SKOPOS_SERVER_URL` and
its key from a `[client]` that names another URL: it keeps running and logs
an error, and `worker install` refuses it until `skopos-worker.env` has
`SKOPOS_API_KEY`, also when both URLs lead to the same server.

### Changed

- **`skopos worker check` asks the server and Claude Code.** It said "config
  OK" with a key the server refuses, a server that is down, a workspace the
  key does not reach, and a Claude Code nobody logged in. `worker install`
  does not start the service with a refused key or without the login; with
  the other two it starts it and says what waits, and the check exits with 3
  in place of 1. The one-line worker installer stops before the service when
  the check fails, says which of the two it is, and exits with an error.
- **The worker commands find the config from any folder.** `worker`, `worker
  check`, `install` and `runner` read `~/.config/skopos/skopos-config.toml`
  when the current folder has no `skopos-config.toml` with a `[worker]`
  section, and so do `worker pause` and `resume`.
- **`skopos worker init` asks before it takes `SKOPOS_API_KEY` from your
  shell,** and never takes one that is for another server.
- **`worker check` and a worker started by hand say when your shell's
  `SKOPOS_SERVER_URL` or `SKOPOS_API_KEY` differs from the worker's own.** It
  wins, as before, but the service doesn't see it.
- **A worker on the server's own machine needs no key** when the server has
  none.

### Fixed

- `skopos worker init --server-url` was ignored without a word when the
  config already named another server for the machine's agents. The worker's
  server now goes in `skopos-worker.env`, and the agents keep theirs.
- A new worker on another server than the machine's agents no longer sends
  that server the agents' key from `[client]` when it has none of its own.
- The commands that `skopos worker init`, the runner wizard and the installer
  print work from any folder, also with a space or a `$` in the path.
- Enter through the runner wizard no longer adds this machine's Claude login
  a second time.

## [0.59.0] — 2027-01-01

**Upgrade:** a server that finds a `skopos.db` in the directory it is started
in keeps using it, as before. The Docker image now listens on every interface,
so a container without `SKOPOS_API_KEY` no longer starts, and its
`SERVER_HOST` wins over `server.host` in a mounted config file. On a machine
with no server, re-run `skopos install` with `--workflow local`; that also
undoes an install without it.

### Changed

- **`skopos install` connects the agent completely.** A global install also
  points the hooks and the `skopos` command line at the server, which took
  `--workflow remote` before: without it, the session briefing told the agent
  that there was no server. A client config that names another server is kept.
- **The server's data has a fixed place.** Without a configured path, the
  database and code indexes are in `~/.local/share/skopos`
  (`$XDG_DATA_HOME/skopos`), not in the directory `skopos serve` was started
  in. An existing `./skopos.db` is still used first.
- `skopos install` warns when `jq`, which the hooks need, is missing.
- The installer says what to run next after a first install.
- The README has one quick start, from install to a first agent session.

### Fixed

- **The Docker image is reachable through its published port.** The server
  listened on loopback inside the container.
- Sessions get an id on machines without `uuidgen`. The briefing said that
  status reporting was off, and reports were spread over several sessions.
- `skopos setup` and the remote guide print `skopos install` commands that
  work: they lacked `--agent`.
- `skopos setup` stops when its input ends. With no server to reach, "Try
  again?" repeated for ever in a script.
- `skopos install` refuses an unknown `--workflow` before it writes anything.
- Updating the client config keeps the other settings of its `[client]`
  section, such as `capture`.

## [0.58.5] — 2026-12-30

### Changed

- **Dependency updates:** `paularlott/cli` v0.11.0 and
  `ncruces/go-strftime` v1.3.0. On the dashboard's build side,
  `@codemirror/view` 6.44.5 and `vite` 8.4.6.

## [0.58.4] — 2026-12-24

### Fixed

- **Semantic search covers large repositories after one push.** Embedding
  stopped after 102,400 symbols and continued only with the next push.
- **Embedding continues after an error.** When the embeddings endpoint or the
  vector store fails, the server tries again by itself, from 10 seconds up to
  every hour, until it gets through.
- A failed read of an index's embedding model version no longer drops the
  workspace's vectors.

## [0.58.3] — 2026-12-24

### Security

- **The Docker image carries busybox with its latest fixes**
  (CVE-2026-124747 and CVE-2026-38755, high; CVE-2025-60876, medium). The
  0.58.2 image has the vulnerable version. The binaries are not affected.

### Changed

- **The Docker image is based on Alpine 3.25** (was 3.24).
- `http://localhost…` and `http://127.0.0.1…` addresses in an item's text
  are links in the dashboard, like other addresses.
- **Dependency updates:** `goldmark` v2.2.1, `paularlott/mcp` v0.42.0;
  `modernc.org/libc` v1.80.1, the version `modernc.org/sqlite` v1.64.0
  pins. On the dashboard's build side, `@codemirror/view` 6.44.4, `vite`
  8.4.5, `typescript` 7.1.2 and Bun 1.5.0.

## [0.58.2] — 2026-12-17

### Fixed

- **Refresh them** counted a proposal again after its watch repeated it
  without a value (when no setting can express the change), and each
  refresh added another copy. A proposal is now counted only when a watch
  from before proposals carried their change made it, and only until a
  later proposal repeats it.
- The Workers list on a phone: rows were rebuilt, and online workers
  reordered, on every poll that brought a heartbeat, so taps were lost and
  rows moved under the finger. Rows now stay in place (busy, then idle and
  paused by name), and offline workers fold under one button. The run
  history in an item's preview no longer rebuilds a live run's row on each
  heartbeat.

## [0.58.1] — 2026-12-17

### Fixed

- A watch of a large item could not read the item: `watch_record` answered
  it in one piece, larger than an agent CLI accepts from a tool, so the
  watch judged from its history alone and a refresh gave its proposals no
  value. A record over 60 KB now comes as an overview with the parts that
  fit (`to_value` and earlier watches first) and a list of the others,
  read with `part` and `page`; `watch_item_record` answers the same way.

## [0.58.0] — 2026-12-16

### Added

- **Refresh** for watcher proposals made before proposals carried their
  change: the Watcher view counts them and **Refresh them** watches their
  items again, and each watch proposes those proposals again with the change
  attached, linked to the old ones. Accepting the new proposal settles the
  old one with it. API: `GET|POST /api/watch/refresh`; the watch reads them
  as `to_value` in `watch_record`.

## [0.57.0] — 2026-12-16

### Added

- The apply dialog shows a watcher proposal's change as a line diff of the
  settings now against after: line numbers on both sides, removed and added
  lines marked, unchanged stretches folded (**Show every line** unfolds
  them).
- An accepted proposal keeps the value it applied, shown as **What was
  applied** (marked when it was edited before applying); the API returns it
  as the decision's `applied`, with `edited`.

## [0.56.0] — 2026-12-16

### Added

- **Accept and apply a watcher proposal.** A proposal for a focus brief,
  a workspace config field or the pipeline may carry the change itself.
  **Review & apply** shows the settings now and after the change, where
  each one comes from today and what the server's checks say; you may edit
  the change, then **Accept & apply** saves it through the same checks and
  permissions as the Settings dialog (config needs the admin permission).
  The decision records what was applied, and the edit when there was one.
  A change to settings saved after the watcher read them is marked, and an
  accept is refused when the settings changed since you looked. Applying
  never gives a workspace its first config of its own. **Accept without
  applying** records the decision only. API: `POST
  /api/watch/proposals/{id}/preview`, then `…/accept` with `apply` and the
  preview's `token`.
- **Setting up a new workspace.** A workspace with no config and no
  pipeline stages has a **Setup** tab in its Settings dialog, which opens
  on it. Its config is proposed from the repository: an idle worker that
  has a clone reads origin's default branch (no checkout, nothing run), or
  `skopos workspace config propose --send` sends it from your checkout.
  Its pipeline is proposed from what the workers serving it offer under
  its runner policy: implement and plan on one runner, review on another
  provider when one is allowed, QA only when the repository has end-to-end
  tests, a second opinion on a third provider, and the code index when a
  worker can keep it. Each proposal says why and is applied like a
  watcher's; **Apply ticked** applies several in turn, and kits, setup and
  checks are always applied on their own. API: `GET|POST
  /api/workspaces/{id}/setup`; workers take probes at `POST
  /api/workers/{id}/setup-probes` (worker keys only).
- `skopos workspace config propose` lists what the repository has for
  end-to-end testing.

## [0.55.0] — 2026-12-15

### Added

- **A note on each finding you send back.** In the item preview, a ticked
  finding, and one to fix or still open, has its own box for what you want
  done about it; the notes box below the list is for everything else. The
  note goes with that finding to the implementer, and the review or QA that
  checks it again reads it too. It shows in the finding's history and under
  the item's change requests. In the API an entry of `findings` on
  `request-changes` and `retry` is an id or `{"id": "…", "note": "…"}`
  (at most 1000 bytes).
- **What a gate left unanswered.** The response of approve, request
  changes and retry lists the open questions it recorded as skipped
  (`answers_skipped`), and the Slack reply says so: "Left unanswered
  (recorded as skipped): codex-sol 1." When several planners asked, the
  reply names whose question each answer went to.

### Fixed

- **Answers at a gate with several plan candidates.** When two candidates
  each asked a question 1, a bare `1) a` matched neither: it was kept as
  approval notes and both questions were recorded as skipped, without a
  word. Now a numbered answer that could belong to more than one planner is
  refused, with a message showing how to name the planner (`codex-sol 1) a`
  or a `To codex-sol:` line). Approving one candidate makes its planner's
  questions the ones a bare number answers, and a number only one planner
  asked needs no name. A numbered note that picks no option
  ("1. keep the old endpoint") stays a note.

## [0.54.0] — 2026-12-11

### Added

- **The watcher.** An agent reads a closed item's record and proposes
  changes. The record covers the brief, plans, questions, runs and their
  logs, findings, your decisions and the pull request's outcome. The agent
  writes observations and proposals for the repository (AGENTS.md, skills),
  a focus brief, a workspace config field or a pipeline stage, each citing
  the record. A proposal changes nothing until an approver accepts it.
  Accepting a repository proposal opens a new inbox item; Dismiss records a
  no. It runs by hand with **Run watch** in a closed item's preview
  (`POST /api/inbox/{id}/watch`), or by itself when an item closes, with
  the pipeline setting `watch` (Settings → Options, `skopos workspace|group
  pipeline set --watch close`). Automatic watches run one at a time per
  workspace, within a daily budget (default $5). With `--watch
  close,outcome` it watches again when the pull request's outcome differs
  from the sign-off: closed unmerged, still open at 30 days, or merged with
  later commits. The dashboard's **Watcher** view lists a workspace's
  proposals, with a proposal made again on later items shown once. It
  counts what became of them and whether an accepted one came back, and
  shows the closed items per month: stops, changes asked, questions,
  failed runs and cost per item. On Mondays the Slack relay posts each
  workspace's open proposals. With `period` in the mode (`--watch
  close,period`) the watcher also looks at each week as a whole, on Mondays,
  over every item the workspace closed: the same question asked again, a
  reviewer whose findings are mostly waived, a stage that fails for the
  same cause. **Watch the last 7 days** in the Watcher view (`POST
  /api/watch/period`) runs one now. API: `/api/watch/proposals`,
  `/api/watch/stats`, `/api/watch/baseline`, `/api/watch/period`.
- **Capturing your corrections in hands-on sessions.** With capture on
  (`client.capture = true` or `SKOPOS_CAPTURE=1`), the Claude Code prompt
  hook sends each prompt you type, with the end of the agent's message it
  answered, to the server (`skopos capture hook`). Captures are recorded
  under the key's person, with credential-like text masked, kept 90 days
  (`cleanup.captures_days`) and readable by their person and root only
  (`skopos capture list|forget`, `/api/captures`). A prompt starting with
  `#nocapture` is never sent; run tokens and worker keys cannot capture.
  They are the record preferences are distilled from. `skopos install
  --agent codex` registers a codex prompt hook that captures the same way;
  an opencode session is sent after it ends with `opencode export <session>
  | skopos capture transcript -` (each prompt keeps its time and is
  recorded once).
- **Preferences.** A distil run reads one person's captured prompts and
  gate decisions in a workspace and proposes preferences: short
  statements of how they want agents to work, each resting on the captures
  and decisions it cites. A candidate applies only once a person confirms
  it, in the dashboard's **Preferences** view: its own person for
  themselves, an approver for the workspace, an approver of every member
  for a group. The text may be edited first; text that reads as a grant (a
  tool, a command, a host, a credential) is refused. Confirmed preferences
  go into the plan, implement, review and QA prompts of pipeline runs,
  with the claim (the person's own ones for items made for them), and into
  `skopos_context` for hands-on sessions. A distil runs weekly with
  `distil` in the watcher's mode (Mondays, per person with five or more
  captures since their last), or by hand (**Distil my captures now**,
  `POST /api/preferences/distil`); weekly only for the people who ask
  for it in the workspace (**Distil my captures weekly**,
  `/api/preferences/weekly`). A distil's run, log and item are its
  person's: other keys of the workspace do not see them. Each distil also counts the period's
  corrections and the ones that repeat a confirmed preference: a confirmed
  preference shows how often it came back, and the view lists your
  corrections per session over time. API: `/api/preferences`,
  `/api/preferences/applying`, `/api/preferences/trend`,
  `/api/preferences/{id}/confirm|dismiss|retire`.
- **A person per API key**: `skopos key create|edit --person`, and
  `server.owner` (`--owner`, `SKOPOS_OWNER`) for the root key.

## [0.53.1] — 2026-12-10

### Security

- **The Docker image takes Alpine's package fixes when it is built**
  (`apk upgrade`). The base image's own packages stayed as old as the
  `alpine:3.24` tag, and the 0.53.0 image shipped OpenSSL 3.5.9-r0,
  zlib 1.3.2 and busybox r31 with high and critical vulnerabilities that
  had fixes (found by the new image scan). Images built now carry
  OpenSSL 3.5.10, zlib 1.4 and busybox r32. The binaries were not
  affected.

### Added

- **A weekly scan of the published image** with Grype: a high or critical
  vulnerability with a fix in its Alpine packages fails the run, which means
  the next release should come soon. CI also runs `bun audit` over the
  dashboard's packages, and so does `task vuln`.

### Changed

- **Built with Go 1.27.5** (was 1.27.4), for builds, CI, the Docker image
  and releases; govulncheck reports no vulnerabilities.
- **Dependency updates:** `paularlott/mcp` v0.41.0, `paularlott/cli`
  v0.10.3, `modernc.org/sqlite` v1.64.0, `gotreesitter` v0.59.0,
  `golang.org/x/net` v0.65.0. On the dashboard's build side, Alpine.js
  3.17.6, CodeMirror (`@codemirror/view` 6.44.2) and `vite` 8.4.2; the
  Docker image's frontend stage uses `oven/bun` 1.4.5. In the workflows,
  `actions/setup-go` v7.1.0, `sigstore/cosign-installer` v4.1.4 and
  `anchore/sbom-action` v0.24.4.

## [0.53.0] — 2026-12-10

### Changed

- **The server hands out the look-ups of signed-off pull requests.** Any
  idle worker of the workspace with a push token looks a pull request up
  and reports what became of it, whichever worker implemented the item.
  Before, only the implementing worker followed it, from a file in its
  state folder, and an outcome was lost when that file was. Items already
  signed off without an outcome are looked up too. A pull request is
  looked up hourly in the first week and daily after that, for 30 days.
  A look-up that keeps failing shows its reason on the item's Merge step,
  and is no longer tried once the 30 days are over.
- **The outcome says when commits were added after the sign-off:** the
  pull request's last commit is recorded, and the item report and the
  Merge step say when it is not the commit you signed off.

- **Items and run logs are kept longer, by their own settings.** A done or
  discarded item, with its plan, is deleted `cleanup.items_days` (400) after
  it closed, and the logs of its runs `cleanup.run_logs_days` (120) after
  that close; before, both went with `cleanup.retention_days` (30), counted
  from the last change. An open item keeps its run logs however old they
  are, and a signed-off item whose pull request has no outcome yet is kept
  until it can't be looked up any more. A plan an item links is deleted only
  with its item. The deletes go in batches. Set both to 30 to keep what
  you had. `serve` logs the size of run logs and items at start.

### Added

- **`item.outcome` event** for webhooks and the event feed, when what
  became of an item's pull request is recorded.

## [0.52.0] — 2026-11-30

### Changed

- **Implementing agents can delete files** with `git rm`. A plan that
  removes or renames a file no longer leaves the old one behind (a rename
  is the file written under its new name and the old one removed). Plain
  `rm` and `git mv` stay refused.

## [0.51.1] — 2026-11-24

### Fixed

- **The dashboard's API requests no longer go through the browser's
  cache.** A redirect the browser had cached while the server was being
  replaced was followed on every request, even after a reload, and the
  dashboard showed no items.

## [0.51.0] — 2026-11-24

### Security

- **A branch-checkout clone's git config and hooks can no longer run
  programs as the worker.** With `checkout = "branch"` the agent works in
  the clone and can write its `.git`. The worker now records the clone's
  git directory, the config entries that run programs or send requests
  elsewhere, and its hooks when it starts (and after making its own
  clone), and runs its own git there only while they match. When they
  differ, the run goes back to the queue and the workspace is unhealthy on
  that worker until it restarts; look at the clone's `.git/config` and
  `.git/hooks` first. A change you make yourself (`git lfs install
  --local`, a new hook) needs the same restart. See [The clone's git
  configuration](docs/deployment/worker.md#the-clones-git-configuration).
- **No step pushes with `checkout = "branch"`.** The implementer's commits
  stay in the clone until the final push, made after the agent exited.
- **A push whose URL a `url.*.insteadOf` or `pushInsteadOf` rule rewrites
  is refused**, in every checkout mode: the rule would send the push token
  to another host. Rules for other addresses are left alone.
- **A plan revision's base must be a full commit id** (40 or 64 hex),
  where it is written and where a group pins it; it reaches git as an
  argument.
- **The sign-off must name the head the item's implementation produced**
  (the newest successful implement or branch review). Any other head is
  refused with 400.
- **A plan approval that does not take effect leaves no approval record.**
  The record is written in the same transaction as the status change.
- **A run resumed after an approved amendment carries the amended
  revision** and its base.
- **A claim on an inbox item is released only by the key that made it, or
  by an approver.** Claims made before this release are released by an
  approver.
- **Removing a plan dependency checks that both items belong to the
  plan.**

### Added

- A logo: a σ whose bar ends in a dot. The dashboard shows it in the
  sidebar and as its favicon; `brand/` holds the logo files for the web,
  the favicon and a square for listings.

## [0.50.0] — 2026-11-23

### Added

- How long workers spent on each run: every attempt counts from its claim
  to its report (a pause, a cancel or a worker that died ends it, the last
  at its lease). The item report shows it per run in a Time column and in
  total, beside the agents' own time; the item's preview shows the total
  next to the cost and tokens. Runs from before show their agent's time,
  marked "agent".

### Changed

- A worker whose branch-checkout clone holds files no run left on the
  default branch takes none of the workspace's runs until they are gone:
  its health check now marks the workspace unhealthy, so another worker
  takes them, where each run used to fail asking for a person.

## [0.49.0] — 2026-11-23

### Added

- Desktop notifications in the dashboard. The bell in the header turns
  them on for the browser it is clicked in. While the dashboard's tab is in
  the background, each item that comes to wait for you (plan approval,
  sign-off, blocked or failed, again too when it comes back) shows a
  notification, and clicking it opens the item; more than three at once
  are one notification that opens the Needs you queue. They need the
  dashboard on https or localhost.

## [0.48.0] — 2026-11-21

### Added

- A person acts on an item from its card. For a key with inbox write and
  the approver permission, the card holds a button per action the item
  allows now (send to the agents, review the existing branch, approve,
  request changes, answer, retry, sign off, check new commits, ask for a
  second opinion, reject) and the inputs they take: the open questions, the
  plan to pick when there are several, open findings to send back and a
  note. The system sends the pressed button back to `POST /api/inbox/card`,
  which carries the action out as the request's person (recorded via
  `card`) and answers with the card after it. An action on a card that
  changed since it was drawn is refused with 409. A second opinion is
  offered only where the workspace has a default runner for it.
- The reference may be given in the address: `POST
  /api/inbox/card?ref=JOB100235`, with the body optional, so a system can
  fill it into the address it is set up with.

### Changed

- Cards show where the item is (Plan → Plan approval → Implement → Checks
  → Review → Sign-off) and lay their parts out as titled sections. At plan
  approval each plan is shown in full as its planner wrote it, with the
  questions it asked and, for several plans, the comparison.

## [0.47.0] — 2026-11-20

### Added

- Another system can show an item as a card on its own record:
  `POST /api/inbox/card` takes the system's reference and answers with the
  item's status, whether a person must act, a one-line summary, a key that
  changes only when something new happened, and an A2UI 1.0 surface (the
  basic catalog) the system draws with its own components: the plan and its
  questions at approval, why the work stopped, the pull request, checks,
  reviews and open findings at sign-off. A key that may read the inbox may
  ask for one. See "Show the item as a card" in
  docs/guides/external-systems.md.

## [0.46.0] — 2026-11-20

### Added

- Runs record what their agents used: tokens (input, read from and written
  to the cache, output, reasoning), turns, and how many times and for how
  long the worker ran the agent. Each count is kept per model where the
  runner names the model, and summed over the run's agent calls and
  retries. Claude Code, codex, opencode and antigravity report tokens.
  Any other count a runner reports is kept under its own name. The item
  preview shows the tokens beside the cost (hover for every count). The
  item report lists them per run and in total, and the run log notes them
  for each agent turn.
- The item preview's Report button opens the report in a dialog, full or
  summary, with Copy as Markdown and Download .md in it.
- The dashboard's times say when, not only how long ago. A recent one is
  relative ("12m ago", "3h ago"); an older one shows the day or the date:
  "yesterday 14:05", "Mon 14:05", "12 Nov 14:05", "12 Nov 2025", in the
  browser's locale and time zone. Hover over a time for the exact moment
  with its time zone. Waits still read as durations ("waiting 2d 4h").
- The item report's model column names the model the runner reported. A
  codex account that names no model shows the one codex picked, read from
  codex's session file.

### Fixed

- Copy as Markdown in the plans dialog now works in Safari, which refused
  a clipboard write that started only after the plans were fetched.

## [0.45.2] — 2026-11-19

### Fixed

- The codex sandbox check from 0.45.1 held codex back on hosts where its
  sandbox works. With codex installed from npm, the sandbox starts
  through a helper codex creates in `CODEX_HOME`, and codex refuses to
  create it in a temporary folder, where the check had put its own
  `CODEX_HOME`. The check now uses the runner's own `CODEX_HOME` (its
  first account's login folder), as a run does.

## [0.45.1] — 2026-11-19

### Fixed

- On a Linux host that does not allow unprivileged user namespaces, codex's
  sandbox cannot start, so every command a codex agent ran failed. Its
  review was written without reading the change, and the run still
  finished. The worker now checks that codex's sandbox starts (the stage
  check, and `skopos worker check`). Where it cannot, the codex runner's
  runs are held back on that worker, with the reason on the Workers page,
  and go to a worker where the sandbox starts. A codex run in a wrapper is
  not held back.

## [0.45.0] — 2026-11-19

### Added

- Commits a developer adds to an item's branch between the stages are taken
  in. Pushed to origin, or, with `checkout = "branch"`, made in the
  worker's clone without pushing: a review or QA run that finds them tests
  nothing and hands back. An implement run then checks the branch as it is
  (setup, the checks, a fix round when a check fails, the push) without an
  agent turn, and review and QA run again on the new head. The Implement
  step and the item report name the commits it took in.
- At sign-off, the worker that implemented an item looks at its branch
  between runs. Commits added after review and QA are named on the
  sign-off card as not reviewed or tested, with a **Check the new commits**
  button (`POST /api/inbox/{id}/check-commits`, listed in the item state's
  actions). The worker reports them to `PUT /api/inbox/{id}/branch-tip`.

### Fixed

- `worker check` and `worker install` refused a codex account that logs
  in with `CODEX_ACCESS_TOKEN` in its `env`, because its login directory
  holds no `auth.json`. Codex reads that token from its environment, so
  such an account needs no login there.
- Reviews and QA tested whatever the branch held when a worker got to
  them, so a commit pushed after the implementation was tested in its
  place, and the sign-off card still said the implemented commit had been
  checked. Review and QA runs now carry the implemented commit and test
  exactly that one. If the agent moves the checkout while it runs, its
  result is not used and the run is tried again. A branch rewritten so it
  no longer holds the commit stops for a person. The sign-off card counts
  only the reviews of the commit being signed and names any that ran on
  another.

## [0.44.0] — 2026-11-19

### Added

- The item view has a copy button beside the branch name. For an item
  named only by a reference, it copies the branch its runs used, once
  there is one.
- `skopos worker check` and `worker install` refuse a Codex or Claude
  account that was never logged in: a `CODEX_HOME` (or `login_dir`) that
  is missing or has no `auth.json`, or a `CLAUDE_CONFIG_DIR` (or
  `login_dir`) that is missing or, outside macOS, has no
  `.credentials.json`. The message names the login command to run as the
  worker's user. Accounts on an API key are exempt. A running worker only
  logs it.
- Implementations, reviews and QA list what they did, with an outcome for
  each entry. An implementation lists the verifications it ran, and the
  ones it could not run with the reason. A review lists what it checked
  and against what. QA lists its scenarios with the screen or command, the
  values used and what happened. The item view counts them on each step
  ("13 scenarios: 12 passed, 1 skipped") and lists every entry in the
  step's details. The item report shows them under each run. The list is
  in the run's `observed.work`.

### Changed

- Once a worker has a branch for an item, the item's edit form shows that
  branch and the field is read-only.

## [0.43.1] — 2026-11-19

### Fixed

- With `checkout = "branch"`, a run after an implementation (QA, a branch
  check, a resumed round) skipped setup because the clone counted as set
  up for the branch's new head. Setup is now skipped only at the head it
  ran at, so commits made after it (a new migration, a dependency change)
  get set up before the next run uses the clone.

## [0.43.0] — 2026-11-19

### Changed

- A workspace's `mcp_servers` now applies to reviews, branch reviews,
  second opinions and QA as it does to plan and implement: those runs may
  call the allowed MCP tools too, except what `mcp_deny` names.
- `blackboard_read` returns the knowledge bundle once, as text with each
  entry's id, and at most 32 KB of it: the branch's own entries first, then
  the newest, with a closing line saying how many were left out and how to
  narrow the read (`q`, `entry_type`, `author`). It no longer adds the same
  entries again as JSON. `skopos_context` holds the same bounded text and
  says how many entries it shows.

## [0.42.0] — 2026-11-19

### Added

- A worker clones a repository itself: a repo in its file without a `path`
  is cloned into `<state_dir>/clones/<workspace>`, in the background, from
  `clone_url`, else the push URL, else `https://<workspace>.git`. Until the
  clone is there the workspace is unhealthy for that worker, so its runs
  go elsewhere or wait; a failed clone is tried again later. A clone the
  worker made and no longer serves is removed a week after. `clone_url` is
  also a workspace config field on the server and in the dashboard's form;
  it is a command field, taken from the server only with `server_commands`.
  `skopos worker init` asks for an existing clone only (Enter leaves it to
  the worker), and `worker check` says which clones the worker will make.
- The worker's own fetches, `ls-remote` calls and clones send the push
  token, as the push does, so a private repository needs no other git
  credential on the machine. Only to the push URL's host, with TLS
  verified and no `insteadOf` rewrite in git's config, never in an
  agent's, a setup's or a check's environment.

## [0.41.0] — 2026-11-18

### Added

- opencode 2 runs (2.2.3 and later). Each run gets a private opencode
  server, never the shared background service, so its tools run with the
  run's environment and inside its wrapper. The stage's permissions and MCP
  servers are written to the run's own opencode config, the hard denies
  again as policies the agent's rules cannot lift, and skills and plugins
  are turned off. An account's effort goes on the model as its variant.
  opencode 1 runs as before; `worker check` refuses opencode 2 before 2.2.3
  and anything newer than 2.
- Codex runs get MCP command servers where something contains the whole
  run: a wrapper, or a host that is a container. The server's env values
  travel in the codex process's environment, never on its command line.

### Changed

- One rule for MCP command servers across runners: a run whose only
  boundary is the runner's own sandbox (Claude Code's sandbox settings,
  Codex's sandbox) gets its http servers only, since the agent CLI starts
  a command server outside that sandbox. A wrapper rule or `contained_by`
  gives every runner its command servers; a run nothing claims to contain
  gets them as before. The run's log names each server left out.

### Fixed

- A codex run on Linux could not read a worktree that sits in a temp
  directory (`$TMPDIR` or `/tmp`): its profile closes those, and on Linux
  that hid the worktree too. The temp directory the worktree is in now
  stays open.

## [0.40.3] — 2026-11-18

### Fixed

- The stage check held back a stage whose tools allow a shell builtin such
  as `Bash(cd:*)`: it looked for `cd` on the PATH, where Debian has none.
  Builtins (`cd`, `source`, `export`, `pushd` and the like) are no longer
  looked for.

## [0.40.2] — 2026-11-16

### Added

- The item preview's tracker ends with a Merge step once the item is
  signed off: merged (with the date, the merge commit and a link to the
  pull request), closed without merging, or still open 30 days later; until
  the worker reports, it says the pull request is watched. The done list
  shows the same as a badge, items carry it as `outcome`, and the item
  report says what became of the pull request.

### Fixed

- The item preview showed the status twice ("Done" and "done"); the raw
  status now shows only where no step summary says it.

- The dashboard shows a date with the time where it showed only the time:
  API keys (created, last used), blackboard entries, webhooks and their
  deliveries, and code index builds. The year shows for dates outside the
  current one.

## [0.40.1] — 2026-11-16

### Added

- What became of a signed-off item's branch: the worker that implemented
  it watches the pull request and reports when it is merged (with the
  merge commit and time) or closed without merging, or that it is still
  open 30 days after sign-off. `GET /api/inbox/{id}/outcome` reads it;
  `PUT` is the worker's report (never a run's token). Recorded for the
  rules and analyses to come; nothing decides on it.

## [0.40.0] — 2026-11-16

### Added

- `skopos worker check` and `skopos worker install` run the stage check
  with the service's PATH, home folder and env file, and list what the
  worker would hold back (a sandbox that cannot start, a command not on
  the PATH, a push token the remote refuses) apart from the problems that
  keep it from starting. Run as root for a worker that runs as another
  user (`install --system` under sudo), it says to run the check as that
  user instead; when the server's config could not be read, it says it
  covered the worker's file only.
- `skopos workspace config propose` reads a checkout of the repository and
  proposes the workspace's kits, setup, checks and (on github.com) push
  block, with the file each one comes from. `--save` adds only the fields
  neither the workspace nor its groups set. It refuses a workspace with no
  config on the server, whose fields still come from its workers' files,
  unless `--manage` is given (import the files' fields first). It reads
  the files git tracks, as a worker's clone holds them; examples,
  fixtures, tests, documentation sites and hidden folders are not read as
  the repository's project.
- A `mago` kit (the mago PHP linter); a repository with `mago.toml` is
  proposed it. Its check is left to you.

### Changed

- **Needs you** is one queue across every workspace the key reaches,
  whichever workspace is picked, and so is its count. It lists the longest
  wait first; each row says what it waits for and since when ("Sign-off ·
  waiting 3h") and has a button for the next step. Items carry
  `status_since`, when they entered their status.
- Runs record what they observed (`observed`), for rules and analyses to
  come; nothing decides on it yet. An implementation or a branch review
  records its change: each file with its git status and line counts. A
  plan records its size, its step count and the impact the planner now
  declares: irreversible steps, changes of behaviour, and work the item
  did not ask for.

## [0.39.2] — 2026-11-16

### Changed

- A pull request's text is about the change only: the implementer's summary
  and the plan's steps, then one line naming the item. What the implementer
  notes about the run itself goes on the item, under "Notes on the run",
  never into the pull request.
- The implementer and the check-fixing round stage the files they changed
  by name instead of `git add -A`.

### Fixed

- On a server with the lean MCP tool list (`lean_tools`), a run's agent can
  reach its stage's other tools through `tool_search` and `execute_tool`: an
  implementer could not mark its plan's steps done.

## [0.39.1] — 2026-11-16

### Fixed

- The key dialog lists the workspace groups when it is opened from the
  Keys view; they appeared only after visiting the Workspaces view.
- The stage check's reasons are shorter, and the server keeps up to 1,000
  bytes of a worker's reason: a stage held back for two reasons (the
  sandbox and the push token) shows both in full on the Workers page.

## [0.39.0] — 2026-11-16

### Added

- Kits: ready-made toolchain parts, named once for a workspace or group
  (`kits = ["go", "golangci-lint", "task"]`, given to every stage) or in a
  stage block (added for that stage): go,
  golangci-lint, node, bun, php, python, dotnet, scriptling, task, make and
  github. Each gives the stage its tools inside Claude Code's sandbox, with
  the kit's hosts and cache folders; credential files under the home
  folder are unreadable to the sandboxed commands, as are the worker's own
  env file and config. On a worker whose host is a container
  (`contained_by`, a knot space), under a wrapper or under the worker
  file's own sandbox, kits give only their tools; a codex or opencode run
  gets none of them. A planner given commands plans in a worktree of its
  own, never in the clone. `skopos kit list`,
  `GET /api/fleet/kits`, and tick boxes in the dashboard (Server config →
  Toolchain, and each stage's form).
- The stage check: before a worker takes a workspace's work it checks that
  Claude Code's sandbox can start (bubblewrap, socat, a `/proc` mount on
  Linux), that the commands a stage is given are on the PATH runs get,
  that the kits' cache folders exist (it creates them), and that the
  remote takes the push token. A failure holds back only the stage it
  concerns on that worker (executor `none:check`), with the reason on the
  Workers page and on a run that waits for it.
- `worker.sandbox_nested`: Claude Code's sandbox in its nested mode, for a
  worker in an unprivileged container (an LXC on Proxmox) that refuses a
  new `/proc` mount.

### Changed

- A push the remote refused for its credentials (401, 403, "Permission …
  denied", "Authentication failed", or a GitHub token without the
  `workflow` scope for a change to `.github/workflows`) is no longer
  retried: the item blocks at once with the reason, naming the token's
  variable. GitHub's rate limits are still retried.
- From the second retry on, the worker that failed a run is kept off it for
  5 minutes, not 30. On a workspace with one worker, the last attempt comes
  10 minutes after the second failure.

## [0.38.2] — 2026-11-16

### Fixed

- The Workers view lists under Workspaces only what a worker serves now;
  workspaces it ran work in before are listed apart, as "Earlier runs in".

## [0.38.1] — 2026-11-16

### Added

- The dashboard's key dialog sets the Worker, Approver, Admin and Delegate
  permissions.
- The Workers view says when another API key polls under a worker's id,
  and the worker logs it once.

### Changed

- A worker's row passes to the key polling under its id once the key it
  belongs to is revoked or deleted (audit `worker.adopt`). A worker moved
  to a new key no longer shows stale and offline in the Workers view, and
  its labels apply again.

## [0.38.0] — 2026-11-16

### Added

- **A plan approved automatically when the planner asks no question.** An
  item's `auto_approve_plan` (the item form's "Approve the plan when it has
  no questions", `#auto` in a Slack capture, `auto: on|off` in the item's
  thread, `skopos inbox add|update --auto-approve on|off`, the API and the
  inbox tools) has the server approve the plan when its run finishes, the
  planner asked no question, the round has one plan and it is not a re-plan
  you asked for. The implementation then starts; the branch still comes to
  you at sign-off.
  - Only an approver switches it, on any item, and the change is audited.
  - The approval is recorded as "auto (set by <who switched it on>)", via
    `auto`. The plan gate opens without a "Plan ready" message or waiting
    events; Slack says "Plan approved automatically" with the steps.
  - A plan something held waits at the gate as before, and the gate message
    and the item's timeline say why (`inbox.auto_approve_held`). An
    amendment from the implementer and a panel's candidates always come to
    you.
- **Why this plan.** An approval takes an optional reason for the plan
  chosen: the "Why this plan" box when several planners wrote one, a `why:`
  line inside `approve <n>: …` in Slack, `skopos inbox approve --reason`,
  `reason` in the API. It is kept with the approval and in the item report,
  and the implementer does not read it.
- **Item templates.** A template holds a title, a text, tags, needed worker
  labels, the agents switch and the automatic plan approval, for a
  workspace (its approvers) or a group (root); a workspace's own is used
  before its group's. `{date}`, `{month}`, `{year}` and `{workspace}` are
  filled in when an item is started.
  - Held in Settings → Templates, with `skopos workspace|group template`,
    or at `/api/workspaces|groups/{id}/templates`.
  - An item is started from one with the item form's template picker,
    `new <workspace>: template <name>` in Slack, `skopos inbox add
    --template <name> [--extra …] [--queue]`, or `template` on `POST
    /api/inbox`; what the request gives is used instead of the template's,
    and the item records the template and its revision.
  - Starting from a template that approves plans automatically needs the
    approver permission; `--auto-approve off` keeps it off for one item.
- **Schedules.** A schedule starts an item from a template on a rhythm and
  queues it, for a workspace or for each workspace of a group: `monthly`,
  `weekly`, `daily`, `hourly` or five cron fields, in a timezone.
  - Workspaces → Schedules in the dashboard (New, Run now, Pause, Edit,
    Remove), `skopos schedule list|set|pause|resume|delete|run`, and
    `/api/schedules`.
  - Each occurrence starts at most one item per workspace, also across a
    restart; occurrences missed while the server was down fire once. While
    the item a schedule started earlier in a workspace is still open, it
    adds none there.
  - A schedule fires only while the key of whoever last saved it is still
    an approver for the workspace.
  - Slack notes in the item's thread that a schedule started it, and says
    when a schedule started nothing and why.
- **"Nothing to do."** The planner can report that routine work is not
  needed now, with what it checked, instead of writing a plan. An item
  whose plan is approved automatically is then closed as done without
  changes (`item.closed` with outcome `nothing_to_do` and the reason; a
  "Nothing to do" message in Slack). Any other item waits at the gate with
  the reason, and an approval there is refused.
- **The count of automatic approvals.** `skopos inbox summary` and `GET
  /api/inbox/summary` count, per workspace and template over a period, the
  plans approved automatically, how many of those items were signed off
  with no input from you, the plans held for you by reason, and the items
  closed with nothing to do.

## [0.37.0] — 2026-11-15

### Added

- **An item's report: its record as one document.** `GET
  /api/inbox/{id}/report`, `skopos inbox report --id <item>`, and Report
  and Copy summary in the dashboard's item preview give, in the order
  things happened: the brief, the approved plan and who approved it,
  questions and answers, every decision a person took (start, plan
  approval, change requests, retries, waived findings, second opinions
  asked for, sign-off) with its notes, each implementation with its setup
  and checks, the reviews, what became of each finding, and each run's
  runner, model, provider, executor, worker and reported cost.
  - `format=md` (the default), `html` (a fragment of plain elements) or
    `json`. For Markdown and HTML, `level=full` (the default) holds every
    plan, review and section verbatim, and `level=summary` is short enough
    for a comment. JSON is the whole record at either level.
  - The report is available in any state of the item. It is built from the
    item's records when asked for and stored nowhere, so a system that
    keeps reports fetches one when it receives `item.closed`: the server
    deletes a done or discarded item once it is older than the retention.
  - A key limited by capabilities needs `plans:read` and `runs:read`
    beside the inbox, or the answer is `403`; the `integration` preset has
    both. A run's own token is refused.
  - A plan that was amended after its approval is shown as the approved
    plan, with the steps of the revision in force. Runs that recorded no
    provider are counted beside the provider list.
  - Copy summary puts the summary on the clipboard as HTML and as Markdown.
- **Slack: the labels an item needs of a worker.** A line `needs: stock,
  plant-2` below a `new:` capture's first line sets them; the line is
  taken out of the item's text, and a list that is not valid creates
  nothing. In the item's thread, `needs: stock` sets them, `needs: -`
  clears them and `needs` shows them, applied at once and audited as an
  edit from Slack. The confirmation warns when no worker serving the
  workspace has the labels.

### Changed

- **A Slack capture's title is its first line** (was the first 80
  characters of the whole message).
- **Dependency updates:** `modernc.org/sqlite` v1.62.0, `gotreesitter`
  v0.57.0, `paularlott/mcp` v0.35.2. On the dashboard's build side,
  `tailwindcss` 4.3.5 and `vite` 8.3.7. In the release workflow,
  `sigstore/cosign-installer` v4.1.3 and `docker/login-action` v4.8.0.

## [0.36.0] — 2026-11-15

### Added

- **A workspace can name the stages in which an item's needed labels
  bind.** `skopos workspace|group pipeline set --needs-stages implement,qa`
  (Workspaces → Settings → Options in the dashboard, `needs_stages` in the
  pipeline settings and in a fleet file) keeps an item that needs a label
  on a labelled worker for those stages only; its other runs go to any
  worker serving the workspace. The stages are `plan`, `implement`,
  `review` and `qa`. Nothing set, or `all`: every stage, as before.
  - A review of an existing branch counts as `implement` (it runs setup and
    checks), a second opinion as `review`, and the merge and comparison of
    a plan round as `plan`.
  - A workspace's own setting is used in place of its group's; two groups
    setting it for one workspace is refused, as for the other pipeline
    defaults. A change is audited with the pipeline's other changes.
  - A waiting run is marked stranded for a missing label only in a stage
    the labels bind.

## [0.35.0] — 2026-11-15

### Added

- **Worker labels: an item can name the workers that may work on it.** A
  worker gets labels on the server (`skopos worker label --id <worker> --set
  stock,plant-2`, Workers → Details → Labels in the dashboard, `PUT
  /api/workers/{id}/labels`), and an item names the labels it needs
  (`skopos inbox add --needs stock`, the "Needs a worker labelled" field of
  the item form, `needs` on `POST /api/inbox` and `PATCH /api/inbox/{id}`,
  the `inbox_create` and `inbox_update` tools). Every run of such an item
  (plan, implement, review, QA, second opinion) is handed only to a worker
  with all of its labels; an item that needs none goes to any worker
  serving the workspace.
  - Labels are held on the server per worker id: the worker's config has no
    setting for them. Root, or an approver whose scope covers every
    workspace the worker serves, sets them; the worker's own key cannot. A
    change is audited as `worker.labels`.
  - An item's `needs` is approver-only once the item is in the agent
    workflow, and a change is audited with the item's other edits.
  - A change to a worker's labels or an item's needs applies to runs that
    still wait. An interrupted run whose worker no longer has the labels is
    taken over by a worker that has them, and a retry does not wait for a
    worker that lacks them.
  - A waiting run no worker serving the workspace has the labels for is
    marked stranded after two minutes, with the missing labels in the
    reason.
  - `GET /api/workers` carries each worker's `labels`; items, runs and
    `GET /api/inbox/{id}/state` carry `needs`. The Workers page shows a
    worker's labels on its row, and items show a "needs …" badge.
  - The inbox list is filtered by what items need: `skopos inbox list
    --needs stock`, `GET /api/inbox?needs=stock` and `needs` on the
    `inbox_list` tool return the items that need every label named (`*`:
    every item that needs a label). In the dashboard, pressing an item's
    "needs …" badge lists only the items that need the same labels. The
    CLI list shows each item's needs.
- **`skopos impact` and `skopos call-tree` take `--depth`** (1 to 10,
  default 3). The documentation gave the flag, and the commands refused it.
- **`skopos worker pause` and `skopos worker resume` take `--server-url`
  and `--api-key`.** Both commands read the two options, but the command
  line refused them, so the server and key could only come from the
  environment or the config.

### Changed

- **`--help` names every argument a command takes.** The usage line reads
  `skopos key edit [flags] <id>`, and an Arguments section says what each
  one is. This covers the key, group, webhook, index and code query
  commands and `skopos worker runner test`.
- **A missing argument is reported by name**, for example `missing required
  argument: id`, followed by a line that points at `--help`. The same line
  follows an unknown flag and a surplus argument. Before, `skopos key edit`
  without an id printed a usage line that left out most of its flags.
- **`--server-url` has a description** on the blackboard, inbox, plan and
  index commands.
- `skopos key edit --help` describes the command as changing a key's name,
  scope, permissions or capabilities.

## [0.34.0] — 2026-11-14

### Added

- **A workspace can be removed in the dashboard** (root): Workspaces →
  Settings → Workspace → Remove workspace, with a second press to confirm.
  It leaves the list, and its pipeline settings, briefs and server config
  are deleted. Its items, plans, blackboard entries and sessions are kept,
  and it is listed again when an agent next reports under it.
- **Search and stars on the Workspaces page.** The search box matches a
  workspace's name, id or group. A starred workspace is listed first, there
  and in the workspace switcher. Stars are kept in the browser.

### Changed

- **The Workspaces page lists each workspace as a row of its own.**
- **One Settings dialog for a workspace, and one for a group.** The Edit
  and Pipeline buttons are one button. The dialog has the Stages, Options,
  Briefs and Server config tabs as before, and a Workspace tab (name, Git
  URL, group allocation) or a Group tab (name, description, members,
  patterns) for the root key. Each tab still saves on its own.
- **The dashboard no longer registers workspaces itself.** The server
  registers a workspace when an agent reports under it. Before, an open
  dashboard registered every workspace in its session list again, which
  undid a removal.

## [0.33.0] — 2026-11-14

### Added

- **Codex runs get the skopos tools and the run's MCP servers.** A Codex
  planner or reviewer can read the code index and the blackboard, record
  findings, and call the http MCP servers of its run: the worker's
  `mcp_config` or the ones the server holds for the workspace.
  - **http servers only.** A `command` server is left out of a Codex run,
    and the run's log says so.
  - **Header values are never on the command line.** A server's address
    is, so a server whose address carries user info or one of the run's
    secrets is left out.
  - **Only the tools the stage allows exist for the run,** less `mcp_deny`.
    A deny pattern needs that server's tools allowed by name.
  - The agent's shell is as before: no network, none of those variables.
  See the worker reference's Codex section.
- **MCP servers are managed in the dashboard.** Workspaces → MCP servers
  for runs lists the definitions for admins, with whether each secret is
  set and which configs name the server, and creates, edits and deletes
  them. A secret's value is typed into the server's form and never shown
  again. Before, definitions and secrets could only be set from the CLI.
- **Briefs on the server.** What a pipeline member with a focus is told
  can be held on the server, per workspace or group, instead of committed
  as `.skopos/focus/<name>.md`. One on the server wins over the
  repository's file of the same name, and a workspace's own over its
  group's. See `docs/configuration.md#briefs-on-the-server`.
  - **Where:** Workspaces → Pipeline → Briefs,
    `skopos workspace|group pipeline brief list|show|set|delete`, and
    `/api/workspaces/{id}/pipeline/briefs` (the same under `/api/groups`).
  - **From the next run,** with no commit and no restart: a run gets its
    brief when a worker claims it, and its log says where the brief came
    from.
  - **Every save is a revision,** with who and when; the audit log records
    each change with its size and hash.
  - **Permission:** an approver in scope for a workspace, root for a group.
  - **Workers** older than this release get no runs of a workspace that
    holds a brief on the server, its own or a group's.
- **QA tests the change.** A QA run now has its own prompt: test the change
  as its users would, against the item and the approved plan, and report
  each failed scenario as a finding with the steps to repeat it. Before, QA
  ran the review prompt. See
  `docs/configuration.md#qa-testing-the-change`.
  - **It runs where the code can run:** at the pushed commit, after the
    repository's `setup`. With `checkout = "branch"` that is the clone
    itself, with its local configuration, put back on the default branch
    afterwards; otherwise a worktree of its own.
  - **Your instructions per repository** are the QA member's focus brief
    (`qa=e2e@claude` reads `.skopos/focus/e2e.md`).
  - **It asks when it cannot test.** With no system, credentials or tool to
    test with, QA stops with questions and the item waits for you. Your
    answer starts QA again on the same commit; the implementation is not run
    again.
  - **Scenarios:** the item's `qa — <runner>` section lists every scenario
    with its result.
  - **`qa_timeout`** (30 minutes by default; worker file and workspace
    config).
  - **`redact_files`** in a worker's repo block names credential files in
    the clone; their secrets are replaced in every run log and in what QA
    reports.

- **Each pipeline run gets its own skopos credential.** The server mints a
  token when a worker claims a run, and the worker hands it to that run's
  agent for the skopos MCP tools. It reaches only the run's own workspace,
  works only while that attempt is claimed or running, and is recorded as
  `run <id> (<runner> on <worker>)`. A report, a pause, a retry or a
  cancel ends it at once. Before, every agent run on a worker shared one
  agent key, so a run on one repository could read the code index and
  blackboard of every repository the key covered. Nothing to configure:
  `SKOPOS_AGENT_KEY` stays only as the fallback for a server older than
  this release, and the worker says in its log when it is no longer used.
  See `docs/concepts/api-keys.md`.
- **Runner policy: which runners may work on which workspaces.** A policy
  is a list of allow rules by provider (who receives the code), model,
  agent CLI and stage, set on a workspace, a group, as a fleet default, or
  as a fleet ceiling nothing may go beyond
  (`skopos policy set --group acme --allow provider=anthropic`). A runner
  must be allowed at every level that applies. Without a policy nothing
  changes. See `docs/concepts/runner-policy.md`.
  - **Checked at every claim, with what the worker reports.** Workers now
    send the CLI, model, endpoint and provider of each runner; the server
    resolves the one runner of each run, checks it and records the runner,
    the policy revision and those facts on the run. opencode with a local
    model and opencode with GLM are told apart by where they send code.
  - **Second opinions** from a runner the policy refuses are turned down
    (403, reason `policy`).
  - **A queued run no worker may take** is marked stranded, with the
    reason, on the item and in the audit trail.
  - **Saving a policy that would strand configured runners** is refused
    and lists them; `--force` saves it anyway.
  - **Embeddings are covered too.** A workspace whose policy doesn't allow
    the embeddings endpoint's provider isn't embedded, and its vectors are
    dropped. `codeindex.embeddings.provider` declares the provider when it
    can't be derived from the URL (`local` for a model on another machine
    on your network): set it before the first policy.
  - **Containment as a rule.** `executor=isolated` allows a runner only
    where something confines the run itself: a stage wrapper, or a runner
    whose own lockdown is a sandbox (codex on macOS). `executor=contained`
    also accepts a worker whose host is a container. Claude Code's sandbox
    settings meet neither; a rule names them (`executor=sandbox:*`).
    `--allow provider=zai,executor=isolated` lets GLM work only on workers
    that wrap it. Workers report what contains a run per workspace, stage
    and runner; the claim matches on it and records it, and the worker
    compares again before it starts the run. When a run reports another
    executor than the claim matched and the policy doesn't allow it, the
    run is recorded as failed and the difference is audited
    (`run.executor_mismatch`).
  - **Policies are stored as revisions** that are never changed, and every
    change is an audit event with who, the old and new revision, and the
    rules. A change in what a worker reports is audited as well.
- **An admin permission for keys** (`skopos key create --admin`,
  `key edit --admin|--no-admin`). It gates policy changes, at three
  levels: a workspace (the key has it in scope), a group (the key reaches
  every workspace in it) and the fleet (the key reaches all workspaces).
  The root key passes every level.
  A group that takes in workspaces by pattern needs a key that reaches all
  workspaces: what is set on it also binds the ones that register later.
- **The dashboard shows where each runner sends code and what contains
  each worker's runs** (Workers view), the policy that applies to a
  workspace (Pipeline dialog), and runs waiting for an allowed runner.
- **`worker.contained_by`** names the container a worker's whole host is
  (a Knot space, a VM). Stage profiles may then grant tools and env
  without a wrapper, and unverified runners run without one.
- **Wrapper placeholders `{gitdir}`, `{login}`, `{rundir}` and `{cli}`:**
  the clone's git directory, the account's login directory (`login_dir`
  on the account, else the directory its CLI uses), the run's own
  directory and the directory of the agent CLI. A wrapper that uses one
  the worker has no value for fails the run before the agent starts.
- **A bwrap stage profile** in `docs/deployment/worker.md`, with a test
  that runs it on Linux: the run keeps its worktree, its commits, its
  login and its run directory, sees no other clone, no state directory,
  no env file and no other account, and can't change the clone's git
  config or hooks.
- **`skopos worker runner list` shows what contains each runner's runs**
  per workspace (`runs in:`).
- **Workspace config on the server.** A workspace's shared settings —
  branches, `setup`, `checks`, `preflight`, timeouts, push settings,
  `mcp_deny` and `mcp_servers` — can be held on the server instead of in
  each worker's file: `skopos workspace config show|set|clear`, or the
  Pipeline dialog. A workspace with a config of its own is managed: every
  worker takes those fields from the server and ignores the same fields in
  its file. A workspace without one works as before. See
  `docs/concepts/workspace-config.md`.
  - **Group defaults:** `skopos group config set` gives a group's managed
    workspaces defaults, field by field. A group never makes a workspace
    managed on its own, and two groups may not set the same field for a
    workspace both contain.
  - **Each run names its config.** The claim records the revision in force
    as the run's `config_rev`; the worker fetches exactly that revision
    and runs under it, and
    `GET /api/workspaces/{id}/config/{rev}` returns it unchanged later. A
    run whose config cannot be fetched is retried, not run with other
    settings.
  - **Commands are opt-in per worker.** `setup`, `checks` and `preflight`
    come from the server only on a worker with
    `worker.server_commands = true` (`skopos worker init` sets it for a new
    worker). Every change to them is recorded in full, and the worker logs
    each one it applies.
  - **Admin permission:** saving a workspace's config needs an admin key
    with the workspace in scope; a group's, one that reaches every
    workspace in it. Recorded as `config.update` / `config.delete` with
    the old and new revision and the fields changed.
  - **A config a worker cannot use** (it pushes, and the worker's file
    names no `push.token_env` for the repo) keeps the workspace out of that
    worker's claims, with the reason.
  - **A worker older than this release gets no runs of a managed
    workspace** (it would run them from its own file) and shows as
    unhealthy for it until it upgrades.
  - **A `mcp_deny` in a worker's file stays in force** for a managed
    workspace, added to the workspace's list.
- **Runner definitions.** `skopos runner set claude-opus --kind claude
  --model opus --effort high --provider anthropic` defines a runner once
  for every worker. A worker account can then name only its CLI
  (`kind = "claude"`, with optional `models = ["zai-coding-plan/*"]`) and
  feeds every defined runner of that kind. An account that names a runner
  keeps working, and takes the definition's model and effort when the
  server defines that name. A worker whose endpoint contradicts the
  declared provider does not offer the runner. The dashboard's pipeline
  dialog suggests defined runners before any worker offers them.
- **The run configuration as one file.** `skopos config export` writes
  runner definitions, groups, policies, pipelines and workspace config as
  one TOML file; `skopos config apply <file>` makes the server match it
  and `--plan` lists what would change. A workspace or group in the file
  gets exactly what the file gives it; what the file does not list is left
  alone. Every change is checked against the server before anything is
  written, and the apply is recorded as `config.apply` with the file's
  sha256 and git commit.
  - **`--force`** saves a policy that strands runners, and nothing else.
  - **`--drop-in-use`** deletes a wrapper or MCP server the file leaves
    out although a workspace or group outside the file still uses it. An
    MCP server goes with its stored secrets, and the plan says so.
  - Each config in the file is checked against what the same file leaves
    for the other owners it lists, so a field can move between a workspace
    and its group in one apply.
- **`skopos workspace config import --from <worker config>`** proposes the
  server config a worker's file describes (and, with `--runners`, its
  runner definitions), shows the difference and applies it with `--yes`.
  Two files that disagree about a workspace are a conflict, shown and not
  imported.
- **`skopos worker check` asks the server** for the runner definitions and
  each workspace's config and checks the merged result.
- **The workers view shows** whether a worker takes commands from the
  server and which runner definitions it holds.
- **Stage capabilities on the server.** A workspace's or group's config can
  say what each stage's agent is given: `stages.plan`, `stages.implement`,
  `stages.review` and `stages.qa`, each one block of `tools`, `env` and
  `settings`
  (`skopos workspace config set --set 'stages.implement={"tools":["Bash(npm run:*)"]}'`).
  A managed workspace's stages come from there instead of from each
  worker's profiles. See `docs/concepts/workspace-config.md#stages`.
  - **One block per stage:** a workspace's block replaces its group's for
    that stage whole.
  - **What contains a stage stays the worker's.** `contained_by`, and a
    `wrapper`, sandbox settings and `permissions.deny` rules in the
    worker's file, are kept; only the tools, env and other settings of the
    file's profiles are no longer used.
  - **Given only where something contains the run.** A worker where
    nothing contains a stage the server gives tools or env takes no run of
    that stage, and says so.
  - **A block a worker cannot use** (a `${NAME}` it does not declare) keeps
    the workspace's runs away from that worker, with the reason.
  - **Opt-in per worker, like commands:** stage blocks are taken only with
    `worker.server_commands = true`, and every change is recorded in full.
  - **`[worker.vars]`** holds a host's values for `${NAME}` in a stage's
    env and a wrapper's argv. Nothing else is filled in.
  - **A stage's env is for the repository's tools.** It may not set proxy
    or endpoint variables, variables that configure the agent CLI or its
    provider, the variables that select an agent's login, credential-like
    names or loader variables, and a variable of the runner's account wins
    over it. Its settings may hold `permissions` and `sandbox` only.
- **Wrappers defined on the server.** `skopos wrapper set opencode-bwrap
  --argv '[…]' --check '[…]'` defines a wrapper once; a stage block attaches
  it by rule, by the runner's kind, provider, model or name
  (`"wrap":[{"kind":"opencode","wrapper":"opencode-bwrap"}]`). It goes
  around the agent and the stage's setup and check commands, and its runs
  record executor `wrapper:<name>:<hash>`, the same on every worker.
  - **`check`** is a command that shows the wrapper can start on a host.
    A worker runs it before it offers the wrapper, and takes no run the
    wrapper is for while it fails. Nothing runs unwrapped instead.
  - **Fleet admins only,** recorded as `wrapper.create`, `wrapper.update`
    and `wrapper.delete` with the argv. Only a worker with
    `server_commands` runs one. A wrapper a worker's own file sets for the
    stage stays in place of it.
  - **In the config file:** `[wrappers.<name>]`, and `stages` in a
    workspace's or group's config.
- **A worker can report that it cannot run a stage with a runner**
  (executor `none:wrapper`, `none:uncontained`, `none:config`). The server
  hands it no such run, and a run no worker can take is marked stranded
  with the reason. This covers a worker's own profile too: a stage it gives
  tools whose only containment is sandbox settings is no longer offered for
  a runner that does not honour them (such a run failed at its start).
- **`skopos workspace config import` carries stage blocks:** the tools, env
  and settings a worker file's profiles give each stage. A profile's
  wrapper and sandbox settings stay in the file.
- **`skopos worker check` says** whether each wrapper the workspaces' stages
  name starts on the worker, and which stages the worker cannot run.
- **The dashboard shows** stage blocks and the wrappers a stage can name in
  the Pipeline dialog, and the stages a worker cannot run in the Workers
  view.
- **MCP servers for runs, defined on the server.** `skopos mcp-server set
  router --url … --header 'Authorization=Bearer ${secret:token}'`
  defines a server once (an http URL with headers, or a command the worker
  runs); a workspace's or group's config gives its runs servers by name
  (`mcp = ["router"]`) and allows their tools (`mcp_servers`). See
  `docs/concepts/workspace-config.md#mcp-servers`.
  - **Credentials are set apart and never shown.** A definition names its
    secrets (`${secret:NAME}`); `skopos mcp-server set-secret <server>
    <name>` stores a value, read from the terminal, piped input or an
    environment variable. No command, endpoint, export or audit note
    returns it, and a credential written into a definition is refused.
  - **A run gets its servers with its claim,** for its own workspace only:
    the worker writes them into the run's MCP file, keeps the credentials
    out of the run's log and removes the file when the run ends. They are
    not part of the config a worker fetches.
  - **Only a worker key is given them.** `skopos key create --worker` (or
    `skopos key edit <id> --worker` for a key a worker already has) marks
    a pipeline worker's key. Any other key with the workspace in scope
    gets no runs of a workspace whose MCP servers the server holds, and
    its worker shows as unhealthy for it with the command to run. A worker
    key cannot hold the approver or the admin permission. The root key
    counts as a worker key.
  - **Once a workspace's config sets `mcp`,** its runs get exactly those
    servers and nothing from a worker's own `mcp_config`; without it the
    worker's `mcp_config` applies as before.
  - **A server that cannot be delivered is left out,** and the run's log
    says why: a secret that is not set, a `command` server for a worker
    without `server_commands`, a variable the worker does not declare.
  - **A server says which workspaces it is for** (`--for
    'github.com/you/*'`), and has to when it names secrets. A config can
    only name a server that is for its workspace, and the claim checks it
    again, so a workspace's admin cannot pull another team's server and
    its credentials into their runs.
  - **What looks like a credential in a definition is refused** unless it
    is a secret: in a header, a variable, a URL's query or path, or a
    command argument.
  - **A secret is for the server it was set for:** changing a server's
    host or command deletes its stored secrets.
  - **Fleet admins** define servers and set secrets
    (`mcp_server.create|update|delete`, `mcp_server.secret_set|secret_unset`
    in the audit log, names only). In the config file: `[mcp.<name>]`.
  - **A worker older than this release gets no runs of a workspace whose
    config sets `mcp`.**
- **Secret-key rotation.** `skopos secret-key rotate` seals every stored
  secret (MCP server credentials, webhook signing secrets) again under the
  server's current key, all of them or none, and is recorded as
  `secret_key.rotate`. To change the key, set the new one as
  `integrations.secret_key` and the old one as
  `integrations.previous_secret_key`, restart, rotate, then remove the
  previous key. `skopos secret-key status` shows which key sealed what; the
  server says at start when stored secrets are under a key it does not
  hold.
- **Key and group changes are audit events:** `key.create`, `key.update`,
  `key.revoke` and `key.delete`, with who did it and what the key may do
  afterwards, and `group.create`, `group.update` and `group.delete`, since
  a group is part of the scope of every key that holds it. A secret is
  never recorded.

### Changed

- **`PROD` is no longer a protected branch by default.** The default
  `protected_branches` are `main`, `master`, `develop`, `release/**` and
  `hotfix/**`, and `skopos worker init` writes that list. A repository
  whose protected branch has another name lists it in `protected_branches`
  (the worker file or the workspace's config).
- **The worker's own git commands name the repository themselves** in a
  run's worktree, and so does the `{gitdir}` a wrapper binds. A run can
  rewrite the files that tell git where a worktree's repository is; the
  worker no longer reads them. `checkout = "branch"` is not covered.
- **A deleted group takes its config, policy, pipeline settings and briefs
  with it.** Before, its config stayed and the wrappers and MCP servers it
  named could not be deleted.
- **A waiting run says why no worker takes it** also when every worker
  serving its workspace holds off: a release that cannot do what the
  workspace needs, a key that is not a worker key, a failing preflight.
- **A QA verdict follows what ran.** A scenario QA reports as failed is a
  finding whatever the verdict says, and a pass with no scenario that ran
  is a QA that did not test: it asks.
- **`skopos workspace config import`** leaves out a workspace the server
  refuses and imports the others, and notes each `${NAME}` in a stage's
  env: on the server it is filled in from the worker's `[worker.vars]`,
  not from its environment.
- **`skopos mcp-server set-secret`** refuses to read a value at a terminal
  whose echo cannot be turned off; pipe it in or use `--from-env`.
- **A server config with a pull request needs a push URL that ends in
  owner/repository,** and `push.remote_url` may be an `srv+https` URL.
- **Before upgrading the server:** run `skopos worker check` with the new
  binary on each worker host. Setup and check commands now run inside a
  stage's wrapper, and runner temporary directories moved under the state
  directory; a wrapper image without the repository's toolchain fails the
  first implement run.
- **The Workers view is a list.** One row per worker: its state and
  version, the run it holds or when it was last seen, its runners and
  workspaces, its run counts, and anything that needs a person (a pause, a
  failing preflight, a runner that means something else on another
  worker). Details folds out the rest: every workspace, where each runner
  sends code, what contains its runs, what it takes from the server. A
  line above the list counts the workers by state. Pause opens a dialog.
- **Plans can be read side by side and exported.** "Read the plans side by
  side" in the item preview opens every plan of a planning round in full,
  one column each: the candidates with their questions, the synthesis and
  the comparison. Columns can be hidden, a candidate approved from its
  column, and earlier planning rounds paged through.
  - **Export as Markdown:** "Download .md" and "Copy as Markdown" in that
    view, `skopos inbox plans --id <item> [--round N] [--out file]`, and
    `GET /api/inbox/{id}/plans?format=md`. Without `format` the endpoint
    returns the round as JSON.
- **The server config is a form.** Workspaces → Pipeline → Server config
  has one control per field, in folds, in place of one JSON box. A field is
  set at this level when its box is ticked, and otherwise shows what
  applies and where it comes from.
  - **Stage blocks are a form too,** one fold per stage: extra tools,
    environment, the wrapper by runner and the permission rules. Only a
    stage's sandbox settings are still JSON.
  - **Checked before it is saved:** every edit is checked by the server,
    and each problem shows under its field, all of them at once.
    `POST /api/workspaces/{id}/config/check` (and under `/api/groups`) is
    that check: the problems by field and the fields a save would change,
    with nothing written.
  - **No overwrite of a newer config:** a save over a config changed since
    the form was loaded is refused.
- **The pipeline dialog has tabs.** Stages, Options, Briefs and Server
  config are each a tab. On Stages every stage is one line, and only the
  stage being edited shows its form. Problems (a read-only key, conflicts,
  runners nothing offers) stay above the tabs; what merely applies is on
  Options.
- **The live run log moves with the pipeline.** A log opened on a running
  step now shows the item's next run as soon as it starts, so the panel
  follows an item from plan to implement, each reviewer and QA. "Move to
  the next run" in the panel turns it off or on. The panel stays put while
  you have scrolled up, and a log opened on a finished step stays on that
  run.
- **QA is a step of its own in the item preview.** In a workspace whose
  pipeline sets QA, the tracker shows QA after Agent review with its own
  results, findings and logs, and the sign-off card counts the two apart.
  Before, QA results were listed under Agent review.
- **The judge compares the synthesis too.** A multi-agent plan round now
  runs candidates → synthesize → compare → gate: the merged candidate is
  written first, and the judge scores it with the planners' candidates, so
  its recommendation covers every plan that can be approved. The synthesis
  no longer reads a comparison. A workspace with only one of the two
  stages behaves as before.
- **Review findings are records, followed across rounds.** Every finding of
  a review, a QA run, a review-only run or a second opinion gets an id, and
  what happens to it is recorded with it. A later round now says which
  findings are new, which are confirmed fixed and which are still open.
  See [Review findings](docs/configuration.md#review-findings).
  - **The implementer answers each blocking finding:** fixed, or not fixed
    and why. Before, it was given the last review as text, and only when
    you had written change requests.
  - **The next review checks them again** and answers each as addressed or
    still open; its own list is only what nobody reported before. A
    blocking finding that is still open fails the review. A review that
    passes settles what it didn't answer by name.
  - **One reviewer checks each finding.** In a panel that is the member
    with the same focus, and the first member for a second opinion's
    finding you sent back. What a member finds isn't shown to the others
    in the same round.
  - **Send findings back by id** with request changes or retry
    (`--finding`, or `findings` in the request): a nit or a second
    opinion's finding is followed up only then.
  - **Waive a finding** to accept it as it is
    (`skopos inbox waive`, `POST /api/inbox/{id}/findings/{finding}/waive`;
    approver keys only, audited). A blocking finding needs a reason.
  - **Sign-off records the findings:** the audit entry of Mark done lists
    how many findings are in each state, and by id the ones no review
    settled and the ones waived.
  - **Read the record** with `skopos inbox findings` or
    `GET /api/inbox/{id}/findings`: states `open`, `fixed`, `addressed`,
    `still_open`, `waived`, `noted`.
  - **In the dashboard,** the item preview lists the findings in groups:
    New, To fix, Still open, Fixed but not confirmed, Not followed up,
    Addressed and Waived. Tick one to send it back with Request changes or
    Retry (no notes needed then), or waive it with a note. The Agent review
    and Second opinion steps show each finding's state and the earlier
    findings that run checked again.
  - **In Slack,** the "Branch ready" and "Blocked" messages carry a
    numbered list of findings. `findings` posts it again;
    `changes 2,3: <notes>`, `retry 2: <answer>` and `waive 2: <why>` act on
    findings by number.
  - **The item state** (`GET /api/inbox/{id}/state`) has `findings`: counts
    by state and the ones something is still owed on.
  - **Runs carry `still_open`:** the earlier blocking findings a review
    found not fixed. It counts as blocking in the item state, the
    `review.finished` event and a panel's verdict.
  - **Findings of earlier runs** are taken into the record at the first
    start; they are `noted` and never followed up unless you send them
    back.
  - **Update the workers with the server.** A worker older than this
    release keeps working, but its implementers and reviewers don't answer
    earlier findings by name; a passing review still settles them.
- **A second opinion is a step of its own in the item preview,** after
  Agent review, in every status once one was asked for. Before, results
  were a line inside the sign-off card and gone once the item moved on.
  - **Logs:** "Watch live" while it runs and "Log" afterwards, for each
    opinion.
  - **Results:** one line per opinion with the runner, commit and verdict,
    and every finding and summary underneath. An opinion on an older commit
    is marked.
  - **At sign-off:** when a runner's newest opinion on the commit would
    block, the step is amber and the sign-off card says so. It stays
    advisory.
  - **Afterwards:** the step stays amber while a blocking finding of a
    second opinion is neither addressed nor waived, and is green once
    nothing of it is left open.
- **The server names the runner of every run.** For a stage with no
  preference it picks the first runner in the worker's order that can run
  the stage (and that the policy allows): `claude` first, then the order
  of `worker.runners`. Before, the worker chose. A run also follows the
  workspace's current preference: one queued before a preference change
  used to run the old runner.
- **A worker reports no runner facts when what it would report about a
  runner is untrue:** a proxy variable in an account's `env`; a stage
  profile's `env` that sets a proxy or an endpoint variable
  (`ANTHROPIC_BASE_URL`, `OPENAI_BASE_URL`, `CLAUDE_CODE_USE_*`,
  `OPENCODE_CONFIG`); two accounts of one runner that differ in model,
  provider or endpoint (give each its own runner name); a declared provider
  that contradicts the endpoint. The worker starts, logs each problem as an
  error, and takes runs only for workspaces without a runner policy.
  `skopos worker check` and `skopos worker install` refuse such a file.
- **A run that comes back naming another runner starts again on that
  runner's account.** The worker used to keep the account and session the
  run started with.
- **The server refuses to start** when `codeindex.embeddings.provider`
  contradicts the embeddings URL.
- **A worker from before this release gets no runs from a workspace that
  has a policy.** Update the workers before setting one.
- **A worker's interrupted run is handed back only to a key that has the
  run's workspace in scope.** A second key polling under the same worker id
  (a worker config copied to another host) used to receive the run and its
  credentials. It now gets nothing, and the run is taken over from its
  branch once its owner stays away.
- **Webhook secrets created or rotated on this release cannot be opened by
  an earlier release:** they name the key that sealed them.
- **A run's agent may call only its stage's skopos tools:** the blackboard,
  `skopos_context`, `plan_read` and the `code_*` tools, plus
  `plan_update_item` for an implement run, on its own item's plan only.
  An agent key could also create and archive plans, read the inbox, and
  mark steps of any plan in its scope.
- **A worker refuses to start with a key that holds the admin permission,**
  and refuses an agent key that holds it; `skopos worker check` reports it
  too. A worker running with the root key or an approver key gets a
  warning at startup.
- **A wrapper that mounts the agent's MCP config into a container** now has
  to mount the run's directory, `<state_dir>/runs/<run>/`: each run's
  config is written there, not in `<state_dir>/agent-mcp.json`.
- **A run's `executor` says what contained it, by class:** `local`,
  `host:<name>`, `wrapper:<name>:<hash>`, `sandbox:<hash>` or
  `runner:<kind>`. A wrapper's id now carries its profile's name and its
  hash covers the wrapper's argv only; the tools, env names and settings
  (besides the sandbox block) a stage profile gives a run are recorded
  apart as the run's `grants`. A codex run on macOS records
  `runner:codex`. A wrapper that only sets variables
  (`["env", "NAME=value"]`) records `host:<name>`: it still lets a stage
  grant capabilities, and `worker.contained_by` says the same directly.
- **A stage wrapper now goes around the worker's setup and check commands
  as well as the agent,** for an implement stage and for the review of an
  existing branch. Those commands execute the branch's code. A wrapper
  (a container image, a bwrap profile) has to hold what they need. A
  wrapper that only sets variables changes nothing here.
- **A wrapper that uses `{cli}` starts the agent by its resolved path.**
- **A `{name}` in a wrapper that is not a placeholder** is refused when a
  wrapper is saved on the server. In a worker file's own wrapper it is
  passed on as written, with a warning at startup.
- **Runners create their temporary config directories under the run's own
  directory** (`<state_dir>/runs/<run>/tmp`), not in the shared `/tmp`,
  and the worker removes them with the run.
- **Files the worker writes into a run's directory replace a link left
  there** instead of writing through it.
- **`worker check` accepts an unverified runner without a wrapper** on a
  worker that sets `contained_by`.
- `GET /api/whoami` reports `admin`, and for a run token the run it
  belongs to.
- **A pipeline save can be refused by the runner policy.** Once the server
  defines a runner with its provider, a save that newly names it for a
  stage the workspace's policy never allows answers 409. Before, it was
  saved with a warning and its runs waited. A runner without a definition
  is still only warned about.
- **A worker repo's push block may name only `token_env`,** for a
  workspace whose push settings the server holds. Before, a push block
  without `kind` was refused at startup; one with `remote_url` and no
  `kind` still is.
- **Every worker now has a `worker.facts` audit event** at its first claim
  after the upgrade: it reports whether it takes commands from the server.

### Removed

- **`skopos inbox migrate-workflow` and `POST /api/inbox/migrate-workflow`.**
  The one-time move of items from workflow tags to workflow statuses is
  gone.

### Fixed

- **The worker's `reviewing` log line carried the `stage` field twice.**
- **A report whose worker stopped waiting left the item where it was.**
  When a worker gave up on a report after the server had recorded it (its
  timeout, a restart), the next stage was not queued and the item did not
  move. The server now finishes that work whatever becomes of the request.
- **Rejecting an item while its run reported** could mark a finished run
  cancelled, or start the next stage of the rejected item. The cancel now
  touches only runs that are still active, and no stage is queued for an
  item that is done or discarded.
- **`*.amazonaws.com` hosts a customer names** (a load balancer or bucket
  called `bedrock-…`) were taken for Amazon Bedrock. Only Bedrock's own
  host names are.
- **QA set without a review stage now runs.** A workspace with a QA
  preference and no review preference sent a finished implementation
  straight to sign-off, and QA never ran. QA now follows the implementation
  there.
- **`skopos workspace pipeline set` turned the code index off.** The
  command left the code-index switch out of what it saved, so every save
  from the CLI cleared it, and `--code-index on` did nothing. The dashboard
  was not affected.
- **A key limited by capabilities could list tools it may not call.** An
  MCP `tools/list` or `initialize` request with malformed parameters was
  answered with the full tool list and the full instructions. Calling
  those tools was still refused.

## [0.32.4] — 2026-11-12

### Security

- **Built with Go 1.27.4** (was 1.27.3), for builds, CI, the Docker image
  and releases. It fixes a `net/http` vulnerability (GO-2026-6859) that
  govulncheck found reachable; govulncheck now reports none.

### Changed

- **Prompts, plans and the dashboard name no person.** The agents' prompts
  speak of the approver, and the step every plan ends with is titled
  "Review and push". Plans written by an earlier release keep the title
  they have. A worker older than this release does not recognise the new
  title and shows that step to the implementer, so update the workers with
  the server.
- **No MCP tool is denied by default.** `worker.mcp_deny` used to start
  with eight tools of one installation's own MCP servers; it now starts
  empty. The built-in git and network denials are unchanged. A worker that
  relied on the default has to list those tools in `worker.mcp_deny`
  itself, before it is updated.
- **The planner prompt no longer points at one installation's MCP tools**
  for an item's facts. Say where such facts come from in the repository's
  `AGENTS.md` or in a skill.
- **Examples in the CLI help, the dashboard and the documentation use
  placeholder names** (`github.com/acme/*`, `JOB100234`).
- **Builds carry no build-machine paths** (`-trimpath`).

## [0.32.3] — 2026-11-11

### Security

- **A Codex agent's shell no longer gets the account's credentials.** An
  account that set `CODEX_ACCESS_TOKEN` or `CODEX_API_KEY` in its `env`
  had that value readable by the agent's shell commands. Codex runs now
  keep every account env key (except `PATH` and `HOME`) and any variable
  named like a credential out of the shell. Accounts using a login
  directory were not affected: the shell can't read it. Checked against
  codex-cli 0.163.0 with an access-token login.
- **opencode runs can no longer read outside the worktree through the
  shell.** opencode's own check covered its file tools and `cat`, but an
  implement run's `head`, `tail`, `grep`, `find`, `wc` and `ls` read any
  path, a review run's `git diff --no-index` printed any file, and `$VAR`
  in an allowed command printed the account's env. The shell's allowed
  commands are now refused when they hold `$` or backtick expansion, `~`,
  an absolute path, `..`, an output redirect, `find -exec` and similar,
  `rg --pre` or `git diff --no-index`, and the edit tool can't write
  `.git` (a `.git/config` line could make git run a command). Checked
  against opencode 1.19.5; the live test now tries each of these.
- **Allowed commands can no longer read, write or run past the
  allowlist through their options.** On Claude runs (and opencode's):
  `git commit -F <file>` and `--pathspec-from-file=<file>` printed a file
  outside the worktree; `git log`, `show` or `diff --output=<file>` wrote
  any file, including `.git/config` (a line there can make git run a
  command), in review runs too; and `rg --pre` ran a script the agent had
  written. Commits are now allowed only as `git commit -m …`, and these
  options are refused on Claude and opencode runs (Codex runs can't write,
  and their sandbox covers what they read). The implementer is asked to
  leave `$`, `>`, `~`, `..` and `/`-paths out of commit messages, and
  committed steps are matched by their letters and digits only. Checked
  against Claude Code 2.1.318 and opencode 1.19.5; both live tests now try
  each of these.

## [0.32.2] — 2026-11-10

### Fixed

- **The dashboard no longer keeps old code after a redeploy.** Scripts and
  styles are cached only when their version matches the running server's;
  any other version is served uncached. Before, a browser could keep a
  previous release's script until a hard reload, with menu items such as
  Keys missing and an item's view out of date.
- **An open item stays current.** Its preview reads the item again every
  20 seconds and when the live connection comes back after a server
  restart, so a finished run, its pull request and its log show without
  reopening it. A refresh with no change no longer redraws the preview,
  and a failed refresh (a 502 while the server restarts) keeps it open.

## [0.32.1] — 2026-11-10

### Added

- **Subagents for claude stages.** A stage profile's `tools` can grant
  `Agent` (`Task` on older Claude Code), so the agent can hand smaller jobs
  to subagents, for example on a smaller model. A subagent stays inside the
  stage's lockdown: files only in the worktree, the stage's Bash limits, and
  no project instructions loaded. Checked against the real Claude Code CLI
  by a new opt-in live test. Opencode runs ignore the grant.

## [0.32.0] — 2026-11-10

### Added

- **A Webhooks view in the dashboard** (root and approver keys): each
  subscription's state, scope, events and failures; its deliveries with
  every attempt; and Test, Send again, Enable, Disable, Rotate secret, Edit
  and Delete. Creating a subscription or rotating its secret shows the
  signing secret once.
- **Slack is told when a webhook disables itself** (410 Gone, or 3 days of
  failed deliveries), with the reason and how to enable it again.

### Fixed

- **The Keys menu item could stay hidden for the root key** until the page was
  reloaded; Keys, Webhooks and the root-only buttons now appear as soon as the
  dashboard knows the key.
- After the integrations key changed, a rotated webhook's deliveries failed
  for the 24 hours its old secret also signed. They are now signed with the
  new secret alone.

## [0.31.0] — 2026-11-10

### Added

- **Another system can create, start and follow items over REST**
  ([guide](docs/guides/external-systems.md)):
  - `POST /api/inbox` takes `start` (`queue` or `review`) to start the item
    in the same call, and `external_url`, a link back to the job, shown on
    the item in the dashboard.
  - `GET /api/inbox?ref=JOB100235` finds a job's items by its reference.
  - `GET /api/inbox/{id}/state` returns, in one answer: whose turn it is and
    the gate, the brief, the plan to approve, open questions, the newest
    implementation with its checks and pull request, the latest reviews,
    the run in progress, and the actions the key may take.
  - POSTs under `/api/inbox` take an `Idempotency-Key` header: a retry
    within 24 hours returns the first response instead of acting again.
  - Keys get a delegate permission (`skopos key create --delegate`). A
    delegate key names the person it acts for with
    `X-Skopos-On-Behalf-Of`; the audit log, approvals and answers record
    "<person> (key <name>)".
  - A key preset, `integration`: REST only, inbox write, plans, runs and
    events read.
- **Webhooks and an event feed** tell another system what happens to items
  ([guide](docs/guides/external-systems.md#hear-what-happens-webhooks)):
  - Events: `item.created`, `item.status_changed`, `item.needs_you`,
    `item.closed`, `plan.ready`, `questions.waiting`, `questions.answered`,
    `checks.finished`, `review.finished`, `pr.opened`, and on request
    `run.started` and `run.finished`. Each is recorded with the change that
    caused it. Payloads carry ids and state, and link to the item's state.
  - `skopos webhook create|list|show|update|enable|disable|rotate|test|deliveries|redeliver|delete`
    and `/api/webhooks`: subscriptions per workspace (or workspace group,
    root only), managed by root or by an approver for its own workspaces,
    and recorded in the audit log.
  - Deliveries are signed per Standard Webhooks (`webhook-id`,
    `webhook-timestamp`, `webhook-signature`), sent at least once and
    retried for about 27 hours. Every attempt is logged; failed deliveries
    can be sent again with the same id. A rotated secret signs alongside
    the new one for 24 hours.
  - An endpoint answering 410, or failing for 3 days, has its subscription
    disabled; its events wait (for the retention period) until it's enabled
    again.
  - Webhooks go to https, and to private addresses only inside
    `integrations.allow_private`. They need the server's integrations key
    (`integrations.secret_key`), which encrypts the secrets.
  - `GET /api/events?after=<seq>&wait=25` serves the same events as a feed,
    scoped to the key.
  - `server.public_url` sets where payload links point; `/?item=<id>` opens
    the item in the dashboard.

### Changed

- Approvals made through the REST API record `api` as the surface.

## [0.30.2] — 2026-11-09

### Fixed

- **The sign-off counts a review with blocking findings as not passed**, as
  the Agent review step does. A branch review that found something blocking
  showed "1 of 1 passed, no blocking findings" at the sign-off; it now shows
  "0 of 1 passed, 1 blocking finding" and the nits.

## [0.30.1] — 2026-11-09

### Changed

- **Capturing an item with a branch or reference opens its detail** in the
  dashboard, where Queue and Review branch are. Items captured without one
  stay on the board.

## [0.30.0] — 2026-11-09

### Added

- **Pausing a worker.** `skopos worker pause [--for 2h] [--reason …]` and
  `skopos worker resume`, the Pause and Resume buttons in the dashboard's
  Workers view, and `POST /api/workers/{id}/pause` / `…/resume`. A paused
  worker takes no new work and does no idle indexing or cleanup; a run it
  holds finishes. The Workers view shows it as paused, with who paused it,
  until when and why; pauses and resumes are in the audit log. The key the
  worker runs with, root, and approvers whose scope covers every workspace
  the worker serves may pause it.

### Changed

- **A branch-checkout clone keeps work it didn't make.** Before a run, a
  clone left on another branch with nothing uncommitted is switched back to
  the default branch. Uncommitted changes are stashed only when a run of the
  worker left them; on a branch someone checked out by hand they stop the
  run, and the clone stays as it is.

## [0.29.1] — 2026-11-09

### Changed

- **Agents are told to find code by what it does.** When the code index the
  prompt names has embeddings, the plan, implement and review prompts tell
  the agent to start with `code_find` (describe what you are looking for in
  words) before `code_search`, `code_symbol` and the call graph.

- **`skopos questions` and `skopos inbox questions` say which is which:**
  the decision log (one row per question, its current answer) points to the
  item's full record (every answer, with the ids a correction needs).

## [0.29.0] — 2026-11-09

### Added

- **The decision log.** `skopos questions` lists every question across items
  with its state and current answer: who answered, through which surface,
  with which action and approval, and how long it waited. It also lists the
  answers given when no question was open. Filter by workspace, item, state,
  asker, who answered and date; `--format csv` or `json` exports it.
  `GET /api/inbox/questions` serves the same rows (paged, or `format=csv`).
- **`skopos questions summary`** and `GET /api/inbox/questions/summary`
  count the same rows: answered, in free text, skipped, open, superseded,
  free answers, corrections (and those after a run used the answer) and
  the median wait, in total, per workspace and per person.
- **MCP tool `inbox_questions`** (read only): an item's questions and
  answers, or the decision log across the key's workspaces.
- **A `questions.waiting` event** on `/api/events/stream` when a run asks
  questions, naming the item and the set (count, blocking, asker, label).

## [0.28.0] — 2026-11-09

### Added

- **Answers without approving.** While an item waits for you (awaiting
  approval, blocked or failed), answers can be recorded on their own: **Save
  answers** in the preview, `answer: 1) a, 2) …` in Slack, `skopos inbox
  answer`, or `POST /api/inbox/{id}/answers`. The item stays where it is and
  the next run reads them.
- **Corrections.** Answering an answered question again names the answer it
  replaces (`replaces`); the record keeps both, and a correction made after
  a run used the earlier answer is flagged (`after_use`).
- **`skopos inbox questions --id <item>`** prints the record: who asked,
  each question's state, who answered, how, and with which ids.
- **Slack confirms answers:** after an approve, revise, retry or answer,
  the thread gets which questions were answered and whether the rest was
  kept as an answer to the round.

### Changed

- **Prompts read the decisions from the record:** each answered question
  with its current answer, the questions passed unanswered, and the
  free-text answers. The record notes the first run that used each answer
  (`used_by_run`). Workers read it through
  `POST /api/runs/{id}/questions/read`.
- **Answers given when no question was open are recorded** (a Retry answer
  to a failed check, for example), listed as `free` by
  `GET /api/inbox/{id}/questions`, and carried by the next prompt. Items
  imported by v0.27.0 get theirs added once at startup.
- **Dependabot proposes paularlott/mcp updates again.**

## [0.27.0] — 2026-11-09

### Added

- **Questions and answers are kept as a record.** Every question the
  planner, the implementer or the worker asks records who asked (the run,
  stage, runner and plan candidate), what it was about (the plan revision
  and base, or the commit), and whether the item waits on it. Every answer
  records who gave it, when, through which surface and with which action
  and approval. Each question has a state: open, answered, answered in free
  text, skipped or superseded. Approving or sending an item back with
  questions left unanswered records them as skipped, with who did it. The
  item's Questions and Answers sections are written from the record, and
  the audit trail gets `question.asked`, `question.answered` and
  `question.skipped` events. Existing items' questions and answers are
  imported once at startup.
- **`GET /api/inbox/{id}/questions`** returns an item's questions and
  answers with their states.
- **Answers by question id or in free text.** `answers` on approve, request
  changes and retry takes a list of `{question_id, option, text}` or free
  text. In free text, lines like `1) a` or `2. Redis — for now` answer that
  question; `<label> 1) a` or a `To <label>:` line picks a plan candidate's
  question; the rest is an answer to the round's questions as a whole. The
  response's `answers_matched` says which line answered which question.
  Lines in approval and review notes that answer a question (`approve: 1) a`
  in Slack, `--notes` in the CLI) are recorded as answers too; the rest stays
  notes. The preview sends its answers by question id.
- **`POST /api/runs/{id}/questions`**: the worker posts a run's questions;
  the server records them and adds the item's section.

### Changed

- **REST calls that don't name their surface are recorded as `api`** in
  the audit trail (they were recorded as `cli`). The CLI and the dashboard
  name theirs on every request.

## [0.26.1] — 2026-11-09

### Fixed

- **The implementer's questions were lost.** With a proposed amendment or a
  block, the implementer's question was dropped, so steps could depend on
  answers nobody was asked for. The implementer now returns its questions as
  separate entries with options; the worker writes them as a **Questions —
  implementer** section, which the preview lists for answering at the gate
  or with Retry, Slack quotes, and later prompts read with the answers.
- **The API reference was missing the questions and answers.** `openapi.yaml`
  now documents `answers` on approve and request-changes (request-changes
  takes notes or answers), `?parts=1` and `content_parts` on the item, and
  every workflow status.
- **Answers sent with an approval or change request showed as a separate
  round** in the item description. Notes written together now stay in the
  round they answer.

## [0.26.0] — 2026-11-09

### Changed

- **A retried implementation goes back to the worker that ran it.** An
  implement or branch-review run queued again for an item (Retry, Request
  changes) waits up to 15 minutes for the worker that ran that stage before;
  its clone has the branch, the setup and the last run's uncommitted work.
  Then, or once that worker is offline or can't take the run, any worker
  takes it. The tracker shows which worker it waits for and until when.

- **MCP library upgraded to paularlott/mcp v0.35.0.** `execute_tool` refuses
  arguments it can't read instead of calling the tool without them, and a
  tool's input errors (an unknown item, a missing workspace) come back as
  tool results marked as errors, which the agent reads, instead of protocol
  errors.

### Fixed

- **A retried implementation started over.** A run cut off by
  `worker.impl_timeout`, a crash or a restart left its finished steps
  committed, but the next run's implementer got the whole plan again with
  nothing marked done. Steps whose commit is on the branch are now marked
  done and the implementer continues with the next one; uncommitted changes
  the earlier run left are listed for it to finish or undo, and an
  `index.lock` a killed git command left is removed.

## [0.25.0] — 2026-11-08

### Added

- **The item preview shows the item's ID,** with a button that copies it.
- **The planner's questions are answered one by one.** The planner returns
  each question as its own entry with its options; the worker writes them
  after the plan as a numbered **Questions — planner** section with lettered
  options. The preview lists them above the notes field: pick an option,
  write an answer, or both. The answers go with Approve, Request changes or
  Retry as their own **Answers** section, which later plans and the
  implementer read with the questions. `POST /api/inbox/{id}/approve` and
  `/request-changes` take `answers`.
- **The item description is grouped by round.** Your own text stays on top;
  each plan, with its questions and your notes on it, and each review, with
  your change requests, is a round. The newest is open, older ones are
  folded and numbered ("Plan · round 2 of 3").

### Changed

- **Slack and `skopos inbox plan` list the current round's questions,** one
  per line with lettered options, and only those still open; earlier rounds'
  questions are not repeated. A planner that needs answers before it can plan
  posts its questions in Slack instead of a Blocked notice.

### Fixed

- **A plan's questions and risks were lost.** When the planner returned a
  plan, the worker dropped its questions (steps said "depends on question 2"
  with no question 2 anywhere) and, for a single planner, its risks. Both are
  now written with the plan.

## [0.24.3] — 2026-11-08

### Changed

- **MCP library upgraded to paularlott/mcp v0.34.0.** A key with
  capabilities calling `execute_tool` for a tool outside them is refused
  before the arguments are checked, so the answer never describes that
  tool's parameters.

## [0.24.2] — 2026-11-08

### Fixed

- **A worker's first commit of a round could wait to be pushed.** The step
  pusher read where the round started only once its goroutine ran, so a
  commit made before that counted as already pushed and went up with the
  next one (or the final push). It now reads the start before returning.

## [0.24.1] — 2026-11-08

### Added

- **The runner wizard offers a Claude subscription token:** choice 4 keeps
  the token from `claude setup-token` in `skopos-worker.env` and gives the
  account `env = { CLAUDE_CODE_OAUTH_TOKEN = "${…}" }`.

## [0.24.0] — 2026-11-08

### Added

- **An install script:**
  `curl -fsSL https://github.com/martinsuchenak/skopos/releases/latest/download/install.sh | sh`.
  It downloads the release binary for the machine, checks it against the
  release's `checksums.txt` (and the Sigstore signature when `cosign` is
  installed), and installs it as `~/.local/bin/skopos`; `--version` and
  `--dir` choose another release or directory, and running it again
  upgrades. A worker running that binary upgrades itself to the server's
  release with no Homebrew involved. The script is a release asset and is
  covered by the signed `checksums.txt`.
- **A worker in one command:** `install.sh --worker --server-url … --workspace
  …` installs the binary, runs `skopos worker init` with the terminal as
  input, then `worker check` and, when that passes, `worker install`.
  Unattended, the secrets come from the environment.
- **`skopos worker init` fills in what it can.** At a terminal it asks for
  the server, the workspace, the worker key (typed hidden), the clone
  (offering to clone it) and, for a GitHub repo, whether to push with draft
  pull requests and the token. `--repo`, `--clone`, `--push` and
  `--push-token-env` answer up front. It reads the clone's default branch,
  takes `SKOPOS_API_KEY`, `GH_TOKEN` and a Claude credential
  (`CLAUDE_CODE_OAUTH_TOKEN` or `ANTHROPIC_API_KEY`) from the environment
  into `skopos-worker.env`, and lists only the steps left.

### Changed

- **The `worker init` template's claude account** no longer points at an
  unset `${CLAUDE_1_API_KEY}`, which made `worker check` fail until edited.
  It uses the Claude credential from the environment, else the machine's
  own Claude login.

### Fixed

- **Workers installed with Homebrew upgrade themselves through Homebrew.**
  Self-upgrade replaced the binary inside the versioned `Caskroom`
  directory behind Homebrew's back (or failed where it couldn't write
  there), so Homebrew kept recording the old version and skipped its
  install steps. Now a worker whose binary is in a `Caskroom` or `Cellar`
  runs that prefix's `brew upgrade --cask skopos` (or `brew upgrade skopos`),
  checks that the linked `<prefix>/bin/skopos` runs as the server's
  version, and restarts on it. While the tap hasn't got the release yet, it
  tries again an hour later.

## [0.23.2] — 2026-11-07

### Fixed

- **Reject (and Mark done) stop a run in progress.** The runs were cancelled
  on the server, but the worker kept going: the agent ran to its end, an
  implementation kept pushing commits and could open its pull request, and
  the worker stayed busy. Now a heartbeat for a cancelled run answers 410
  with the reason, and the worker stops the run within about 30 seconds: the
  agent and everything it started are killed, nothing more is pushed or
  reported, and the live log ends with "stopped: item rejected".

## [0.23.1] — 2026-11-07

### Changed

- **The live view names every step before the agent.** A run log now notes
  waiting for a branch-checkout clone (and whether this worker's code
  indexing or another worker process holds it), putting back a branch a
  killed run left, fetching and checking out the item's branch, and "setup
  skipped" when the clone is still set up for it. Plan and review note their
  fetch. A step that takes 5s or more gets a second line with how long it
  took. Until now an implement run on a large repo could show only "implement
  run, attempt 1" for minutes.

## [0.23.0] — 2026-11-07

### Added

- **SRV URLs.** Any URL skopos works with can name a DNS SRV record:
  `srv+http://name/path` or `srv+https://name/path` (knot's convention),
  e.g. `srv+http://skopos.service.consul`. That covers the server URL
  (worker, CLI, hooks), the log output, the embeddings and Qdrant URLs, and
  `push.remote_url`. Each new connection looks the record up again (a
  rescheduled service is followed) and tries the targets in RFC 2782
  order. `--dns-server` (`SKOPOS_DNS_SERVER`, `dns.server`) sends the
  lookups to a DNS server such as Consul's `127.0.0.1:8600`. Programs that
  can't look SRV up get a resolved URL: the agents' MCP config (rewritten
  before each run), `git push`, and the agent configs `skopos install`
  writes.
- **Effort per account.** `effort` on a worker account sets the reasoning
  effort its CLI runs at: claude and agy `--effort` (`low`…`max`), codex
  `model_reasoning_effort` (`minimal`…`xhigh`), opencode `--variant`,
  command `{effort}`. A value the runner's CLI doesn't take is refused when
  the config loads, and `worker check` / startup refuse a CLI too old for
  the flag. Accounts of one runner that differ in model or effort get a
  warning. `skopos worker runner add --effort`, the wizard, `runner
  list|test` and the run log carry it.

### Fixed

- A claude or opencode runner under a name of its own (`[worker.runner_config.claude-max]`
  with `kind = "claude"`) now gets the skopos tools; only runners named
  `claude` or `opencode` did.

## [0.22.0] — 2026-11-07

### Added

- **Key capabilities.** A scoped key can be limited to surfaces (`rest`,
  `mcp`) and areas (`code`, `blackboard`, `plans`, `inbox`, `status`,
  `runs`, `workspaces`, `events`, each `:read` or `:write`). A capped key
  gets `403` outside them, and over MCP sees and calls only the tools they
  cover; keys without capabilities keep full access. `skopos key create
  --preset agent | --capability …`, `skopos key edit --capability … |
  --full-access`; `whoami`, `key list` and the dashboard show them.
- **Pipeline agents use skopos.** With `SKOPOS_AGENT_KEY` (an MCP-only key:
  `skopos key create --preset agent`), claude and opencode runs get the
  skopos MCP tools: the code index, the blackboard, and (implement) their
  plan's steps. Their prompts say how to use them. The worker refuses an
  agent key that could do more than MCP.
- **Idle workers keep the code index fresh.** A per-workspace switch,
  "Keep the code index fresh" (`code_index` in the pipeline settings,
  `skopos workspace pipeline set --code-index on`), has idle workers index
  the default branch whenever origin moves, and each implemented item
  branch. One worker per workspace does the default branch; indexing stops
  the moment a run is claimed, and works in a worktree of its own. The
  dashboard shows which workers can index a repo. An implemented branch is
  indexed before its run reports (bounded at 5 minutes), so its review
  queries the code it reviews. Agent prompts mention the code tools only
  when there is a usable index, and name which branch it is per stage (the
  default branch for plan and implement; the item branch for review when
  indexed at the reviewed commit, else the default branch and the diff).
- A capped key's MCP `initialize` answer describes only the tools it may
  call, and a capped key sends one request at a time (no batches).
- **Live run logs.** Workers stream what a run's agent, setup and checks
  print to skopos as it happens. The dashboard's item view shows it: Watch
  live on the running step, Log on finished steps and in Run history.
  Lines are readable (the agent's text, tool calls, the head of each tool
  result, each setup/check command and its result), secrets are redacted
  on the worker, and skopos keeps each run's log (8 MB cap) for the cleanup
  retention. `GET /api/runs/{id}/log`.
- **Log output.** `serve` and `worker` can also send their logs to an HTTP
  log intake: `--log-output-url`, `--log-output-format`
  (`ndjson` | `loki` | `elasticsearch`), `--log-output-stream`,
  `--log-output-header` (env `LOG_OUTPUT_*`, config `log.output.*`). That
  covers VictoriaLogs, Loki, Elasticsearch/OpenSearch, Vector and a knot
  space's agent. Workers send their run logs there too, tagged with
  `run_id`, `item_id`, `workspace` and `stage`.
- **Stale branch indexes are dropped.** Every 6 hours the default-branch
  worker drops the index of each branch gone from origin and not rebuilt
  for 7 days, whoever indexed it (a worker or `skopos index push`).

### Changed

- Claude runs use `--output-format stream-json --verbose` (for the live
  log). The result is read from the stream's `result` event; the lockdown
  test (`SKOPOS_LIVE_CLAUDE=1`) passes with it.

### Fixed

- The plan prompt no longer tells agents to use a `graphmind` CLI that
  pipeline runs cannot execute.

### Upgrade

- Upgrade the server first: older servers ignore `indexable` and send no
  index duty, so workers simply don't index.
- To give agents the skopos tools, mint an agent key per worker and add
  `SKOPOS_AGENT_KEY` to `skopos-worker.env`; then switch indexing on for the
  workspaces you want (dashboard → workspace → pipeline settings).
- Run logs need both sides on this release; a worker on an older server
  gets 404s for its log batches and drops them (runs are unaffected).
- To send logs to VictoriaLogs (or Loki, Elasticsearch…), set
  `LOG_OUTPUT_URL` (and `LOG_OUTPUT_FORMAT`, `LOG_OUTPUT_STREAM`,
  `LOG_OUTPUT_HEADER` as needed) on the server and in each worker's
  `skopos-worker.env`; unset, nothing changes.

## [0.21.2] — 2026-11-06

### Fixed

- **MCP clients work again.** 0.21.1's `paularlott/mcp` 0.33.1 refused every
  tool call from clients on the 2025-11-25 protocol (mcp-remote, Claude
  Code): "Header mismatch: MCP-Protocol-Version header value \"2025-11-25\"
  does not match body value \"\"". The library is back at 0.25.0, and a test
  now sends those clients' headers.

## [0.21.1] — 2026-11-06

### Changed

- **Go 1.27.3** (was 1.26.10) for builds, CI, the Docker image and releases.
- **Dependencies:** `paularlott/mcp` 0.33.1, `paularlott/cli` 0.10.2,
  `paularlott/logger` 0.4.0, `gotreesitter` 0.56.0; the dashboard builds
  with TypeScript 7 and Bun 1.4.4.

### Fixed

- **The Docker images include `git`**, which the code index's server-side
  refresher needs to clone and pull workspaces; without it, refreshes failed
  in the official image.

## [0.21.0] — 2026-11-06

### Added

- **Signed and notarized macOS binaries.** Releases sign the darwin binaries
  with a Developer ID certificate and notarize them with Apple (when the
  `MACOS_*` repository secrets are set), so Gatekeeper accepts a download
  and the bare `skopos_darwin_*` binaries workers self-upgrade from are the
  signed ones.
- **Verifiable releases.** `checksums.txt` and an SPDX SBOM per archive are
  signed keylessly with cosign, every artifact gets a GitHub build
  provenance attestation, and the release notes are this file's section.
- **Release image** `ghcr.io/martinsuchenak/skopos` (`linux/amd64`,
  `linux/arm64`), tagged with the version, the minor version and `latest`,
  built from the release binaries and signed with cosign.
- **Windows on arm64** release builds.
- **CI** (`.github/workflows/ci.yml`) on every pull request and push to
  main: gofmt, `go mod tidy`, vet, golangci-lint, tests (also under the race
  detector), govulncheck, cross-compiles of every release platform, the
  Docker image and `goreleaser check`. Actions are pinned to commit hashes
  and kept current by Dependabot.
- `skopos --version` names the commit too.

### Changed

- **`task release` tags only a commit CI has passed**, on `origin/main`,
  with a `CHANGELOG.md` section for the version; it no longer runs the
  suite locally. The release no longer runs the tests either (CI did) and
  builds the dashboard in a job of its own, apart from the signing secrets.
- **The Docker image** pins its base images, installs the binary at
  `/usr/local/bin/skopos` (a volume mounted at `/app` can no longer shadow it
  with an older copy) and stamps the real version and commit (`git
  describe` found no `.git` in the build, so images said `dev`). The
  database stays at `/app/skopos.db` and the user at UID 1000.

## [0.20.0] — 2026-11-06

### Fixed

- **A hung setup no longer keeps a run busy forever.** `setup_timeout` killed
  only the shell at the top of a setup command; a child it had started
  (`php prepare_checkout.php`, waiting on a pool manager that would never
  stop) kept the output pipe open, so the worker waited on it indefinitely
  while its heartbeats made the run look alive. Setup and check commands,
  and agent runs, now run in their own process group, and a timeout stops
  the whole group. A command that exits but leaves a background process
  holding its output no longer blocks the worker either.
- **A worker's leftover branch no longer makes the push fail.** When an
  interrupted round had left commits on one worker while another worker
  pushed its own round, the next implement on the first worker started from
  its local branch alone and its push was rejected ("fetch first"). The
  worker now pulls: it merges origin's branch into the local one before the
  agent starts, and fails the run up front, naming the conflicting files,
  only when the two don't merge.

### Added

- **Workers heal themselves**:
  - **Retries.** A failure that is the worker's problem goes back to the
    queue instead of blocking the item: setup failed or hung, a check hung,
    git failed, the push was rejected, the provider kept failing. It waits 1
    minute, then 5; from the second retry another worker gets the first go.
    After 3 attempts the item blocks as before. Failures that need a person
    still block at once.
  - **`preflight`** per repo: commands that say whether the worker can take
    the repo's work right now. While one fails, the worker claims none of
    that repo's runs, so other workers take them; the Workers view shows
    why, and Slack hears once when it stops and once when it is back.
  - **Step pushes.** The implementer's commits are pushed as it makes them,
    so an interrupted round leaves its work on origin for the next one
    (`push.steps = false` to turn off).
  - **`quiet_timeout`** per repo (off by default): a setup or check command
    that prints nothing that long is stopped as a hang. A check stopped by
    either timeout is retried, never handed to the implementer as a fix
    round.
  - **Self-upgrade.** An idle worker behind the server's release downloads
    it, verifies its checksum, replaces its own binary and exits with code
    75 for its service manager to restart it (`auto_upgrade = false` to turn
    off).
- **`check_timeout`** per repo (default `30m`, at most `2h`) bounds the
  checks together; checks used to have no time limit.

## [0.19.0] — 2026-11-06

### Added

- **Start from an existing branch.** Items get **Branch** and **Reference**
  fields. A branch that already exists on origin is taken over:
  - **Handover** (Queue): the plan is made against the branch head, with its
    commits and diff in the planner's prompt; the implementer continues on
    the branch; the review covers the whole branch and knows which commits
    were already there.
  - **Review only** (Review branch): a worker runs setup and the checks at
    the branch head, read-only, and the branch is reviewed against the item
    the way the workspace's review stage is configured: one runner, one
    focused reviewer, or the review panel with its focus briefs and policy.
    The item comes to you whatever the verdict; Request changes turns it
    into a handover.
- **Branch templates** per repo: `branch_template = "{ref}-{slug}"` names
  branches after the item's reference (`JOB100234-some-feature`). When other
  branches of the same reference exist and none matches, the item asks
  which one to continue. Branch names may now contain capitals.

### Upgrade note

- **Upgrade the workers before using Review branch.** An older worker that
  claims a branch review fails it as an unknown stage, which blocks the item.

### Changed

- The implement start fast-forwards a local branch that is behind origin's
  (another worker pushed a later round) and refuses a branch rewritten since
  its plan was approved.
- A pull request skopos didn't open (on a branch taken over) is never
  closed or reopened by the cleanup.
- Agents read instructions, skills and focus briefs from the commit where
  the branch left the default branch.

## [0.18.12] — 2026-11-06

### Changed

- **Agents get the current plan and notes, not the item's whole history.**
  The item's content keeps every plan, note, answer and review, and the
  planner and implementer used to receive all of it. From a third plan
  round on, the planner saw every earlier plan and every round of notes,
  with nothing saying which plan was current. The implementer read rejected
  plans before the approved one. Each agent now gets your text before the
  first pipeline section, plus the planner's questions with your answers,
  plus only what is current for it:
  - **A re-plan:** the plan your newest notes are about, and those notes.
  - **The implementer:** the approved plan, your newest approval notes and,
    after a review sent the item back, the latest review and your change
    requests.
  - **The compare and synthesize stages:** your text, the answers and your
    newest notes.

  The dashboard still shows the full history. A test checks that every
  section the code appends uses a known heading.

## [0.18.11] — 2026-11-06

### Fixed

- **Workspaces with the same repo path looked identical in the dashboard.**
  Workspace names drop their host, so `github.com/acme/shop` and a
  mirror's `gitea.example.com:2223/org/repo` both read
  `acme/shop`. In the key editor, it was easy to scope a worker key to
  the wrong one, and its claims were then refused ("not found: workspace
  scope"). When two known workspaces share a path, both now show their full
  id, everywhere the dashboard names a workspace.

## [0.18.10] — 2026-11-06

### Fixed

- **The inbox editor accepted no text (0.18.9).** The dependency update left
  two copies of `@codemirror/state` in the dashboard bundle. CodeMirror
  rejected the editor's own extensions ("Unrecognized extension value in
  extension set"), so nothing could be typed into an item's content. The
  lockfile is regenerated with one copy of each CodeMirror core package. The
  build now deduplicates them, and a test fails on a lockfile that nests a
  second copy.
- **Clicking below the first line of the editor didn't focus it.** The box
  was tall but its editable area was one line, so a click in the middle
  focused the scroll container and typing went nowhere. The editable area
  now fills the box.

## [0.18.9] — 2026-11-05

### Added

- **Release binaries without a version in the name.** Every release now also
  carries the bare binary as `skopos_<os>_<arch>` (`.exe` on Windows). The
  URL `https://github.com/martinsuchenak/skopos/releases/latest/download/skopos_linux_amd64`
  therefore always fetches the newest release, for provisioning scripts and
  `curl -o`. The Homebrew cask keeps using the tarballs.

### Security

- **Built with Go 1.26.10** (was 1.26.4). govulncheck found 21 reachable
  standard-library vulnerabilities in 1.26.4 (crypto/tls, net/http, net,
  crypto/x509 and others). `golang.org/x/net` is now v0.62.0, which fixes 5
  reachable vulnerabilities. govulncheck now reports none.
- **Dependency updates:** `modernc.org/sqlite` v1.61.1, `goldmark` v1.8.7,
  and the dependencies' patch releases. On the dashboard's build side, `vite`
  is now 8.3.6, which clears the dev-server and `source-map-js` advisories;
  these were never shipped, because the dashboard is built ahead of time.
  `bun audit` now reports none. The Alpine CSP build is now 3.17.5.

## [0.18.8] — 2026-11-02

### Added

- **`setup_timeout` per repo.** Setup commands were limited to 10 minutes in
  total, too little for a big project's first dependency install, asset build
  and database updates. The limit is now set per repo (default `10m`, at most
  `2h`). The worker reference has a new Setup section, including why setup
  shouldn't fetch or pull: the worktree already starts at the newest default
  branch the plan was written on.
- **Branch checkout per repo.** With `checkout = "branch"`, an implementation
  runs in the clone itself instead of a worktree beside it. This is for a repo
  whose checkout is tied to a local database and configuration. Every run on
  the repo locks the clone, so worker processes sharing it take turns. An
  implement run switches the clone to the item's branch. The branch continues
  an earlier round's branch, or starts at the approved base, fetched when
  another worker planned the item. Setup runs unless the clone is still set
  up for that branch, then the agent, the checks and the push. The clone then
  goes back to the default branch. Uncommitted work from a paused run is
  stashed for the item's next run, and the cleanup sweep drops the stash once
  the item is finished. Untracked or uncommitted files on the default branch
  stop the run instead of being stashed away.

### Fixed

- **The implement report's diffstat and commit count were measured against
  `origin/<default>`.** On a worker that didn't plan the item, that ref can
  lag behind the approved base. The diffstat then included other people's
  commits, and a run with no commits of its own could pass the "made no
  commits" check. Both are now measured against the approved base.
- **A re-implementation could start from the wrong commit when two worker
  processes share a clone.** The worker read the earlier round's branch from
  `FETCH_HEAD`, which a concurrent fetch can overwrite. It now fetches into
  the branch's own remote ref.

## [0.18.7] — 2026-11-02

### Added

- **Checks are their own step in the item preview.** The tracker now has seven
  steps: Queued, Plan, Plan approval, Implement, **Checks**, Agent review, Your
  sign-off.
  - **Checks** lists each check with its output. It's skipped when the repo has
    no checks, and red when the checks block the item. Implement then still
    shows the commit it pushed. While the worker runs the checks, or the
    implementer is in a fix round, the Checks step shows as running: the worker
    reports the phase with its heartbeats (`runs.phase`). The fix rounds used
    are recorded on the run (`runs.fix_rounds`).
  - **Implement** now shows the setup commands that prepared the worktree, with
    their output, or says that a later round reused the worktree.
  - **A failed setup** is reported with what each command printed, and the
    failure reason still carries the error, so the Slack message has it too.

### Fixed

- **Setup runs again if it was interrupted.** A worker that stopped mid-setup
  left a half-prepared worktree, and the next run reused it without setup. The
  branch record now marks setup as pending until it finishes, and the next run
  on that worktree runs setup again.

## [0.18.6] — 2026-11-01

### Added

- **Checks gate the pipeline, like CI.** The repo's `checks` already ran
  after every implementation, but nothing acted on the result. Now:
  - a failing check goes back to the implementer with its output, in the same
    session, to fix. The checks then run again, up to `check_fix_rounds` times
    (default 2; 0 blocks at once);
  - uncommitted changes to tracked files after the checks fail too (left by the
    implementer, or written by a check like `go mod tidy`), so what passed is
    what gets pushed;
  - if the checks still fail, or the implementer says it can't fix them, the
    item blocks at Implement with "checks failed: …" instead of going to
    review. The branch is pushed so you can look at it, and its pull request
    opens as a draft. Slack's Blocked notice quotes that reason;
  - a quota pause during a fix round resumes at the checks, not by
    implementing again;
  - reviewers get the results for the commit they review. They no longer report
    that they couldn't run the build, and a failed check counts as blocking;
  - the preview's Implement step lists each check, with its output.

  **Upgrade note:** a branch whose checks fail used to reach review anyway; now
  it blocks. If a check is flaky or needs a toolchain the worker lacks, fix that
  first, or remove it from `checks`.
- **A warning when the database is on a network filesystem.** At startup,
  skopos warns if the database or the code index directory is on NFS, SMB,
  CIFS, Ceph, a FUSE mount (SeaweedFS, GlusterFS, sshfs) or similar. SQLite there turns every commit into a network round
  trip: request changes took 15–20 seconds, and every other request queued
  behind it. Its WAL mode can also corrupt the database there.
- **Nomad job with Litestream.** `skopos.nomad` now keeps the database on the
  allocation's local disk (`ephemeral_disk`, sticky and migrating) and runs
  Litestream as a sidecar. Litestream streams every commit to a shared volume,
  and a prestart task restores from it when the job lands on a new node. The
  first run seeds from a database left on the shared volume, so moving off NFS
  is just stop and redeploy. See [the Nomad guide](docs/deployment/nomad.md).

## [0.18.5] — 2026-11-01

### Fixed

- **The retention cleanup no longer stalls the server.** Every 10 minutes it
  deleted old status events with a full scan of the events table, holding
  SQLite's write lock throughout. Every write waited, and readers then ran
  out of connections, so dashboard actions took 20 seconds or more. The events
  table is now indexed by time, and old events are deleted in batches of
  1,000, so other writes get through between batches. A cleanup run over a
  second is logged as a `slow cleanup` warning.
- **Other queries on tables that grow with agent activity use indexes.** A
  scan of every query plan found three more full scans:
  - the health check's minute-by-minute orphan sweep, which runs under the
    write lock (it now reads only live sessions);
  - listing or deleting a workspace's sessions;
  - the active-agents list.

  The first start after upgrading builds the new indexes once, which takes a
  moment on a large database.

## [0.18.4] — 2026-11-01

### Fixed

- **A lost claim response no longer stalls a run for 10 minutes.** When the
  server recorded a claim but the worker timed out waiting for the reply, the
  run sat claimed under a lease the worker never got, and its item stayed at
  "approved", until the lease expired. A worker only polls when idle, so it
  now gets such a run back on its next poll. The same goes for a worker
  restarted mid-run. The item's move into its new phase no longer depends on
  the worker still waiting for the response.

### Added

- **Slow requests are logged.** Any request over a second is logged as a
  warning with the database connection pool's state, to tell an exhausted
  pool from SQLite write-lock waits. See [Log levels](docs/configuration.md#log-levels).

## [0.18.3] — 2026-11-01

### Added

- **Pull requests for implementations.** Set `pull_request = "draft"` (or
  `"ready"`) in a repo's push config, and the worker opens a pull request into
  the default branch after it pushes. Change-request rounds reuse it. The
  item preview links it next to View changes, and once the item is done it
  reminds you to merge it. Skopos still never merges.
- **Cleanup after finished items.** When idle, the worker tidies up after
  items it implemented:
  - Done items lose the worktree at once, and the local branch too if it was
    pushed.
  - Rejected items get a day's grace, because Reject can be undone. Then
    their pull request is closed unmerged, and they are cleaned up like done
    items.
  - An item skopos answers 404 for (deleted, or outside the worker key's
    scope) never has its pull request or branch touched. Only its worktree
    goes, after a week.
- **Re-implementation continues the item's branch.** When the worktree is
  gone, a new round starts from the local branch, or from the one on the
  remote, instead of the base, so its push stays fast-forward. A closed,
  unmerged pull request for the branch is reopened instead of a second one
  being opened.

### Changed

- **Upgrade note: a worker `push` block now needs `kind`.** A block with
  `remote_url` or `token_env` but no `kind` used to mean "don't push",
  silently. The branch then stayed on the worker, and links and reviews
  failed far from the cause. The worker now refuses to start with such a
  block, with an unknown `kind`, or with a push that has no `remote_url`. Add
  `kind = "github"` (or `"gitea"`, or `"none"`) and run `skopos worker check`
  before restarting the service.
- **Mark done says it doesn't merge.** The sign-off card now says to merge the
  pull request or branch yourself.

### Fixed

- **View changes no longer links to a 404 for unpushed commits.** A worker
  with no `push` for the repository keeps the branch to itself, so the
  forge has nothing to show. Workers now report whether they pushed. The
  preview then says "committed" instead of "pushed", warns that the branch
  is only on the worker, and drops the link. It also disables Second
  opinion, which can't fetch the branch either. For runs from older
  workers, it reads the same thing from a review that failed to fetch the
  branch.
- **The Second opinion button stands out.** It has a tinted violet fill in
  both themes instead of the plain style that blended into the sign-off
  card. The "again on this head" checkbox and the button now line up with
  the middle of the runner field.

## [0.18.2] — 2026-11-01

### Added

- **Stage tracker in the item preview.** It lists the six pipeline steps
  (Queued, Plan, Plan approval, Implement, Agent review, Your sign-off), each
  with a state mark and one line of evidence: who did it, the plan revision,
  the pushed commit, each reviewer's verdict and nits. The step waiting for
  you holds the buttons, under a short list of what you're approving. When a
  workspace has no review stage, the Agent review step says so instead of
  looking passed, and sign-off warns that no agent reviewed the commit.
- **Second opinions are listed under your sign-off** with runner, commit and
  verdict ("older commit" when they don't cover the current head). The
  button explains why it's disabled when that runner already checked this
  commit.
- **Six-dot pipeline strip on board cards**, so items waiting for you stand
  out without opening them.
- **"Needs you" view.** A count of items waiting for you (plan approval,
  sign-off, blocked) in the selected workspace (all of them under "All
  workspaces") beside the sidebar's Inbox entry and in the browser tab
  title; clicking it, or the new **Needs you** chip, lists just those. The
  inbox list API and MCP `inbox_list` accept `status=needs_you`.
- **View changes links**: the Implement step and the sign-off card link to
  the base to head comparison on GitHub or Gitea (from the workspace id).
- **Review findings and summaries unfold** under the Agent review step, and
  each second opinion's text opens from its line.
- **Plan steps at plan approval** for a single plan, not only for competing
  candidates.
- **Stuck-run warning**: a running step says so when its worker is offline
  or its heartbeat has stopped.
- **Item history** in the preview (who queued, approved, asked for changes,
  signed off, and pipeline failures), the **total agent cost** in the
  preview header, and a **full-screen preview on phones**.

### Fixed

- **Bulk delete with an aggregate filter** (`status=workflow` or
  `needs_you`) reported success and deleted nothing; it is now refused, and
  the board's Agent workflow lane no longer offers "Delete all" (pipeline
  items leave through Reject).

- **The item preview stopped updating live at `in_review`.** Second opinion
  results and new runs only appeared after closing and reopening it. The
  commit to approve was pre-filled into the note field, and a non-empty
  note pauses live refresh (to keep what you're typing).
- **Text in dialogs couldn't be selected or copied** (run errors, for
  example). Clicking plain text let the dialog's focus trap pull focus back
  to a button, which cancelled the selection. Dialog panels now take the
  focus themselves.
- **The second-opinion row appeared on items blocked by planning or
  implementation**, where the server refuses one. It now shows only at
  `in_review` or when a review or QA run blocked the item.

### Changed

- **A consistent, calmer dashboard.** Every button and field now follows
  one height scale (36/32/28px on desktop, growing to 44/40/36px on touch
  screens), so controls in a row line up; the per-button size overrides are
  gone. Actions say what they do by colour variant (approve, warn, destroy,
  navigate), and the main action of a card is a filled button (Approve,
  Mark done, Queue, Retry). Filters and the layout switch are segmented
  controls. Badges truncate with an ellipsis instead of clipping, and status
  names read as words ("awaiting approval"). Cards, dialogs and menus share
  one radius and surface style in both themes.
- **Inbox rows keep three or four actions visible** (View, the workflow
  action, Edit) and put the rest (Pin, Claim, Done, Convert, Discard,
  Delete) in a **More** menu that closes on Escape or a click elsewhere.
- **Accessibility:** focus outlines on every control (links, toggles, menu
  entries, fold-outs and checkboxes included); text contrast verified at
  4.5:1 or more across the inbox and item preview in both themes; touch
  targets at least 36px on touch screens and 24px everywhere.
- **Mark done shows the commit it approves**: the button reads "Mark done
  (approve 3f2a1bc)", and the line under it says a later push needs a new
  sign-off. It follows a new push live.
- **The item description and run history fold away.** The description
  starts folded once the plan is approved, and the run history always starts
  folded; the tracker summarises both.
- **Request changes at `in_review` in the dashboard**: the notes field there
  now sends the branch back to implementation (Slack `changes:` and the CLI
  already could).
- **The item preview is larger**, and its content, runs and actions scroll
  together, so the text is no longer squeezed by the actions below it.

## [0.18.1] — 2026-11-01

### Fixed

- **Pushes to GitHub failed with "remote: invalid credentials".** A
  `kind = "github"` push sent the token as `Authorization: Bearer`, which
  GitHub's git over HTTPS rejects. It now uses HTTP Basic with the user
  `x-access-token`, which works with classic and fine-grained personal
  access tokens and GitHub App installation tokens. Gitea pushes are
  unchanged.
- **An unpinned implement run no longer lands on Codex.** With every Claude
  account at its usage limit, the worker's fallback for a stage with no
  runner preference could pick a Codex account, which refuses implement —
  the item failed instead of waiting. The fallback now skips runners that
  can't run the stage, and the run pauses until the first capable account
  resets. Read-only stages still fall back to Codex.
- **`skopos worker runner list` pointed at the deprecated `--run-stage`
  flag.** Its closing hint (and the `runner add` prompts) now name
  `skopos workspace pipeline set` and the dashboard's Workspaces → Pipeline.

## [0.18.0] — 2026-10-31

### Added

- **Second opinions.** On an item at `in_review` (or blocked by its review),
  ask for one extra, advisory review of the exact head waiting for approval,
  by a runner you pick.
  - **Result:** appended as `Second opinion — <runner> @ <sha>`; the item's
    status never changes.
  - **Where:** the dashboard preview, Slack `second [runner]` (result posted
    to the thread), `skopos inbox second-opinion`,
    `POST /api/inbox/{id}/second-opinion`.
  - **Default runner:** a per-workspace or per-group setting in pipeline
    settings (`--second-opinion` on `skopos workspace|group pipeline set`).
  - **Limits:** approver-only, one at a time per item, `force` to repeat a
    runner on the same head, audited as `inbox.second_opinion`.
- **Codex runner (`kind = "codex"`)**, with a verified lockdown for
  read-only stages: plan, review, compare and second opinions. It refuses
  implement (Codex keeps `.git` read-only, so an implementer couldn't
  commit).
  - **Lockdown:** no user config, rules, AGENTS.md, skills, plugins or hooks;
    a permission profile that lets the shell read only the worktree, the
    clone's git directory and system paths; nothing writable; no network.
  - **Native structured output:** stage schemas are sent in the strict form
    OpenAI requires, and results are validated against the stage's own.
  - **Accounts:** a login directory per account (`CODEX_HOME`, a ChatGPT
    subscription) or `CODEX_API_KEY`. A login directory holding an
    `AGENTS.md` is refused (Codex always loads it), and `worker check`
    reports it.
  - Sessions resume (`codex exec resume`); usage limits pause the run until
    the reset Codex reports.
  - `skopos worker runner add` offers it; `runner list` shows it as
    read-only.
  - Verified on macOS (`SKOPOS_LIVE_CODEX=1 go test ./internal/worker -run
    'Codex.*Lockdown'`; the probe spends no tokens).
- **Antigravity runner (`kind = "antigravity"`, `agy`)**, for Gemini models
  now that the Gemini CLI is decommissioned. It is **wrapper-only**: agy
  always loads the worktree's `AGENTS.md`/`GEMINI.md`, takes its allowlist
  only from a settings file in `$HOME`, and ends a headless run at the
  first denied tool.
  - The account's `HOME` is its own login directory; each run writes the
    stage's allow rules into its agy settings (never the worker user's
    `~/.gemini`).
  - Runs use `--sandbox`, `--disable-slash-commands`, `--json-schema`,
    `--conversation` to resume and the stage timeout as `--print-timeout`;
    never `--dangerously-skip-permissions`.
  - `skopos worker runner add` offers it; `worker check` reports an account
    without a login directory or with user instructions in it.

### Changed

- Review worktrees also reset `.agents/` and `AGENTS.override.md` to the
  base version (Codex reads skills and instructions from them).

- A run report without `head_sha` keeps the run's recorded head instead of
  clearing it.

## [0.17.0] — 2026-10-19

### Added

- **Pipeline settings in the dashboard.** Which agents run each stage
  (plan, compare, synthesize, implement, review, qa), the review/QA decision
  rule and the agents default for items are now stored per workspace and
  edited without a restart: Workspaces → **Pipeline**, `skopos workspace
  pipeline show|set|clear`, `GET`/`PUT /api/workspaces/{id}/pipeline`, and
  the read-only MCP tool `workspace_pipeline`.
  - **Group defaults:** a workspace group (members or patterns such as
    `github.com/acme/*`) carries the same settings, so many repositories
    are configured once (`skopos group pipeline …`,
    `/api/groups/{id}/pipeline`). Per stage, the workspace's own setting
    wins, else its group's; two groups setting the same stage (or both
    setting the agents default) for a shared workspace is refused.
    Unregistering a workspace drops its settings.
  - Workspace settings are approver-only (root for groups), audit-logged
    with what changed, and apply from the next queued stage.
  - The dialog suggests runners your workers offer and warns about one no
    worker serving the workspace offers yet.
- **Worker presence.** Workers report their runners, workspaces, version and
  poll interval on every poll, so they appear from their first poll, not
  their first run. The Workers view shows busy / idle / offline and the
  version; a clean shutdown says goodbye (`POST /api/workers/{id}/offline`)
  so the worker shows offline at once.

### Deprecated

- **`--run-stage`, `--stage-policy` and `--agents-default`** on `skopos
  serve`. They are imported once into the pipeline settings at startup
  (stages a workspace has not stored yet; stored settings win and a
  differing flag only logs) and will be removed in the next release.

### Fixed

- A successful single-planner plan run no longer carries a false "item move
  to planning failed" note.

## [0.16.0] — 2026-10-18

### Breaking

- **Agent runs no longer load the worker user's Claude settings** — no
  `~/.claude.json` MCP servers, no `~/.claude/settings.json` allow rules or
  hooks, and no `CLAUDE.md` (user or worktree). If the worker sets
  `mcp_servers`, it must now set `mcp_config` to a JSON file with those
  servers (the daemon refuses to start otherwise). The agent CLI must
  support `--setting-sources`, `--restricted` and `--strict-mcp-config`;
  the daemon and `worker check` verify this.
- **`POST /api/inbox/{id}/approve` requires `revision_id`**, the plan
  revision the approver reviewed. Previously it bound to whatever was latest
  at click time, possibly a revision the planner wrote after the page was
  read. The dashboard, CLI and Slack relay all send it; scripts calling the
  endpoint must too (`GET /api/plans/{plan_id}/revisions`).

### Security

- **Agent runs are locked down** (`--setting-sources "" --restricted
  --strict-mcp-config`).
  - **Outside files.** `Read` could return files outside the worktree,
    including the worker's env file with the skopos key and push tokens
    (verified live). File tools are now confined to the working directory.
  - **Reviewer injection.** The CLI auto-loaded the worktree's `CLAUDE.md`,
    which during review is the implementer's own branch, so it could brief
    its reviewer. It no longer loads it.
  - **Worker-user settings.** The worker user's personal allow rules and
    hooks no longer apply to pipeline runs.
- **`setup` commands run with the scrubbed environment** (they inherited
  every daemon secret); `setup_env` passes what they need.
- **The worker registry is scoped.** `GET /api/workers` (the Workers view)
  showed every worker, with its runners and workspace ids, to any key. A
  scoped key now sees only workers serving its workspaces, with their lists
  cut to its scope. Registry rows belong to the key that first wrote them:
  another key reusing a worker id can no longer overwrite the row (its
  claims still work; runs were already bound to the claiming key).

### Added

- **Multi-agent review and QA (opt-in).** `--run-stage
  ws:review=security@claude,tests@opencode-glm` runs a stage on several
  agents, each with a focus brief from the repository
  (`.skopos/focus/<name>.md`, read at the approved base). They form a group
  that is decided once by `--stage-policy` (`any-blocks` by default, or
  `majority` / `all-pass`, optional `early-exit`, `timeout`). The decision
  writes one summary into the item (each member's result, blocking findings
  merged across reviewers, nits separately), blocks or advances the item, and
  shows in Slack's blocked and branch-ready messages. One runner per stage
  behaves exactly as before. New endpoint: `GET /api/runs/groups?item_id=`.
- **Multi-agent planning (opt-in).** `--run-stage ws:plan=claude,opencode-glm`
  runs several planners at one pinned base commit; each writes a candidate
  plan without touching the live plan. The gate lists them (dashboard cards,
  Slack `approve 2` / `approve glm` / `revise 2: notes`, CLI `inbox plan`);
  approving one makes it the plan exactly and the approval names it, its
  siblings are superseded. Revise one candidate (one planner reworks it) or
  re-plan all (round 2); an old round's candidates are never approvable.
  New endpoints: `POST /api/plans/{id}/candidates`,
  `POST /api/runs/{id}/pin-base`; request-changes takes an optional
  `revision_id`.
- **Plan judge and merge (opt-in).** After a multi-agent plan round,
  `--run-stage ws:compare=<runner>` scores the candidates and recommends one
  (shown at the gate and in Slack, never pre-selected), and
  `--run-stage ws:synthesize=<runner>` writes one more candidate combining
  them. Both are advisory: a failure opens the gate with the candidates as
  they are.
- **Per-item panel or solo.** Each item chooses whether its plan, review and
  QA stages use the repository's agent list (`panel`) or one agent (`solo`,
  the list's first runner); unset follows `--agents-default
  <workspace>=panel|solo` (`panel` by default). Set from every interface:
  dashboard *Agents* field and badge, Slack `#panel` / `#solo` in `new:` and
  `panel` / `solo` / `default` thread replies, `skopos inbox add|update
  --agents`, and the `agents` field on REST and MCP. Read at each queue, so
  it applies from the next stage; approver-only and audited once the item is
  in the workflow. Stored as `inbox_items.agents` (CHECK, NULL = default).
- **Review findings have a severity.** `blocking` fails a review; `nit` is
  reported and never blocks. The worker makes the verdict follow the
  findings instead of trusting the free-form verdict.
- **Run cost is recorded.** Workers now report each run's agent cost
  (`cost_usd`), shown on the dashboard's run rows, so fan-out can be judged
  by data.
- **Typed tables for new data.** `run_groups` is a STRICT table with CHECK
  constraints, Unix-millisecond timestamps and a partial unique index
  enforcing one open group per item and stage in the database.

- **Capability profiles** (`worker.profiles.<name>.<stage>`, repo `profile`
  / `stages`). skopos provides no isolation; the operator contains a stage
  with a `wrapper` (container, VM, sandbox tool) or Claude Code sandbox
  `settings`.
  - Extra `tools` and `env` are granted only to a contained stage. An
    uncontained grant is a config error (fail closed).
  - Each run records its `executor` (`local`, `wrapper:<hash>`,
    `sandbox:<hash>`).
- **Repo knowledge in every stage prompt.** The repo's `AGENTS.md` (or
  `CLAUDE.md`) and the plan's skills (`.skopos/skills/<name>/SKILL.md`) are
  read at the base commit, never the agent's branch.
  - The planner picks skills from an index, and item tags naming a skill are
    always included. Slack `new:` captures turn `#hashtags` into tags.
  - The selection is stored on the plan revision and covered by its hash, so
    approving the plan approves the skills. Existing revisions keep their
    hash.

- **Docs: a step-by-step pipeline tutorial** (`docs/guides/pipeline.md`)
  covers the server, keys, repo prep, stage routing, workers, the first item,
  Slack, scaling and troubleshooting. The worker reference is restructured,
  and the inbox and plans concepts now document the agent workflow and plan
  revisions.
- **Workflow actions from the CLI:** `skopos inbox plan | queue | approve |
  request-changes | retry | mark-done | reject`.
  - `plan` shows the revision an approval would bind: steps, skills and
    questions.
  - In a terminal, `approve` and `mark-done` show what they approve and ask
    to confirm. Without a terminal they require `--revision` or `--head`.
- **`skopos workspace add | list`.** Registering a workspace no longer needs
  `curl`.
- **Dashboard Reject.** The item preview has Reject, with a confirmation.
- **Status on workflow cards.** Kanban cards in the Agent workflow lane show
  their status (queued, blocked, awaiting approval…); the lane mixed them all
  with no way to tell them apart.
- **`skopos worker runner add | list | test`.** Configure runners without
  reading the docs.
  - **`add`** is a wizard: it detects installed CLIs, lists opencode's models,
    suggests names and sets up credentials. For a custom opencode provider it
    writes a providers-only config with the key moved to the env file. It
    previews and validates the edit before saving, then offers a live smoke
    test. Flags (`--kind --name --model …`) make it scriptable.
  - **`list`** shows CLI versions, lockdown status, accounts and claim offers.
  - **`test`** runs one real prompt per account through the locked-down
    runner, and fails accounts whose env references resolved empty.
  - `worker init` offers the wizard in a terminal.
  - `worker.runners` now defaults to the runners the accounts use.
- **Runner-agnostic worker.** An account's `runner` now really selects the
  agent CLI; before, every run executed the claude binary whatever it said.
  - **`opencode`** is the second built-in runner. Its lockdown is verified
    live against opencode 1.18.27: an isolated config, the `OPENCODE_DISABLE_*`
    switches, and an ordered `OPENCODE_PERMISSION` translated from the stage
    allowlist. MCP servers come from `mcp_config`, translated to opencode's
    format.
  - **Any other CLI** works via `[worker.runner_config.<name>] kind =
    "command"` (argv template). It is unverified, so it only runs inside a
    wrapper; an unwrapped stage refuses the run.
  - **Structured results** for runners without a schema option are extracted
    from the reply and validated against the stage schema. opencode gets one
    repair turn.
- **Review worktrees reset instruction and agent-config files to the base
  version** (`AGENTS.md`, `CLAUDE.md`, `.skopos/`, `.claude/`, `.opencode/`,
  …) before the run. No runner can pick up instructions the implementer
  wrote, and the diff still shows them.

### Fixed

- **Timestamps didn't sort in time order within a second.** They were
  stored as RFC3339Nano text, which trims trailing zeros (`…05.12345Z`
  sorted after `…05.123456Z`), and a few writers kept the local offset.
  Every timestamp is now written as fixed-width UTC with nine fractional
  digits (`internal/dbtime`), so queue order, lease expiry and timelines
  follow time order. Existing rows are rewritten once at startup.

- **Reviewers didn't see the approver's decisions.** The review prompt now
  includes the item's answers, approval notes and change requests. A live
  multi-agent run caught a security reviewer blocking on behaviour the approver
  had explicitly accepted; with the decisions in the prompt it became a nit.

- **Agent commands ran with the daemon's `$PWD`.** opencode trusts `$PWD` over
  the real working directory, and in a live test it edited and committed in
  the wrong repository. Every agent command now gets `PWD=<run dir>`, and
  opencode also gets `--dir`.
- **`accounts.model` was ignored** — it never reached the agent run.
- **Approvals are bound to what you saw (review M2).**
  - **Dashboard:** the preview fetches and shows the plan revision ("Approving
    plan revision #N"), and Approve sends it. A refusal reloads the preview.
    Kanban and list cards no longer approve: their quick action is **Review
    plan**.
  - **Slack:** plan-ready messages list the revision's own steps and skills,
    and `approve` approves exactly the revision shown. If the plan changed,
    or the relay restarted and can't know what you read, it re-posts the
    current plan; the old reply promised a re-post that never came.
  - **Newest plan in Slack:** plan-ready messages now quote the newest
    Enrichment. After a revise they used to show the first, outdated plan.
- **Discard on workflow items** showed in the list and always failed (400);
  it's hidden now, and Reject replaces it.
- **Item preview showed a second Close** under every loaded item, and an
  approved item's preview hid its Reject.
- **Dashboard styles could go stale after an upgrade.** The asset version
  hashed only `app.js`, so a release that changed only markup (new classes
  land in `style.css` alone) kept the old URL. Browsers then kept the old
  stylesheet, cached as immutable for a year. The version now covers every
  bundled file.
- **Phone header:** at 375px "+ New" slid under the key button, and the
  workspace menu ran off the right edge and scrolled the page sideways. The
  picker now truncates and the menu spans the screen; from `sm` up nothing
  changes.
- **Replan on a plan nobody is planning** answered "plan revision is locked"
  for a fresh plan with no revision. It now says what is wrong (`409`): no
  linked item (`link-plan` first), or the item's actual status. Amendment
  refusals also say why.
- **Dashboard accessibility (WCAG 2.2 AA) and consistency.** From a full UI
  review, audited live in both themes at 320px, 375px, a short 740×360
  screen, and desktop.
  - **Dialogs scroll.** A dialog taller than the screen ran off both edges
    with the page scroll-locked, so its title and buttons were unreachable on
    short screens or at 200%+ zoom. Every dialog now uses one shared shell
    that scrolls, has the same close button, traps focus and returns it.
  - **Light theme.** "approved" and "awaiting approval" badges were 1.2:1 and
    1.5:1 (no light colours for lime and orange). Status colours are now
    shared tone classes, defined once per theme and checked against every
    surface. One status→tone map replaces eight drifting ones ("running" and
    "queued" now look the same everywhere).
  - **Dark theme.** Secondary text (timestamps, authors, hints) went from
    2.3–4.1:1 to at least 4.5:1.
  - **One workspace dialog.** The header "+" and Workspaces → New workspace
    opened two different dialogs with the same element IDs, so the header
    dialog's labels pointed at the hidden copy. They're one dialog now (the
    header "+" is root-only, like creating workspaces). New and Edit key
    share one dialog too.
  - **Phones.** Every view has a page heading (it was hidden below `sm`). The
    closed menu no longer leaves its links in the Tab order off screen; open,
    it takes focus, Escape closes it and focus returns to the menu button.
    Toasts fit a 320px screen.
  - **Forms.** Field errors are linked to their inputs and focused on a failed
    submit; Enter submits every form dialog; the markdown editor has a label.
  - **Toasts.** Errors stay until dismissed, others pause while hovered or
    focused; errors are alerts, the rest status messages; solid backgrounds.
  - **States and names.** Layout and status-filter toggles expose
    `aria-pressed`; the tag-filter chip is a real button; Archive, Release,
    Discard, Promote, Edit and Revoke name their row; the workspace picker's
    name includes what it shows.
  - **Ranking without dragging.** Ranked inbox items get Move up/down in the
    list view (the board's drag-to-rank needed a pointer).
  - **Consistency.** One page-intro pattern, one empty state, one card style,
    shared badges and chips, "Delete all" everywhere.
- **Approval and change-request notes reached agents only from Slack.** The
  relay appended them to the item, which is where the stage prompts read
  them. The dashboard and REST endpoints only recorded them in the audit
  log, so a dashboard **Request changes** re-ran without the reasons. The
  service now appends notes for every surface, in the same transaction as
  the status change: `## Approval notes`, `## Review notes` (re-plan),
  `## Change requests` (re-implement) and `## Answers` (retry). Found while
  writing the pipeline tutorial.
- **The daemon dropped `runner_config`, `profiles` and `mcp_config`.** It
  copied a hand-picked list of `[worker]` fields from the config file, while
  `worker check` read the whole section. So the check passed a config the
  daemon then rejected or half-applied. The daemon now loads the whole
  section with flags on top, and an explicit `--workspace` now wins as
  documented. A reflection test fails if any future field is dropped.
  Found by an end-to-end run.
- **Implementers didn't know which commands they could run.** Under the
  lockdown, a Claude implementer made one combined Bash call that included a
  command outside its allowlist. The whole call was refused, and it
  concluded the shell was unavailable. The plan and implement prompts now
  list the implement stage's exact shell commands and the checks the worker
  runs afterwards. They say not to chain commands and that one refusal
  doesn't mean the shell is off. `pwd` is now allowed.
- **Breaking for prompt expectations:** the implement prompt no longer
  hard-codes a PHP verification rule (`php -l`, phpstan). Repo-specific
  verification belongs in the repo's `AGENTS.md`, with the tools granted by
  a stage profile.
- **Worker edits were audited as `via=cli`.** The worker now labels its
  requests `via=worker`.
- **Pinned runs borrowed other runners' accounts.** A run with a stage
  preference (plan on `opencode-glm`, say) fell back to any available account
  when its runner's were exhausted, and ran on another model. A pinned run now
  waits for its own runner, pausing until the earliest reset. Unpinned runs
  still fall back. A preference naming a runner no account feeds now fails
  with a clear reason instead of pausing forever.
- **Claims offered exhausted runners**, so the worker took runs it couldn't
  start and paused each one onto itself. Claims now offer only runners with a
  usable account.
- **One account's quota stalled the whole worker** for up to 30 minutes. It
  now keeps claiming while any account can work.
- **Review prompts listed no plan steps** — the template rendered the
  plan, but the stage never passed it; reviewers now see the approved steps.

## [0.15.0] — 2026-10-16

### Security

- **Slack: other senders can no longer redirect the gate messages** — the
  relay learned its outbound DM channel from *every* inbound event, before
  the user check, so anyone who DMed the bot (or posted where the app
  could see) became the recipient of every later plan, question and branch
  message. Posts now go to the configured user id until that user's own
  IM is learned, and only that user's `im` events are read at all. This
  also fixes gate messages being dropped after every restart until the
  user messaged the bot first.
- **Slack: `approve` / `done` are no longer buffered mid-run** — a
  buffered approval applied the instant the item reached the gate,
  approving a plan or head commit nobody had seen. They are now refused
  mid-run with a hint; `revise` / `changes` / `retry` / `reject` still
  buffer.
- **Workflow-item edits past the plan gate need the approver permission** —
  once a plan was approved, any in-scope key (agent and worker keys
  included) could rewrite the item title/content the implementer prompt
  reads, with no audit trail. From `approved` onward (and on any item
  whose plan approval is on record, e.g. blocked after approval) title
  changes and content rewrites now require the approver permission (403
  otherwise). Appends that keep the existing content as a prefix stay open
  — the worker records review verdicts, amendment reasons and re-plan
  enrichment that way — as do tags and priority; every edit to a workflow item is
  audit-logged as `inbox.edit` with the fields it changed. Workflow items
  can no longer move workspace (their runs, plan and branch live there);
  the dashboard edit modal hides the workspace picker for them.

### Fixed

- **Retry answers are applied atomically** — the answer was appended to the
  item outside any transaction, before the run was queued: concurrent
  retries (Slack + dashboard) lost one answer, and a failed queue or
  transition left the text behind with no audit entry, so the next retry
  duplicated the `## Answers` section. The append now commits with the
  status change, on the item re-read inside the transaction; answers are
  capped at 16 KiB.
- **Slack command parsing** — the separator was optional, so "Done with
  lunch" marked an item done, "reject, wait no" rejected it, and "news: CI
  green" captured and queued an item. A command is now the bare word or
  `word: <text>`; replies that merely lead with a command word get a
  syntax hint. Multi-line `new <ws>: …` captures honor the workspace
  selector, and the confirmation names the workspace.
- **Slack notifications no longer ride the request path** — an item
  transition posted to Slack (30s client timeout) and applied buffered
  replies synchronously, so a worker's run report could exceed the server's
  write timeout after the transition had already committed. Notifications
  now go through a bounded per-item-ordered queue with their own timeout;
  a full queue drops with a warning instead of blocking.
- **Slack Socket Mode transport** — pings were answered with a masked
  *text* frame, so Slack never got a pong; reads ignored cancellation and
  had no deadline, so a half-open socket (sleep, NAT timeout) hung the relay
  forever. The client now sends real pong/ping frames, times out a silent
  socket after 90s (keepalive pings every 30s), closes on shutdown,
  reassembles fragmented messages, rejects oversized or malformed frames
  before allocating, and validates the handshake (`Sec-WebSocket-Accept`,
  random key and masks) without losing a frame sent alongside the 101.
  The relay goroutines now stop with the server, and a panic in them is
  logged instead of crashing it.
- **`worker install --env-file` reached only the checks** — the service ran
  without it, found no key and restart-looped. A non-default env file is
  now passed to the service as `--env-file`.
- **`worker check` passed on the installer's shell environment** — an
  exported `SKOPOS_API_KEY` satisfied the check while the service never saw
  it. Checks now run in the service's environment (PATH, HOME, env file)
  and say so when only the shell has the key.
- **"NOT STARTED" installs started anyway at the next login / boot** — the
  plist is now written `Disabled` and the systemd unit `disable`d when the
  service is not started.
- **systemd re-install kept the old process** — `enable --now` on an active
  unit is a no-op; install now restarts it, matching launchd. Install's
  log hint uses `journalctl --user` for user units.
- **Dashboard: Edit in the inbox preview modal did nothing** — the handler
  had two statements (the CSP expression parser accepts one), and once
  that parsed, the editor never mounted (its `$refs` lookup ran from the
  button the modal's own `x-if` had removed), so Save would have blanked
  the item. One `editFromPreview()` method; the editor mounts by id.
- Slack ✅ reaction responses are now closed (a connection leaked per
  handled message).

## [0.14.1] — 2026-10-15

### Added

- **Worker registry (`GET /api/workers`)** — every claim now upserts what
  the worker offered and served (runners, workspaces, last seen) into a
  small `workers` table. The Workers view merges the registry with the
  run-history aggregates, so cards now show the offered `runners` line;
  workers appear with their capabilities even if their runs fall outside
  the key's scope. Capabilities are as of each worker's last claim.
- Workers nav icon (server-stack, matching the set); the view joined the
  dashboard refresh fan-out (header Refresh + the live reconciliation poll
  — runs publish no events, so polling is the mechanism); the per-view
  Refresh button removed.

## [0.14.0] — 2026-10-15

### Fixed

- **Alpine expression errors on every card (`inboxItemEditable is not a
  function`)** — a 0.12.2 edit accidentally deleted the method definition
  while removing a duplicated block; Pin/file-into and every downstream
  expression in those scopes silently never evaluated (much of the "data
  won't load until devtools" perception).
- **Kanban cards: the action buttons no longer eat half the card** — the
  shrink-0 button cluster beside the title grew with the workflow
  quick-action; titles now get the full card width and the buttons wrap
  onto their own row.
- **The workflow note input was invisible-grade** — it used a nonexistent
  `.input` class (the design system's is `.fld`) as a single xs-height
  line. It is now a labeled multi-line textarea sized for real retry
  answers ("Answer to the blocker (sent to the agent)", required-input
  gating unchanged).
- **Stale dashboard after redeploys** — the HTML carried only
  `Cache-Control: no-cache`; it now sends `no-store, must-revalidate` +
  `Pragma: no-cache`, so a cached page can never pair an old asset set
  with a new server.

### Added

- **Workers view** — a dashboard page deriving the execution fleet from
  run history: per worker, active run (busy/idle), succeeded/failed
  counts, workspaces served, stages executed, last activity. The server
  has no worker registry (it learns a worker when it claims; runners and
  versions need no registration to route) — the view states this honestly
  and a registry remains future work.

## [0.13.6] — 2026-10-15

### Added

- **Workspace selection from Slack** — `new <workspace>: <what to do>`
  files the item into a specific workspace: exact id or a unique suffix
  match against the registered workspaces (`new mailer: …` →
  `github.com/acme/mailer`). Unknown prefixes stay part of the
  title (so `new fix: the login` still captures literally); ambiguous
  suffixes are not selectors. `help` documents the form.

## [0.13.5] — 2026-10-15

### Fixed

- **Socket Mode could never dial** — Slack's websocket URLs carry no port
  (`wss-primary.slack.com`), and Go's TLS dial requires `host:port`; every
  connect failed with "missing port in address" and retried forever. The
  dial address now defaults `:443` for wss (`:80` for ws). The relay's
  websocket tests covered the read loop with a fake socket — the dial
  path had never run against a real host.

## [0.13.4] — 2026-10-15

### Fixed

- **The relay's enabled/disabled state is always logged at boot** — a
  missing env var skipped silently, which read as "relay broken"; now
  `slack relay disabled` names exactly which variables are missing.
  Fatal Socket Mode connect errors (invalid app token) also log instead of
  exiting quietly, and transient connect retries log with their backoff.

## [0.13.3] — 2026-10-15

### Fixed

- **Slack relay could never send its first message** — the bot's DM channel
  id was only learned from a successful send, which itself needs the
  channel id: every outbound post (capture confirmations, gate
  notifications) silently failed with channel_not_found. The channel id is
  now learned from inbound events (every message event carries it).
- **Slack events are now logged** like API traffic: connect/disconnect,
  every inbound event (type, user, channel, thread, text head), send
  rejections with Slack's error body — the relay is no longer a black box
  when diagnosing "no response".

## [0.13.2] — 2026-10-15

### Fixed

- **Code-index GC pinned a CPU core after every restart** — the GC's
  content-reclamation query probes `branch_files` by hash for every
  symbols/edges/blobs row, but `branch_files` had no index on `hash` (its
  primary key is branch+path): a full table scan per row, quadratic on
  large indexes. A goroutine dump found the server spinning in
  `sqlite3VdbeExec` at startup GC — it had coincided with the Slack relay
  deploy and was misattributed to it. Adds `idx_branch_files_hash` (built
  once on first open) with a regression test asserting the query plan uses
  it. The 0.13.1 Socket Mode ack fix stands on its own merits.

## [0.13.1] — 2026-10-15

### Fixed

- **Slack relay CPU spin** — the Socket Mode client never acknowledged
  envelopes (the protocol requires `{"envelope_id":…}` back over the
  socket), so Slack redelivered events and churned the connection while
  the reconnect backoff reset on every mere *connect* — a valid-token
  deploy pinned the CPU. Every envelope is now acked immediately
  (unknown types included), `disconnect` notices drop the connection for a
  clean reconnect, redelivered events dedup by message ts, and the backoff
  only resets after a connection actually lived ≥10s.

## [0.13.0] — 2026-10-15

### Added

- **Slack relay** — the agent pipeline's control surface in your DMs. Gate
  notifications post one thread per item (plan ready with the plan summary
  and questions, blocked with the reason, branch ready with branch/head/
  diffstat, done), persisted in `inbox_items.slack_thread_ts` so a restart
  re-binds instead of stranding replies. The approver's replies — user-id checked
  by the Socket Mode provider — drive the approver-gated actions with
  `via: slack`: `approve[: notes]`, `revise:`, `changes:`, `done` (head
  taken from the item's latest successful implement run), `retry:`,
  `reject`. Top-level `new: <what to do>` creates + queues an item in the
  workspace from `SKOPOS_SLACK_DEFAULT_WORKSPACE`; `help` lists commands.
  Replies that arrive mid-run are buffered and applied when the run
  finishes. The interim `SKOPOS_APPROVER_KEY` gate is gone — the relay acts
  in-process as an approver principal.

## [0.12.3] — 2026-10-15

### Fixed

- Dashboard preview modal's plan badge rendered the literal text `\u2192`
  instead of an arrow (a doubled escape shipped with the modal in 0.9.4;
  the list-row badge was always correct).

## [0.12.2] — 2026-10-15

### Fixed

- **Retry answers reach the planner** — the Retry answer was recorded in the
  audit trail only; the agent prompt reads the item CONTENT, so a requeued
  run re-read the same item and asked the same questions again. Retry now
  appends the answer as an "## Answers" section before re-queuing, making
  the dashboard Retry-with-note flow the complete Q&A loop.
- **Edit works on workflow items** — the server has allowed title/tags/
  content edits in every workflow phase since 0.9.3; the Edit button
  finally follows (hidden only for done/discarded).

## [0.12.1] — 2026-10-15

### Fixed

- **Worker stage prompts never rendered** — the template lookup used the
  glob path ("prompts/plan.md") while text/template's ParseFS registers
  templates by basename ("plan.md"), so every plan/implement/review stage
  failed at its first prompt render. Found by the first live worker run
  after its git credentials were fixed; no test had ever rendered a
  prompt. Regression test renders all three.

## [0.12.0] — 2026-10-15

### Added

- **Dashboard: workflow actions + run visibility** — the inbox preview modal
  now carries the gated human moves with a contextual note input: Queue
  (open), Approve / Request changes (awaiting_approval), Retry
  (blocked/failed), Mark done (in_review — head sha prefilled from the
  latest successful implement run). Cards and list rows gain the
  input-free quick action (Queue / Approve). Every item's runs render in
  the modal (stage, status, worker, attempt, branch, head) and live-update
  over SSE at each workflow transition — the "where is this processed"
  answer without a dedicated runs stream. Actions send X-Skopos-Via:
  dashboard for the audit trail; server-side authorization stays
  authoritative (a non-approver key gets the 403 as a toast). Also fixed:
  the list Done button no longer renders for workflow items (/complete
  refuses them), and succeeded runs no longer show chain-diagnostic notes
  as red failure lines.

## [0.11.0] — 2026-10-13

### Fixed

- **Review round 2 on the worker commands:** one precedence everywhere for
  the server URL and API key — flag > environment (incl. the env file) >
  `[client]` config (the CLI library's config binding made the config
  silently beat the env file, while `check` assumed the opposite);
  `worker install` now prints the config problems it found before the
  "NOT STARTED" line (and warns a previously installed service may still be
  running the old definition); the systemd start limits moved to `[Unit]`
  where they actually apply; `--system` resolves the target user's login
  PATH (sudo's secure_path is not it) with a `--path` override, and the
  agent-CLI check runs against the PATH the service gets. Account env
  expansion handles only the `${NAME}` form (literal `$` survives), and a
  leading `~` expands in account env values too; repo check commands scrub
  configured push-token envs; the temp-build warning is no longer dropped.
  Round 3 lows: `worker check` under `sudo --system` expands `~` against
  the target user's home (`user.Lookup`), the login-PATH capture survives
  chatty shell profiles (sentinel-prefixed line), and a deliberate behavior
  change is now documented — a bare `skopos worker` no longer picks up
  `[client]` from `~/.config/skopos` (the global config holds a personal
  key, not a worker key; services pass an absolute `--config` and are
  unaffected).

- **The documented macOS install path now works end to end** (review round on
  68651bc): `SKOPOS_API_KEY` (and the other env vars) in `skopos-worker.env`
  are actually seen by the daemon — the file loads before any value is
  resolved, flag → environment → config; `~` in `state_dir` and repo paths is
  expanded in one place (`Config.Default`) so install and the daemon agree on
  the state directory and launchd gets an openable log path; the service
  points at the stable binary on `PATH` (homebrew's `/opt/homebrew/bin`) —
  `filepath.EvalSymlinks` pinned the versioned Caskroom path, which dies on
  the next upgrade.
- Env-file parsing accepts the usual dotenv forms (`KEY="v"`, `export`,
  spaces) and warns when the file is group/world-readable. Everything the
  env file provides is dropped from agent environments — the file is the
  daemon's secret channel wholesale, not a pattern list.
- `worker install --system` writes `User=`/`Group=` (default `$SUDO_USER`)
  and refuses root without `--allow-root` — agent runs inherit the user.
- The plist is XML-escaped and throttled (`ThrottleInterval`); the unit gets
  `Restart=on-failure` with start limits, quoted `%%`-escaped `Environment=`,
  and no leading tabs; `--no-start` no longer enables linger; dry-run lists
  `daemon-reload`.
- Template: `protected_branches` includes `hotfix/**` (the scaffold protected
  less than the default); account credentials are `env = { ANTHROPIC_API_KEY
  = "${CLAUDE_1_API_KEY}" }` — `${VAR}` expands from the daemon environment
  (the env file), so secret values stay out of the TOML; `--server-url` on an
  existing config adds `[client]` when absent. Clean SIGTERM exits 0.

### Added

- **Worker lifecycle commands** — `skopos worker init` scaffolds the
  annotated `[worker]` config section (plus a `skopos-worker.env` for
  secrets; refuses to overwrite an existing section, preserves the rest of
  the file). `skopos worker install` / `uninstall` manage the daemon as a
  platform service: a launchd LaunchAgent on macOS, a systemd user unit on
  Linux (`--system` for a root system unit), with `--dry-run`/`--no-start`.
  Service definitions carry no secrets — the daemon loads
  `skopos-worker.env` (`--env-file`, default next to the config; the real
  environment wins) before parsing the config, so push tokens and the worker
  key live in one chmod-600 file on every platform. The generated unit
  captures the installing shell's PATH so the agent CLI is found inside the
  service. `skopos worker check` validates a config (key, repo clones,
  accounts, agent CLI) and install only starts the service when it passes —
  a placeholder config would otherwise restart-loop or claim runs it cannot
  execute. Docs: docs/deployment/worker.md; the example config gained a
  `[worker]` section.

## [0.10.0] — 2026-10-13

### Added — agent pipeline, lean 1b (docs/design/agent-pipeline.md)

- **Run queue** — a run is one stage (plan/implement/review/qa) of one
  item's lifecycle. Claims are single-transaction (two workers can never
  hold the same run); heartbeats extend leases; an expired lease re-queues
  as `interrupted` (not failed) **keeping affinity** — the run re-claims to
  the worker that owns it, and another worker takes over only via
  `resume_kind: branch`. Routing is a per-workspace stage preference
  (`--run-stage <workspace>:<stage>=<runner>`) — one axis, no tag engine.
  Success chains the next configured stage (or moves the item through the
  workflow matrix to `in_review`); failure blocks the item with the reason.
  REST: claim/heartbeat/report/pause/get/list.
- **Lease fencing** — every claim mints a 128-bit token (only its SHA-256
  is stored; the plain token appears once, in the claim response).
  Heartbeat, report, pause and cancel must present it (`X-Skopos-Lease`)
  and match the claiming key: a stuck old process or a second key sharing
  the workspace cannot touch a run it no longer owns (409). Quota pauses
  carry a dedicated `resume_after` — the owner reclaims the run via any
  claim once it passes; amendment pauses re-arm only on approval.
- **Atomic plan writes** — one transactional replace operation for both
  the first plan and every re-plan (`POST /api/plans/{id}/replan`, guarded
  by the planning phase) and for amendments (`/amend`, guarded by the
  amendment guard). The server owns the trailing "Review and push" step;
  worker steps are `implement`/`amendment` by mode, so the review step
  survives amendments.
- **`skopos worker`** — the execution plane as a subcommand of the same
  binary (the nomad/consul pattern). Deployment-agnostic daemon: needs only
  skopos over HTTP, a local clone per repo, and the agent CLIs on the host.
  Claude runner with
  quota/transient/auth classification, guarded worktrees, scrubbed agent
  environments (no SSH agent, no tokens, SSH git disabled, deny rules), and
  the only-push path (validated refspec, env-only token, never force).
  Worker ids must carry the `worker-` prefix (the default is
  `worker-<hostname>`); it marks worker-created plans so the retention
  cleaner's orphan delete (empty, unlinked, a day old) never touches
  hand-made ones.
- **Account pool (placement, worker-side)** — credentials picked at RUN
  START; quota deaths mark the account until the reset and fall to the
  next; stickiness is the run's affinity (a session belongs to the account
  that created it). Placement is worker policy — skopos knows nothing of it.
- **Notification module (scaffold)** — a provider interface with Slack
  Socket Mode transport (outbound-only, TLS, the approver's user id only). The
  sending path and reply filtering work; the command relay (replies driving
  approvals) is NOT wired yet — notifications go out, replies are not
  applied. Envs `SKOPOS_SLACK_BOT_TOKEN` / `SKOPOS_SLACK_APP_TOKEN` /
  `SKOPOS_SLACK_USER_ID`.

### Upgrade notes (from 0.9.x)

- Database changes are additive and migrate on `serve` (new `runs` table,
  `resume_after` column); no manual migration step. Back up `skopos.db`
  before swapping the binary as usual.
- No MCP tool or dashboard changes; the API surface only grows. (The runs
  `resume` endpoint from early 1b notes was removed before release — quota
  reclaims go through `resume_after`, amendment pauses through approval.)

## [0.9.4] — 2026-10-10

### Fixed

- **Dashboard: inbox preview modal** — a View button on every card and list
  row opens the full item detail (status, tags, workspace, linked plan,
  rendered content) for ANY status. Workflow items previously had no detail
  view at all: the kanban never expanded and the Edit button hides for
  frozen items.
- **Frontend build: `web/public/` is copied to dist again** — the
  rolldown-backed vite build stopped copying it with its defaults, so
  `theme.js` silently vanished from the bundle after `emptyOutDir` wiped the
  stale copy.
- **Dashboard render errors surface as 500** — an unchecked
  `ExecuteTemplate` error rendered a 200 with a completely empty body (one
  malformed attribute blanked the whole page; found live).

## [0.9.3] — 2026-10-10

### Fixed

- **Workflow items rejected content edits** — `PATCH /api/inbox/{id}` 400'd
  for any workflow status: the manual-path `editable()` guard predated the
  workflow, but enrichment, review notes and change requests legitimately
  travel on the item content through a run. Content/tags/title edits are now
  allowed in every workflow phase (UpdateItem never changes status; the
  gated actions remain the only way status moves). Found live: the
  executor's post-plan enrichment append failed and stranded an item in
  planning.

## [0.9.2] — 2026-10-10

### Fixed

- **Inbox list rejected the workflow statuses as a filter** — `GET /api/inbox?status=queued`
  (and every other workflow phase, plus the dashboard's `status=workflow` chip)
  returned 400: the filter validator still only knew the manual-path statuses.
  A worker polling `status=queued` saw nothing, and queued items never
  started. All workflow phases and the aggregate
  `workflow` filter are now accepted.

## [0.9.1] — 2026-10-09

### Fixed

- **CLI: `skopos inbox migrate-workflow` was missing its `--workspace`
  flag.** The change that scoped the migration to one workspace
  landed in the server (the endpoint validates and requires
  `workspace_id`) but the CLI patch failed to apply silently — the released
  0.9.0 binary still sent the old request body and rejected `--workspace`.
  The command now takes `--workspace <id>` (required) and sends it.

## [0.9.0] — 2026-10-01

### Added — agent pipeline, Phase 1a (docs/design/agent-pipeline.md)

- **Workspace groups for API keys** — a key's scope is its explicit
  workspaces plus its groups' members plus registered workspaces matching
  the groups' `path.Match` patterns (`*` never crosses `/`; no `**`).
  Resolved inside `LookupKey` on every request, so group edits apply
  immediately and newly registered matching workspaces join a key's scope
  straight away. Scope changes terminate the affected keys' SSE streams
  (group member/pattern edits, key scope edits, group deletion, and
  workspace registration that matches a pattern). Root-only
  `POST/GET/PATCH/DELETE /api/groups`; `skopos group create/list/add`;
  `skopos key create --group`, `key edit --group/--clear-groups`;
  `GET /api/keys/who-can?workspace=` reverse query; `whoami` explains each
  workspace with `via` (`explicit`, `group:<name>`,
  `pattern:<group>:<pattern>`).
- **Approver permission** — `api_keys.approver` (root implies it; agent and
  worker keys never get it) gates the workflow's human-only actions through
  `auth.RequireApprover`. `skopos key create --approver`,
  `key edit --approver/--no-approver`; `whoami` reports it.
- **Audit log (internal/audit, plan 01a0bf7c core)** — append-only record of
  mutations: dot-namespaced verbs (`inbox.queue`), `entity_type`+`entity_id`
  with workspace scoping, actors rendered at write time (`root`,
  `key <name>`, `agent <id>`, `system`, `migration`), and a `via` surface
  label. Retention outlives the data it describes (standard cleanup never
  touches it). No MCP read surface (by decision).
- **Inbox workflow (agent-pipeline §1)** — eight new statuses (`queued`,
  `planning`, `awaiting_approval`, `approved`, `implementing`, `in_review`,
  `failed`, `blocked`) behind the frozen transition matrix: human actions
  (`queue`, `approve`, `request-changes`, `retry`, `reject`, `mark-done`)
  are approver-gated; system transitions
  (`POST /api/inbox/{id}/transition`) are the executor's path. Every
  transition is audit-logged; `GET /api/inbox/{id}/timeline` is the item's
  workflow history.
- **Plan revisions and locking (§4)** — immutable step snapshots with a
  content hash and the planner's `base_sha` (`plan_revisions`). Approving
  locks the revision: structural edits (add/remove item, dependency
  changes) return 409 until an amendment snapshots a new revision; status
  and claim updates always pass. `POST/GET /api/plans/{id}/revisions`,
  `POST …/revisions/{id}/lock`.
- **Approvals (§4)** — append-only decisions naming immutable subjects:
  plan gate `<revision_id>+<base_sha>` (recorded and locked by `approve`),
  review gate `<head_sha>` (recorded by `mark-done` with `head_sha`).
  `GET /api/inbox/{id}/approvals`. `POST /api/inbox/{id}/link-plan`
  attaches the planner's plan mid-workflow.
- **Dashboard: Workspaces section** — a new top-level menu item combines
  workspace management and groups: registry list with group badges,
  create/edit dialogs (id, name, git URL) with group allocation checkboxes,
  group create/edit (name, description, patterns), and the who-can reverse
  query. Backed by `GET/PUT /api/workspaces/{id}/groups` (root-only), which
  replaces a workspace's explicit group allocations atomically and drops the
  SSE streams of keys in any touched group.
- **Code-review hardening (2026-10-01)** — the approval gate cannot be
  bypassed: manual complete/discard/convert refuse workflow items; a locked
  revision unlocks only through the amendment path (`amend-plan`: pause +
  superseding snapshot, inseparably), `DeletePlan` refuses while a linked
  item is in flight; approve binds to the revision the approver saw
  (`revision_id`/`content_hash`, hash re-verified against the plan, 409 when
  stale) and refuses items without a linked plan or revision; mark-done
  requires `head_sha`. Planning can block (retry returns to the blocked-from
  phase), request-changes picks its target by status, queued items can be
  rejected and claimed items queued. The migration is workspace-scoped,
  strips the workflow tags (idempotent), and can link plans + snapshot revisions.
  Audit `via` is validated (migration is internal-only, slack requires the
  approver), `actor_key_id` is always kept, and key management enforces
  root at the service layer as well.
- **One-time cutover from workflow tags** — `POST /api/inbox/migrate-workflow` and
  `skopos inbox migrate-workflow [--dry-run]`: the frozen tag→status table,
  idempotent, with audit backfill (`via: migration`); discarded items
  keep their status with backfilled history.

## [0.8.1] — 2026-09-24

### Fixed

- **Dashboard: kanban appeared empty after a redeploy** — two stacked
  causes. While the server restarted, the 5s fallback poll's failed
  fetches *blanked* the board (list rows were kept only by luck of
  timing); `fetchInbox` now keeps the current rows on transient failures
  (the header's connection pill already reports the outage). And after
  recovery, every lane kept a stale "—" empty-state next to its cards:
  the placeholder's `x-show` inside the lane `x-for` reads outer state,
  which the Alpine CSP build never re-evaluates — placeholders are now
  driven imperatively by `syncInboxLanes` (the `syncInboxExpansion`
  pattern) after every items change.
- **Dashboard: inbox card meta layout locked** — created + updated dates
  are one non-breaking, right-anchored group (they previously split
  across lines inconsistently depending on badge widths), and the
  context badges (workspace, claiming agent, plan) wrap as whole units.

## [0.8.0] — 2026-09-24

### Added

- **Inbox: address items by priority number (MCP)** — every
  item-addressing `inbox_*` tool except `inbox_update` (whose `priority`
  param already sets the rank) now accepts `workspace_id` + `priority` in
  place of `item_id`: "claim item #2 in <workspace>" is a single call. The
  number names the open/in-progress item currently holding it; frozen
  items with stale numbers never collide, `item_id` wins when both are
  passed, and a stale number returns not-found pointing at `inbox_list`.
  `inbox_list` advertises the convention, and `skopos_context`'s inbox
  rows now include each item's priority.
- **Dashboard: inbox cards show an "updated Xm ago" chip** next to the
  created age once an item has been touched (claim, convert, edit,
  reorder...). Untouched items show only their age; the bare age remains
  the created date. Interim recency signal ahead of the planned audit
  log, which will later add the qualitative "what happened" layer.

### Fixed

- **Dashboard: pinned/renumbered inbox rows went stale** — after Pin or a
  reorder, reused rows kept the old `#n` badge and Pin/Unpin label (the
  Alpine CSP build does not re-run row-level directives when the row key
  is unchanged). List rows and board cards now key on `item.priority`
  too, so rows re-create when renumbering changes them.
- **Dashboard: Pin/Unpin now visible in the newest/oldest sorts** — the
  buttons were hidden outside the priority lens; pinning is absolute (top)
  and unpin clears, so both are meaningful in any lens. Drag-ranking
  remains priority-lens only.

## [0.7.2] — 2026-09-22

### Fixed

- **Dashboard: mobile layout (WCAG 2.2 AA at phone widths)** — list rows
  in the Inbox and Plans now stack their action buttons below the title
  on narrow screens (the old side cluster was `shrink-0` and overflowed);
  the inbox toolbar's search/tag/sort group wraps; the header drops the
  view title and shrinks the workspace picker below `sm` so nothing
  crowds; compact 24px buttons rise to 32px below `sm` (all regular
  buttons are already 36–44px). Verified at 390px and at the 320px WCAG
  reflow benchmark across every view: no page-level horizontal scrolling
  (the kanban board scrolls internally by design), tap targets ≥ 24px
  AA everywhere.

## [0.7.1] — 2026-09-22

### Fixed

- **Dashboard: stale cached assets after an upgrade** — the dashboard now
  references its scripts and styles through content-versioned URLs
  (`/static/app.js?v=<hash-of-bundle>`, recomputed at startup), so a
  browser holding a cached bundle from an older binary can never run
  stale JavaScript against new markup — the "it works after a hard
  reload" failure mode. The HTML itself is `no-cache`; versioned assets
  are `immutable`.

## [0.7.0] — 2026-09-22

### Added

- **Inbox: manual complete** — items that finished without a plan (or
  ahead of it) can now be marked done manually: drag the card to the
  Done lane, the Done button in the list view,
  `POST /api/inbox/{id}/complete`, `skopos inbox complete --id`, or the
  `inbox_complete` MCP tool. Allowed from open/in_progress/converted
  (completing a converted item early is safe — the later plan-completion
  flip no-ops); done stays terminal and discarded items must be restored
  first.
- **Inbox: bulk purge** — `DELETE /api/inbox?workspace_id=…` permanently
  deletes items in one workspace, every status or one via `&status=`
  (the answer to "how do I wipe the accumulated pile"): `skopos inbox
  purge --workspace … [--status done]`, and Clear buttons on the board
  lanes. Workspace required for every principal; unfiled items are never
  matched; response reports the count. No MCP tool (operator concern,
  like the other purges).

- **Inbox: reopen** — a wrong manual complete can be undone: done → open
  via drag-back-to-Open, the Reopen button, `POST /api/inbox/{id}/reopen`,
  `skopos inbox reopen --id`, or `inbox_reopen`. The claim, plan link,
  and priority are cleared — a fresh cycle.
- **Inbox: UX round** — the unfiled item's "file into workspace" control
  is now a full-width button opening a searchable picker modal (the old
  inline select was crammed into the card's metadata row and could not
  search); the control only appears on editable (open/in-progress)
  items. The modal follows the ARIA combobox pattern: focus stays in the
  search input, arrow keys move the active option, Enter picks, Escape
  closes, and Tab cycles within the dialog (options expose
  `aria-selected`/`aria-activedescendant` for screen readers). Error
  messages now use human terms ("item is in progress") while messages
  listing valid input values keep the API slugs.

## [0.6.0] — 2026-09-21

### Added

- **Bulk deletes** — two operator maintenance endpoints, both reporting
  the count (`{"deleted": N}`), with CLI and dashboard support and no MCP
  surface (keeping the toolset lean, as with audit reads):
  - `DELETE /api/sessions` purges sessions — one workspace via
    `?workspace_id=` (any key scoped to it) or every session on the
    server (root key only). The usual cascades apply: events, agent
    states, and session-scoped blackboard entries go with them; both
    the `sessions` and `blackboard` refresh events fire. CLI:
    `skopos sessions purge [--workspace …]`. Dashboard: "Delete all…"
    in the sessions header (hidden for non-root keys in the
    All-workspaces view).
  - `DELETE /api/blackboard/entries?workspace_id=…&entry_type=…` purges
    every entry of one type in one workspace, across all scopes and
    branches (floating bug/debt included). Both parameters are required
    for every principal. CLI: `skopos blackboard purge --type …
    --workspace …`. Dashboard: a per-type "Delete all" button in the
    blackboard view (shown when a workspace is selected).

## [0.5.3] — 2026-09-21

### Added

- **Dashboard: inbox sort control** — the inbox toolbar gained a sort
  select: priority (server rank order, the default), newest first, or
  oldest first, applied as a display lens over both the list and the
  kanban lanes and persisted across reloads. Date sorts parse the
  timestamps (`RFC3339Nano` strings do not compare lexicographically).
  Rank operations are disabled in date-sorted views — same-lane drop
  markers, Pin/Unpin, and drag-ranking require the rank-ordered view;
  cross-lane drag transitions keep working everywhere.

## [0.5.2] — 2026-09-21

### Fixed

- Kanban workspace badges still clipped longer org names after the
  host-strip change (`acme-industries/s…`): the badge cap is widened to
  fit real org/repo pairs; anything longer truncates with the full id
  on hover.

## [0.5.1] — 2026-09-21

### Fixed

- Workspace labels truncated the distinguishing part: badges and the
  header picker cut off from the right, leaving only the shared host
  (`github.com/acme…`). Labels now display host-stripped
  (`acme/shop`) across all views — kanban and list badges, the
  header picker, write-modal selects, the Sessions view, and index
  groups. Display-only: full ids remain the values everywhere, on
  hover (title attributes), and searchable in the picker; registry
  names still take precedence when set.

## [0.5.0] — 2026-09-21

### Added

- **Dashboard: workspace picker in the header** — the workspace filter
  moved from the sidebar footer to the sticky header next to the view
  title. The trigger is wider (full repo paths truncate with a tooltip)
  and opens a searchable panel: filter by name or id, arrow-key
  navigation, Enter to pick, Escape or click-away to close, checkmark on
  the current selection. The selection persists across reloads
  (localStorage) and is dropped automatically when the key can no longer
  see that workspace.
- **Inbox board: workspace badges and drop indicators** — kanban cards
  show a workspace badge in the All-workspaces view; same-lane drags
  show where the item will land (inset edge on the top or bottom half of
  the hovered card), cross-lane hovers get a dashed outline, and the
  dragged card dims.
- **Inbox: search and tag filter at the top of the page** — a debounced
  search box (title and content) and a tag select in the toolbar, active
  in both list and board layouts. Per-item tag chips keep working.

### Fixed

- Inbox drag-reorder in the All-workspaces board failed with 400
  ("reorder spans multiple workspaces"): reorder ids were computed from
  a cross-workspace fetch and included converted items with stale
  frozen priorities. Ids are now scoped to the dragged item's workspace
  and to open/in_progress items.
- The dragged kanban card never dimmed: a row-level `:class` bound to
  outer-scope state never re-evaluates in the Alpine CSP build (sixth
  documented silent mode, alongside `x-show` on newly added elements);
  both are now driven imperatively from TypeScript.

## [0.4.0] — 2026-09-20

### Added

- **Inbox** — a workspace-scoped capture queue for unprocessed work
  (docs/design/inbox.md): rough ideas in markdown that an agent claims,
  enriches, and converts into a plan; completing the plan completes the
  item automatically (plans completion hook, registrar pattern).
  - Lifecycle: `open` -> `in_progress` (CAS claim, 409 on conflict) ->
    `converted` (links an existing same-workspace plan) -> `done` (auto),
    plus `discarded`; content/tags frozen after `in_progress`.
  - Tags: normalized server-side (lowercase, `[a-z0-9._/-]`, <= 10 x 40
    chars), stored as a JSON array, filtered with a delimiter-safe LIKE.
  - REST: `POST/GET /api/inbox`, `GET/PATCH/DELETE /api/inbox/{id}`,
    `POST /api/inbox/{id}/claim|convert|discard`. Detail reads return
    `content_html` — markdown rendered server-side with goldmark (default
    config, raw source HTML escaped) and sanitized with bluemonday's UGC
    policy; adversarial tests pin the sanitization. Lists carry
    plain-text excerpts only.
  - MCP: `inbox_create/list/read/update/claim/convert/discard` (behind
    `tool_search` in lean mode) + an `inbox` section in `skopos_context`.
  - CLI: `skopos inbox add|list|show|update|claim|convert|discard|delete`
    with `--content`/`--file`/stdin (notes-vault migration) and repeatable
    `--tag`.
  - Dashboard: Inbox view with status chips, tag filter chips, rendered
    markdown, and a CodeMirror 6 markdown editor in the create/edit
    modals (CSP-compatible): markdown syntax highlighting themed via CSS
    variables, list continuation on Enter, active-line highlight,
    placeholder, Cmd/Ctrl+Enter to save. Unsaved edits are guarded —
    backdrop/Escape/Cancel ask for confirmation before discarding (an
    untouched modal still closes immediately). SSE type `inbox`.
    Rendering is injected imperatively: the Alpine CSP build PROHIBITS
    the html directive (a template guard test pins this).
  - Cleanup: `discarded`/`done` items deleted past the retention window.
  - **Partial priority ordering**: items may carry a priority (>= 1,
    smaller first); unprioritized items always sort after prioritized
    ones. `priority` on create/PATCH (0 clears), `POST /api/inbox/reorder`
    renumbers an ordered prefix atomically, `--priority N|clear` in the
    CLI, `priority` on the MCP create/update tools (-1 clears).
  - **Board layout (swimlanes)**: list/board toggle (persisted per
    browser); one lane per status with drag & drop — open→in_progress
    claims, in_progress→open releases, →discarded discards; drag onto a
    card to rank above it (prefix renumbers), drop at the lane end to
    unpin; cross-lane moves compact ranks. Converted/Done lanes are
    plan-driven ("auto"). List view gains Pin/Unpin and `#rank` badges.
  - **Unfiled captures**: creates may omit `workspace_id` (root only) —
    the item is unfiled: visible to root alone until filed via PATCH
    `workspace_id` / `skopos inbox file` / the dashboard's picker and
    "file into…" action. Scoped keys must name a workspace. The capture
    modal now shows an explicit workspace picker with inline validation
    (previously a missing selection failed with only a toast).
  - Fixed a pre-existing dashboard bug: the Alpine CSP build silently fails
    to bind two-statement `@change` expressions, so the plans item-status
    and add-dependency dropdowns never fired — all such handlers are now
    single-statement method calls (element passed in, method resets it).
  - Code-review round fixes: (1) list/board item ordering now sorts by the
    fixed-width UUIDv7 id — RFC3339Nano TEXT timestamps do not sort
    lexicographically (truncated fraction zeros), which made the
    priority/newest-first order flaky; (2) convert no longer leaks foreign
    plans (out-of-scope plan = uniform 404, mismatch detail only for
    in-scope plans) and unfiled items are rejected up-front; (3) MCP
    `toolError` classifies the inbox sentinels (unknown id, claim conflict,
    double-convert, frozen) as invalid-params instead of internal errors;
    (4) the plans completion hook fires only on the actual transition to
    completed; (5) reorder is per-board (one workspace per call);
    (6) `inbox_list` over MCP lets the root key omit workspace_id (unfiled
    items become discoverable); (7) dashboard fixes: item/plan detail
    expansion is driven imperatively (CSP x-show effects inside x-for rows
    do not re-run on outer-state changes — plan expansion was dead in
    production since the CSP migration), the modal X routes through the
    unsaved-edits guard, conversion plans are created in the item's
    workspace (no stray plans), reorder/pin/compaction compute ids from
    the unfiltered server list (tag/status filters no longer corrupt
    ranks), and the sidebar open-count badge only shows when the visible
    filters make it truthful.
  - **Restore from discarded**: `discarded` is no longer terminal — drag
    the card back to Open, the Restore button, `POST /api/inbox/{id}/restore`,
    `skopos inbox restore`, or the `inbox_restore` MCP tool returns it to
    open (stale claim cleared; `done` stays terminal — it belongs to its
    plan).
  - Dashboard polish: the markdown editor's focus ring follows the rounded
    corners (box-shadow on the host, matching the other inputs); the
    capture/edit modal is wider (max-w-4xl) with a much taller editor for
    long notes; board cards no longer expand inline (long content is
    unreadable in a narrow lane — read/edit via Edit or the list view); the
    list view no longer shows a plain-text excerpt while collapsed; the
    light theme now covers the fractional panel surfaces (kanban lanes,
    index/keys rows, workspace picker lists) that previously stayed dark.
  - **WCAG 2.2 AA pass**: primary/danger button fills meet 4.5:1 in every
    state and theme (light theme had dark-on-cyan 3.3:1 via a specificity
    accident); light-theme secondary text 4.4 → 7.7:1; placeholders meet
    4.5:1 in both themes; interactive control boundaries (inputs, buttons)
    at 3:1; card borders nudged for perceivability; small controls raised
    to the 24×24 minimum (lane buttons, tag chips, sidebar New, branch
    filters); the tag-filter chip responds to Space as well as Enter.
  - Escape now closes the inbox capture/edit dialog directly (consistent
    with every other dialog) — previously it toggled the unsaved-edits
    confirm and the dialog never closed; the confirm still guards the
    accidental paths (backdrop, Cancel, X).
  - New deps (pure Go): `github.com/yuin/goldmark`,
    `github.com/microcosm-cc/bluemonday`.

## [0.3.0] — 2026-09-15

The benchmark-response release: compactness, ergonomics, and indexing
accuracy driven by a 224-run index-effectiveness series (llm-bench over
phantom overlays; report in the llm-bench repo).

### Added

- **`code_find`** — the anchorless flagship: semantic-first tool for
  role/description questions with no identifier ("which class renders
  errors as HTML?"). Semantic search when embeddings are configured, with
  an FTS fallback that mines identifier-shaped tokens from the prose.
  Compact top-N by design (name, kind, file:line, matched_by, one-line
  summary). Measured regime: indexes delivered perfect recall where grep
  guessed 1/3 on role-based questions.
- **MCP lean tools** (`[mcp] lean_tools`, default off): hides non-core
  tools from `tools/list` behind the MCP `tool_search`/`execute_tool`
  meta-tools — schema bytes are step-level weight (~20 KB re-sent every
  turn); lean lists 11 tools / 10.7 KB (−47%). Hidden tools stay fully
  callable.
- **`skopos install --profile index|full`**: index profile drops the
  coordination steering and disables session reporting/heartbeats via a
  `SKOPOS_PROFILE=index` hook gate — the ceremony measured at up to ~40%
  of treatment tokens with zero contribution to solving.
- PHP: bare `SomeClass::class` in argument position now emits a
  type-reference edge (previously only the receiver idiom was captured).
- **.gitignore-aware indexing**: git checkouts skip ignored files (a
  fully-built working tree of a 12k-file repo had >100k files on disk —
  8× index inflation). Native matcher (negation, anchoring, dir-only,
  `**`); `SKOPOS_NO_GITIGNORE=1` opts out; non-git directories unaffected.
- `skopos setup --global` writes the client config to `~/.config/skopos`.

### Changed

- **workspace_id is optional** on every MCP read tool when the key is
  scoped to exactly one workspace (defaults to it); ambiguous scopes fail
  closed. The `skopos_workspaces` discovery turn is no longer necessary.
- **Terse results by default**: `code_search`/`code_symbol` return
  name/kind/file:line/signature; doc comments, modifiers, and attributes
  require `detail=true`. Tool descriptions dieted (28 tools: 23.0 →
  20.3 KB); the routing decision tree lives only on `code_search`/`code_find`.
- `code_callers` gains a `kinds` filter (MCP/CLI/REST): `kinds=call` is
  true call sites, excluding the definition/type-reference edges that
  made compliant agents wrong under every provider tested.
- Agent block v5: three-line question-shape decision tree (named
  identifier → code_search/code_symbol; role/description → code_find;
  literal string → grep) replacing the prose that measured as
  quotable-and-ignorable.
- Hook readiness: remote mode is always ready — the session briefing
  prints in every remote-configured repo, indexed or not.
- Config search path: repo-local skopos-config.toml, then
  ~/.config/skopos/skopos-config.toml — every checkout inherits remote
  mode instead of silently reverting to local.

### Fixed

- `skopos index push` failed on large repos: the manifest hit the general
  1 MiB JSON cap (~10k files); now decodes under the commit-sized 64 MiB
  cap, and oversized bodies return 413 instead of a misleading 400.
- `skopos install --workflow remote` always updates the stored key (the
  preserve-if-absent rule kept revoked keys after rotation).
- MCP agent credentials baked per-agent into hook scripts (chmod 600,
  env-overridable) — hook CLI calls authenticate as the agent.

## [0.2.4] — 2026-09-14

### Fixed

- **`skopos index push` failed on large repos**: the manifest step decoded
  with the general 1 MiB JSON cap, but a manifest carries one entry per
  file (~100 bytes) — repos past ~10k files got "invalid request body" and
  could not push at all. The manifest now decodes under the commit-sized
  64 MiB cap (~500k files of headroom); blobs and commit were already
  capped appropriately. Oversized bodies now return 413 with guidance
  instead of masquerading as malformed JSON.
- `skopos install --workflow remote` always updates the stored key (last
  install wins): the previous "write only when absent" rule kept a revoked
  key in the global client config after re-installing with a rotated
  credential, 401-ing the CLI while the hooks kept working.

## [0.2.3] — 2026-09-14

### Added

- **Global client config fallback**: the client config is searched CWD
  first, then `~/.config/skopos/skopos-config.toml` (explicit XDG path on
  every platform) — previously it was repo-local only, so any checkout
  without one silently reverted the CLI and hooks to local mode even with
  a remote MCP server configured globally. In new projects the session
  hook stayed silent and the local-mode instructions steered agents into
  starting their own local skopos server instead of using the remote one.
  `skopos setup --global` writes to the global path.
- **`skopos install --workflow remote|local`** (per agent): remote writes
  the shared global client config (server_url always; api_key only when
  absent, so one agent's install never overwrites another's terminal
  default) and bakes this agent's API key into its hook scripts
  (skopos-common.sh, owner-only, env-overridable) — hook-driven CLI calls
  (heartbeats, index queries) authenticate as the agent. local writes
  nothing.
- Session hooks treat remote mode as always ready — the briefing now
  prints in every remote-configured repo, indexed or not.

### Fixed

- Dashboard Index view with "All workspaces" selected listed every
  workspace's indexes grouped (with a "not indexed" state) instead of
  querying the literal id "default" and showing nothing.

## [0.2.2] — 2026-09-14

Sessions that tell their story: automatic progress data from the hooks, and
a dashboard that reads well with it.

### Added

- **Automatic session heartbeats** (agent hooks, block v4): the
  SessionStart hook begins a skopos session, stores its id in the
  gitignored `.skopos-session`, reports the start, and tells the agent the
  id so `report_status` calls join one timeline (omitting session_id
  mints a new session per call — the source of 1-2 event slivers). The
  PreToolUse hook fires a throttled (5-minute) fire-and-forget heartbeat
  on every tool call, so working agents stay off the stuck list and the
  timeline fills in without agent discipline. Heartbeat events carry
  `metadata.source=hook` / `heartbeat=true`. Agent identity derives from
  the hook install directory + hostname. Instructions now ask for a
  report at least every ~10 minutes on long tasks.
- **Session timeline** (dashboard): chronological events with consecutive
  heartbeats collapsed into compact rows ("N auto heartbeats · alive 12m"),
  an AUTO badge on hook/server events, "silent for Xm" gap markers,
  per-event progress bars and step chips. Session cards show "active Xm
  ago" and "ran Xh Ym"; the detail header adds started-time, duration,
  and last activity.

### Fixed

- The zsh completion script was not installable: it lacked the
  `#compdef skopos` first line (compinit ignores fpath files without it)
  and registered completion for the binary's absolute invocation path
  instead of the command name. Both standard install forms now work.

## [0.2.1] — 2026-09-14

### Fixed

- The `blackboard`, `plan`, and `report` CLI command families ignored the
  `[client]` section of skopos-config.toml (no ConfigPath on their
  `--server-url`/`--api-key` flags), so with a configured client they
  dialed localhost instead of the server. `index` and `key` commands were
  unaffected. Found verifying the v0.2.0 deployment.

## [0.2.0] — 2026-09-14

The multi-tenant release: scoped API keys replace the single shared key, so
each agent, machine, or integration gets a credential limited to chosen
workspaces instead of access to everything (previously the only workaround
was deploying multiple server copies). Hardened by two further external
pentest rounds against the feature.

### Breaking

- **Writes require `workspace_id` for every principal, root included** —
  unscoped entries rendered into every workspace's knowledge bundle (the
  cross-workspace noise and poisoning-amplification channel). Legacy
  workspace-less rows have no read path at all (wipe or re-scope at
  upgrade; `DELETE FROM blackboard_entries WHERE workspace_id IS NULL`).
- **Out-of-scope by-id operations return 404, identical to nonexistent
  ids** (no cross-tenant existence or ownership oracle). Explicit-workspace
  operations return 403 listing the caller's accessible workspaces. MCP
  maps both to invalid-params.
- **Unscoped reads return exactly the caller's slice** of the data — never
  other tenants' rows.
- **Workspace management and server-side index refresh are root-only**:
  registering workspaces, setting `git_url`, dropping indexes, and
  minting/editing/revoking keys.
- **Session workspace bindings are immutable** — a status report can no
  longer re-scope an existing session (it authorizes against the session's
  actual workspace, never the client-declared field).

### Added — multi-key workspace scoping

- DB-backed scoped API keys (`sk_` + 256-bit, stored as SHA-256 hash +
  display prefix, never in plaintext): scope `*` or an explicit workspace
  list; soft revocation keeps the audit trail, hard delete removes old
  keys. `last_used_at` recorded at most once per 5 minutes per key.
- Full key lifecycle on every surface: REST (`POST/GET/PATCH
  /api/keys`, `DELETE` with `?hard=true`), CLI (`skopos key
  create|list|edit|revoke|delete`), and the dashboard's root-only Keys
  view (create with one-time secret + copy-to-clipboard, edit dialog,
  revoke, delete). `skopos key generate-root [--quiet]` mints a strong
  root credential offline with rotation guidance.
- `GET /api/whoami` resolves the caller's identity and accessible
  workspaces; the dashboard adapts its workspace picker and write dialogs
  to the signed-in key.
- Authentication resolves once per request to a principal (root key,
  DB key, or internal caller) carried in the request context; enforcement
  lives in the service layer, covering REST, MCP, and CLI uniformly.
- MCP `skopos_workspaces` tool lists the caller's accessible workspaces
  for agent self-discovery.
- Server-stamped provenance: the resolved key (id + name) is recorded in
  `report_status` event metadata — an audit counterpart to the
  client-asserted `author_agent_id`.
- SSE streams are scope-filtered per subscriber and **terminated
  immediately when their key is revoked**. Events are published by the
  mutating services with the authoritative workspace (no inference from
  requests); read-only MCP calls are silent.

### Security

Two further external pentest rounds (one gray-box against a live keyed
deployment, one against the deployed multi-key build); all findings
remediated with regression tests and live oracle replays:

- **Session takeover via declared-workspace authorization** (CVSS 6.3):
  reports authorized the client-declared workspace and could rebind and
  seize foreign sessions — closed by ownership resolution + immutable
  bindings (the Breaking entries above).
- **Cross-workspace session-events read** (`GET /api/sessions/{id}/events`
  skipped the scope check its siblings enforced) and **agent
  enumeration** via `skopos_context`'s agents section — both scoped.
- **Plan reference injection**: `plan_add/remove_plan_dependency` now
  scope-check the referenced plan, not just the parent.
- **SSE tenant isolation was inoperative** (attribution ran after bodies
  were drained; path values invisible through the middleware chain;
  fail-open delivery): rewritten as service-layer publishing with
  fail-closed delivery.
- `skopos setup` client config is `0600` on every write, not only
  creation.

### Fixed

- All-workspaces keys crashed the dashboard key list (`workspaces: null`
  from the API killed the render); the API now emits `[]` and the UI
  tolerates null.
- The 401 key prompt no longer pre-fills the just-rejected key (pasting
  over it without selecting-all appended and produced another 401).

### Docs

- New `docs/concepts/api-keys.md`; README, getting-started,
- workspaces concept, configuration reference, and all seven agent
  integration guides updated for root/scoped keys; `openapi.yaml` covers
  the new endpoints and the 403/404 scope semantics (guard test in
  lockstep).

## [0.1.2] — 2026-09-14

Security release: second external penetration-test round (gray-box against
a live keyed deployment), all seven confirmed findings remediated with
regression tests and attack-oracle replays.

### Breaking

- **MCP read tools now require `workspace_id`** — `blackboard_read` and
  `skopos_context` fail closed with invalid-params when the scope is
  omitted, instead of silently returning every workspace's entries, plans,
  and sessions. REST and the dashboard keep their explicit
  "All workspaces" filter. Agents should derive the id via
  `skopos workspace` or the git remote (the v3 instruction block and
  session hook already say so).

### Security

- **SSRF & internal repository indexing via `git_url`** (CWE-918):
  server-side code-index refresh now accepts `http(s)` URLs to public
  hosts only — `git://`, `ssh://`, and scp-like transports are rejected,
  as are IP literals in loopback/private/link-local/unspecified ranges,
  `localhost`, embedded credentials, and leading-dash values (git option
  parsing); `git clone` arguments are terminated with `--`. Residual,
  documented: hostnames resolving to internal IPs and redirects to
  internal targets require a deployment-level egress allowlist.
- **Agent-context poisoning** (CWE-74): blackboard entry text rendered
  into the knowledge bundle (and plan-item titles in `skopos_context`)
  is now flattened to single-line, metacharacter-escaped, and
  length-capped, and the bundle opens with a provenance banner telling
  consuming agents that entries are data — instructions inside entries
  must never be followed. Forged "## System Instructions" headings no
  longer round-trip structurally; entry data itself is preserved.
- **Plan state-machine bypass on updates** (CWE-1050): item updates now
  re-validate inside the transaction — no marking items done while
  dependencies are unfinished, no reopening done items, and items of
  completed/archived plans are frozen (the create and dependency-add
  paths already enforced these invariants).

### Fixed

- **Silent write loss under concurrency** (CWE-1291): the SQLite DSN now
  sets `_txlock=immediate` — DEFERRED read-then-write transactions
  deadlocked with SQLITE_BUSY under contention and dropped writes (the
  live test lost 5 of 6 concurrent item adds). Pinned by a dedicated DSN
  test plus barrier-based regression tests.
- **Plan-item claim race** (CWE-362): claiming is now a compare-and-swap
  — exactly one concurrent claimant wins; losers receive HTTP 409 /
  MCP invalid-params instead of a success whose ownership was silently
  overwritten. Re-claim by the owner and release still work.
- **Blackboard promote lost-write** (CWE-367): the scope UPDATE now runs
  inside the deciding transaction and commits (it previously executed on
  the pool outside the transaction and was never committed, so
  concurrent promotes downgraded entries every caller was told had
  promoted).

### Hardening

- `/static/` no longer serves directory listings; the dashboard CSP adds
  `object-src 'none'`.

## [0.1.1] — 2026-09-13

Post-deploy hardening follow-up to 0.1.0.

### Added

- `skopos serve` refuses to start without embedded frontend assets
  (`web.VerifyAssets`): a binary built without `task frontend-build`
  previously served a dead dashboard — every asset 404s, with no error
  anywhere. Release tests now gate the bundle (goreleaser builds the
  frontend before `go test`; unbuilt local checkouts skip).
- Agent instructions (AGENTS block v3) direct agents to pass
  `workspace_id` to `skopos_context` — unscoped reads span every
  workspace on the server — and the session hook now prints the
  repo's workspace ID in remote mode.

### Fixed

- Dashboard silently rendered empty lists when the browser had no
  (or a wrong) API key stored: reads swallowed 401s by design, with
  no prompt anywhere. Any 401 now opens the key modal with a toast
  (latched per key change so polling/SSE retries don't spam), and
  saving the key refreshes immediately instead of waiting for a
  manual Refresh.
- Session-derived workspaces are now auto-registered server-side on
  every accepted status report (`status.Service` workspace
  registrar, wired like the code-index push path). The documented
  behavior previously existed only in the dashboard's JS heuristic —
  workspaces used purely via MCP never persisted to the registry.
- The dashboard Index view no longer falls back to the literal
  workspace id `default` (matches nothing); it uses the first
  registered workspace.
- `web/dist/.gitkeep` is actually tracked now (the `.gitignore`
  comment claimed it was, but the root `dist/` pattern excluded the
  parent directory and blocked the negation) — fresh clones could
  not compile `//go:embed all:dist` at all. The web build script
  recreates the placeholder, since vite empties `dist/` on build.

## [0.1.0] — 2026-09-13

The code-index release: skopos grows from agent coordination into a central,
branch-aware code intelligence server. First pre-1.0 **breaking** release.

### Breaking

- **`skopos init` is removed** — `skopos setup` covers all workflows
  (local index, remote client, run-server).
- **A configured API key now gates every endpoint** — reads, writes, MCP,
  SSE, and metrics. Previously read endpoints were open. Auth-less servers
  remain fully open but bind to loopback only.
- **Default bind is `127.0.0.1`** (was `0.0.0.0`). Exposing the server
  requires `--server-host 0.0.0.0` plus an API key, or the explicit
  `--insecure-no-api-key`.
- **Server-side refresh restricts `git_url`**: `file://`, absolute paths,
  `~`-prefixed, and `..`-traversing values are rejected (SSRF and
  arbitrary-local-repository read were possible before).
- Symbol search queries are capped at 256 bytes (FTS CPU abuse surface).

### Added — code index

- Central, per-workspace, per-branch symbol index over 206 embedded
  tree-sitter grammars; 15 language profiles with per-language extraction.
- Symbol cards carry **doc comments** (PHPDoc, JSDoc, Godoc, docstrings,
  Javadoc, C# XML — summary + `@throws`/`@deprecated`/`@see`; declaration
  data always wins over stale doc tags), **modifiers** (visibility, static,
  abstract, …), and **attributes** (PHP 8 `#[…]`, decorators, annotations).
- Call graph with labeled edges: calls, `new` instantiations, type
  **references** (params/returns/properties/`instanceof`/`catch`),
  inheritance (**extends/implements**, trait use, Go embedding, Ruby
  include, Rust `impl Trait for Type`), and file **imports**.
- Fields, properties, constants, and enum members are symbols.
- Qualified names (`Class::method`); `impact` reaches subclasses and lists
  **overrides**; `dead-code` respects usage kinds.
- Indexing modes: local build, incremental **push** to a central server
  (content-addressed, manifest-negotiated), and **server-side refresh**
  (clone/pull by the server, optional `--refresh-interval` polling).
- Optional **semantic search**: any OpenAI-compatible embeddings endpoint
  (local Ollama works), RRF fusion with `matched_by` provenance
  (`fts`/`vector`/`both`), vector storage embedded in SQLite or external
  **Qdrant**; embeddings are versioned per model+policy and rebuilt
  automatically on change.
- Query surfaces: CLI (`search`, `symbol`, `outline`, `who-calls`,
  `call-tree`, `impact`, `dead-code`, `cycles`, `branch-diff`, `deps` — all
  `--json`), 26 MCP tools, REST under `/api/codeindex/…` (OpenAPI spec
  kept in lockstep by a guard test).
- Path-prefix scoping (`--path` / `path` param) on search, who-calls,
  callees, dead-code, and dependencies; visibility/attributes searchable
  as text; `bm25` column weights so names outrank doc mentions.
- Embedding coverage and last-pass error in `index status`; daily index
  GC of unreferenced blobs/vectors; `skopos index cache-clean`.

### Added — integrations & UX

- `skopos install` for **seven agents** (Claude Code, Codex, Gemini CLI,
  GitHub Copilot, Kiro, opencode, ZCode) with each agent's documented
  config schema, a managed behavioral block in its instructions file, and
  hook suites for Claude Code and ZCode (session briefing, prompt-time
  code pre-fetch, search nudges, memory reminders — mode-aware via
  `skopos mode`).
- `/skopos` exploration skill; agent-builder artifact set.
- `skopos setup` wizard; real shell completion (bash/zsh/fish/PowerShell);
  clean terminal errors; dashboard **Index** view; docs overhaul
  (local/remote guides, configuration reference, per-agent integrations).

### Fixed

- Warm parse cache uploaded **empty indexes** to fresh servers after
  `drop-workspace` or a server switch (major data loss).
- Background embedding failures were silent; passes now log and surface
  in status.
- Semantic ranking pooled RRF credit across duplicate definitions (CSS
  selectors outranked true matches).
- Embedding text now includes split identifier tokens and doc summaries
  (camelCase names are opaque to embedding models).
- MCP `code_search` ignored its `semantic` parameter.
- Per-language profile definitions leaked across languages via a shared
  map alias.
- Rune-unsafe truncation could store invalid UTF-8.

### Security

- Two external penetration-test rounds remediated: index-directory
  traversal via crafted workspace/git URLs, SSRF and local-repo read via
  server-side clone, FTS5 CPU denial-of-service, file-descriptor
  exhaustion (index handles now LRU-bounded), LIKE-wildcard injection in
  blackboard search. Constant-time key comparison, browser-origin
  protection on `/mcp`, Host-header validation for loopback.

## [0.0.11] — 2026-09-09

Dependency refresh, auth improvements, documentation pass.

## [0.0.10] and earlier

See `git log v0.0.9..v0.0.11` — agent status, blackboard, plans,
workspaces, SSE dashboard, MCP server, Docker/Nomad deployment.
