# Inbox

The inbox is a workspace-scoped capture queue for unprocessed work: rough
ideas, future tasks, and notes not yet ready to action — the replacement for
a personal notes vault, wired into agent coordination. Design and decisions:
[docs/design/inbox.md](../design/inbox.md).

## Lifecycle

| Status | Meaning | Moves to |
|--------|---------|----------|
| `open` | captured, unprocessed | `in_progress` (claim), `done` (manual), `discarded` |
| `in_progress` | claimed by an agent, being enriched | `converted`, `open` (release), `done` (manual), `discarded` |
| `converted` | linked to a plan (`plan_id`) | `done` (auto with the plan, or manual), `discarded` |
| `done` | completed — with the linked plan, or manually | → `open` (reopen), terminal for the automatic hooks |
| `discarded` | won't do / superseded | → `open` (restore), retention-cleaned |

Title, content, and tags are editable while `open`/`in_progress` and in the
agent-workflow statuses (see [The agent workflow](#the-agent-workflow), which
adds rules after approval). Once converted, done or discarded, the item is a
frozen record. Claiming is compare-and-swap: another agent's `in_progress`
item returns 409.

## The workflow

1. **Capture** — `inbox_create` (or `skopos inbox add`, or the dashboard).
   Title + markdown content; rough notes and code pointers are fine. Tags
   are normalized server-side (lowercase, `[a-z0-9._/-]`, ≤ 10, ≤ 40 chars).
2. **Claim** — an agent picks the item up (`inbox_claim`), moving it to
   `in_progress`.
3. **Enrich** — `inbox_update` appends findings to the content. The
   convention (carried in the tool description): preserve the original
   content and append an `## Enrichment — <agent>, <date>` section.
4. **Convert** — the agent authors a plan with the regular plan tools and
   links it with `inbox_convert {item_id, plan_id}`. The plan must live in
   the same workspace.
5. **Done** — completing the plan (explicitly or by finishing all items)
   automatically flips the linked items to `done`. Items that finished
   without a plan (or ahead of it) can be marked done manually:
   `inbox_complete`, `POST /api/inbox/{id}/complete`, `skopos inbox
   complete --id`, or dragging the card to the Done lane. A wrong manual
   complete can be undone: `inbox_reopen` / `POST /api/inbox/{id}/reopen`
   / `skopos inbox reopen --id` / dragging back to Open returns the item
   to `open` with the claim, plan link, and priority cleared — a fresh
   cycle (the automatic plan-completion flip never reopens anything). A
   discarded item must be restored before it can be completed.

   Error messages describe states in human terms ("item is in progress");
   messages that list valid input values keep the API slugs
   (`open, in_progress, …`) — that is what callers must type.

## The agent workflow

Besides the manual claim → enrich → convert flow, an item can be **queued**
into the agent pipeline. Workers then plan and implement it, and you approve
at two gates. Setup: [the pipeline tutorial](../guides/pipeline.md).

| Status | Meaning | Moved by |
|--------|---------|----------|
| `queued` | waiting for a plan run | you (**Queue**, from `open`/`in_progress`) |
| `planning` | a worker's agent is writing the plan | the system (run claimed) |
| `awaiting_approval` | plan ready: Enrichment section + plan revision | the system |
| `approved` | you approved; the implement run is queued | you (**Approve**) |
| `implementing` | a worker's agent is implementing on a branch | the system |
| `in_review` | branch pushed (and agent review passed, if configured) | the system |
| `blocked` / `failed` | an agent needs an answer, or a run failed | the system |
| `done` | you approved the pushed head | you (**Mark done**) |

**Your actions** need a key with the approver permission
(`skopos key create … --approver`). Agent and worker keys never hold it. The
actions are available in the dashboard (item preview), the CLI
(`skopos inbox queue|plan|approve|request-changes|retry|mark-done|reject`),
over REST (`POST /api/inbox/{id}/queue|approve|request-changes|retry|mark-done|reject`)
and from the [Slack relay](../configuration.md#slack-relay-server).

- **Approve** binds to the plan revision you reviewed and its base commit.
  The REST call must name it (`revision_id`). The dashboard, CLI and Slack
  send the revision they showed, and a newer revision is refused.
- **Mark done** binds to the exact head commit.
- **Request changes** sends an item back: from `awaiting_approval` to a
  re-plan, or from `in_review` to a re-implementation.
- **Retry** answers a blocked item.
- **Reject** discards it.

Notes given with **Approve**, **Request changes** and **Retry** are appended
to the item, together with the status change, as `## Approval notes`,
`## Review notes` and `## Change requests`.

**Questions and answers** are a record of their own. The planner and the
implementer ask through their run (`POST /api/runs/{id}/questions`, the
worker's key and lease); each set records who asked, the run, what it was
about (plan revision and base, or a commit) and whether the item waits on
it, and the item gets a `## Questions — planner|implementer` section written
from it. Answers come with **Approve**, **Request changes** and **Retry**
(`answers`: a list of `{question_id, option, text}`, or free text read line
by line against the open questions), or on their own while the item waits
(`POST /api/inbox/{id}/answers`, **Save answers**, Slack `answer:`, `skopos
inbox answer`). A correction names the answer it replaces (`replaces`).
Each answer records who gave it, through which surface, with which action
and approval; the item gets an `## Answers` section written from them, and
the response's `answers_matched` says what the text was read as. Open
questions a gate passes unanswered are recorded as skipped and listed in the
response's `answers_skipped`. A bare `1) a` that could answer more than one
open set's question is refused; approving a candidate makes its own set the
one a bare number answers. The next run's
prompt reads the decisions from the record
(`POST /api/runs/{id}/questions/read`), which notes the first run that used
each answer. See [the pipeline tutorial](../guides/pipeline.md#6-run-your-first-item).

**System moves** (`POST /api/inbox/{id}/transition`) belong to the executor,
and the transition matrix refuses anything else. Every transition, approval,
question, answer and workflow-item edit is audit-logged with who acted and
from where: `GET /api/inbox/{id}/timeline`. "From where" is the
`X-Skopos-Via` header: the dashboard, the CLI, the worker and the Slack
relay send theirs (`dashboard`, `cli`, `worker`, `slack`); MCP calls record
`mcp`; a REST call without the header records `api`.

**Editing workflow items.**
- **No workspace moves.** A workflow item can't change workspace, because its
  runs, plan and branch live in that workspace.
- **Approved text is protected.** Past the plan gate (`approved` and later,
  or once a plan approval is on record), **title changes and content
  rewrites need the approver permission**. Appends that keep the existing
  content as a prefix stay open, because that's how workers record review
  verdicts and enrichment.
- **Tags** stay editable, but stages never read them live. Tags that name a
  repo skill are folded into the plan's approved skill selection at plan
  time.

## Bulk deletion

`DELETE /api/inbox?workspace_id=…` permanently deletes items in one
workspace — every status, or one status with `&status=` (`skopos inbox
purge --workspace … [--status done]`, or the board lanes' Clear buttons).
The workspace is required for every principal; there is no cross-workspace
variant, and unfiled items are never matched. The response reports the
count (`{"deleted": N}`). There is deliberately no MCP tool for this —
bulk destructive operations are an operator concern (REST, CLI, and the
dashboard), like the session and blackboard purges.

## Surfaces

- **REST**: `POST/GET/DELETE /api/inbox`, `GET/PATCH/DELETE /api/inbox/{id}`,
  `POST /api/inbox/{id}/claim|convert|discard|restore|complete|reopen`. List rows carry a plain-text
  excerpt; `GET /{id}` returns the full markdown plus `content_html`
  (rendered server-side with goldmark + bluemonday — safe by construction,
  pinned by adversarial tests); `?parts=1` adds `content_parts`, the content
  cut into the author's text and the pipeline's rounds.
  Questions and answers: `GET /api/inbox/{id}/questions` (the item's record:
  sets, each question's state and answers, free answers),
  `POST /api/inbox/{id}/answers`, `GET /api/inbox/questions` (the decision
  log across items; filters, paging, `format=csv`) and
  `GET /api/inbox/questions/summary` (counts in total, per workspace and per
  person). The full reference is `openapi.yaml`.
- **MCP**: `inbox_create`, `inbox_list`, `inbox_read`, `inbox_update`,
  `inbox_claim`, `inbox_convert`, `inbox_discard`, `inbox_restore`,
  `inbox_complete`, `inbox_reopen`, and `inbox_questions` (read only: an
  item's questions and answers, or the decision log). `skopos_context` includes
  an `inbox` section (open count + top 5 titles). In lean mode the tools are
  behind `tool_search`.
- **CLI**: `skopos inbox add|list|show|update|claim|convert|discard|restore|complete|reopen|purge|delete`;
  `skopos inbox questions --id <item>` (the item's full record, with the ids
  a correction needs) and `skopos inbox answer`; `skopos questions` (the
  decision log, `--format csv|json`) and `skopos questions summary`.
  `add`/`update` take `--content`, `--file <path>`, or `--file -` (stdin) —
  migrating a notes vault is a shell loop. `--tag` is repeatable.
- **Dashboard**: the Inbox view has two layouts (remembered per browser):
  a filtered list and a kanban board — one lane per status, drag between
  lanes to claim/release/complete/discard (and done → open to reopen),
  drag onto a card to rank above it, drop
  at a lane's end to unpin. Unfiled items are filed through a searchable
  picker modal. Both render content as markdown and edit
  through an embedded CodeMirror 6 editor.

## Priorities

Items are **partially ordered**: a `priority` (>= 1, smaller first) can be
set on any subset — items without one always sort after all prioritized
items (newest first). Priorities are editable while a item is
open/in_progress (the enrichment freeze applies). Surfaces: `priority` in
create/PATCH (`0` clears), `POST /api/inbox/reorder {ids}` renumbers the
ordered prefix 1..N, the dashboard's Pin/Unpin and drag ranking (Pin/Unpin
in every sort lens — the action is absolute, not positional), and
`--priority N|clear` in the CLI.

### Addressing an item by its number

The priority number doubles as a short, speakable item reference for agents:
every item-addressing MCP tool except `inbox_update` (whose `priority`
param already sets the rank) accepts `workspace_id` + `priority` in place
of `item_id` — "claim item #2 in github.com/org/repo" is
`inbox_claim {workspace_id, priority: 2}`. The number names the
open/in-progress item currently holding it (frozen converted/done/discarded
items keep stale numbers and are never matched), `item_id` wins when both
are passed, and a stale number returns not-found with a pointer to
`inbox_list` — numbers shift on every reorder, so re-list after ranking
changes. Unprioritized items have no number; address those by id, or pin
them first.

## Unfiled items

Rough ideas legitimately precede the "where does this belong" decision. A
create may omit `workspace_id` (root key only): the item is **unfiled** —
visible only to the root key (in the "All workspaces" view, marked
`unfiled`), never merged into any workspace's list, and invisible to scoped
keys. File it later from the dashboard ("file into…"), the CLI
(`skopos inbox file --id X --workspace Y`), or PATCH `workspace_id`.
Filing/re-filing works while the item is open/in_progress.

## Scoping

Workspace-only, strict like plans (with the unfiled exception above): writes
require `workspace_id` for scoped principals; by-id operations on foreign
items return uniform 404s;
explicit-workspace reads out of scope return 403; unscoped reads for scoped
keys return exactly the key's workspace slice. There is no branch or session
scope — an inbox item is pre-work; the branch belongs to the plan it
becomes.

## Retention

`discarded` and `done` items are deleted by the cleanup worker
`cleanup.items_days` (400 by default) after they closed, with the plan they
link to; `open`, `in_progress`, and `converted` items are never
auto-deleted. A signed-off item whose pull request has no outcome yet is
kept until its outcome can no longer be looked up (37 days).
