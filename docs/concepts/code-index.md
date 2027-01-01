# Code Index

skopos maintains a **central, queryable symbol index** of your repositories:
definitions, files, and heuristic call/reference edges, stored per workspace
and per branch. Agents query it through MCP tools, the REST API, or the CLI —
instead of grepping raw files.

## Getting started

`skopos setup` configures everything interactively (local vs remote). The
step-by-step guides live in [docs/guides/local.md](../guides/local.md) and
[docs/guides/remote.md](../guides/remote.md). The examples below assume a
running skopos server (`skopos serve`); add `--server-url` / `--api-key` for
a remote one (or set `SKOPOS_SERVER_URL` / `SKOPOS_API_KEY`).

### 1. Push a repo's index (from any checkout)

```sh
cd ~/code/myproject
skopos index push
# -> pushed 1995 files (1995 uploaded) for github.com/me/myproject@main
# workspace defaults to the git remote, branch to the current branch
```

Repeat pushes upload only what changed:

```sh
skopos index push          # -> pushed 1995 files (0 uploaded)
```

### 2. Query it

```sh
skopos search loadconfig            # symbol search, camelCase-aware
# LoadConfig    func    app/auth.go:42

skopos symbol Handler               # exact-name definitions
skopos outline app/auth.go          # a file's definitions in order
skopos who-calls Handler            # call sites
skopos call-tree main --depth 4     # what main calls, recursively
skopos call-tree main --mermaid     # same, as a Mermaid diagram
skopos impact Handler               # what breaks if Handler changes
```

### 3. Branches

Each branch has its own index state. From a feature branch:

```sh
git checkout -b feat/search
skopos index push                   # only feat/search files upload
skopos branch-diff feat/search      # symbol deltas vs the default branch
skopos index drop --branch feat/search   # clean up when merged
```

Queries on an unindexed branch fall back to the default branch and say so.

### 4. Server-side indexing (no local checkout needed)

Register the workspace with a git URL, then let the server index itself:

```sh
curl -X POST $SKOPOS/api/workspaces   -H 'Authorization: Bearer $SKOPOS_API_KEY'   -d '{"id":"github.com/me/myproject","git_url":"git@github.com:me/myproject.git"}'

skopos index refresh --workspace github.com/me/myproject --wait
skopos index status --workspace github.com/me/myproject
# main   1995 files   6971 symbols  2026-09-09T07:11:59Z  (server-build)
```

### 4b. Idle workers (pipeline repos)

For a repo the agent pipeline works on, turn on **Keep the code index
fresh** in the workspace's pipeline settings. Idle workers then index the
default branch whenever origin moves, and each implemented item branch, with
their own clones and credentials. See
[the worker reference](../deployment/worker.md#code-indexing-while-idle).

### 5. Semantic search (optional)

Enable an OpenAI-compatible embeddings endpoint (local Ollama keeps
everything on-host) and push again — vectors build in the background.
The endpoint receives each symbol's name, signature, doc summary and
attributes, and every semantic query; a workspace's
[runner policy](runner-policy.md#embeddings) decides whether it may be
embedded there at all:

```sh
skopos serve --embeddings-url http://localhost:11434/v1              --embeddings-model nomic-embed-text
skopos index push

curl "$SKOPOS/api/codeindex/github.com%2Fme%2Fmyproject/search?q=send+a+test+email&semantic=true"
```

Keyword search misses that query entirely; semantic returns
`it_sends_a_test_email`, `sendEmailVerificationNotification`, …
For monorepo scale switch the vector backend:
`--vector-store qdrant --qdrant-url https://qdrant.example.com`.

### 6. Agents (MCP)

The same queries are MCP tools — agents connected through `skopos install`
already have them: `code_search`, `code_symbol`, `code_outline`,
`code_callers`, `code_callees`, `code_impact`, `code_call_tree`,
`code_dead`, `code_cycles`, `code_branch_diff`, `code_index_status`.

### 7. Portability and cleanup

```sh
skopos index export --workspace github.com/me/myproject --out bundle.ndjson
skopos index import bundle.ndjson --workspace github.com/me/myproject
skopos index drop-workspace --workspace github.com/me/myproject
```

## Model

- **Workspace-scoped**: each workspace has its own index database (under
  `--index-dir`, by default next to the database), separate from `skopos.db`.
- **Branch-aware**: every branch has its own index state. Queries accept a
  `branch`; an unindexed branch falls back to the workspace's default branch,
  **labeled as a fallback** in the response — never silently wrong.
- **Content-addressed**: symbols and edges are keyed by file content hash.
  Identical files are shared across branches; incremental pushes upload only
  genuinely changed files (manifest negotiation).
- **Freshness is visible**: every branch records the git HEAD it was built
  from, a timestamp, and the source (`push:<host>` or `server-build`).

## Getting an index in

**Local push** (primary): from any checkout, one machine pushes the branch:

```sh
skopos index push --server-url https://skopos.internal --workspace github.com/org/repo
# workspace defaults to the git remote, branch to the current git branch
```

**Server-side** (opt-in): register the workspace with a `git_url` and ask the
server to clone/pull and index itself:

```sh
curl -X POST $SKOPOS/api/workspaces -d '{"id":"github.com/org/repo","git_url":"git@github.com:org/repo.git"}'
skopos index refresh --workspace github.com/org/repo --server-url ... --wait
```

**Local only**: `skopos index build <path>` writes to a local index directory;
the query commands (`skopos search` etc.) work against it without a server.

**Portability**: `skopos index export -o bundle.ndjson [--branch]` and
`skopos index import bundle.ndjson`.

## Querying

CLI (add `--server-url` for remote, or omit for the local index dir):

```sh
skopos search loadconfig     # FTS over symbols; camelCase is split-tokenized
skopos symbol Handler        # exact-name definitions with file:line + doc
skopos outline pkg/util.go   # a file's definitions with one-line summaries
skopos who-calls Handler     # call sites
skopos call-tree main        # recursive callees (--mermaid for a diagram)
skopos impact Handler        # transitive "what breaks if I change this"
skopos dead-code             # unreferenced symbols (heuristic — verify)
skopos cycles                # cycles in the call graph
skopos branch-diff feat/x    # symbols changed vs the default branch
```

### Scoping to a part of the repo

Search, who-calls, callees, and dead-code accept a path prefix — the
monorepo answer for "only this area":

```sh
skopos search handler --path app/Services     # handlers under one namespace
skopos dead-code --path app/Console           # dead candidates in one tree
skopos who-calls validate --path app/Models   # call sites from Models only
```

The same filter exists as `path` on the REST endpoints and the
`code_search` / `code_callers` / `code_callees` / `code_dead` MCP tools.

### Searching by declaration properties

Visibility, modifiers, and attributes are indexed text — search them like
any other term:

```sh
skopos search "private cache"        # private helpers with cache in the name
skopos search abstract               # every abstract definition
skopos search "monica:localize"      # the command behind an attribute
```

`impact` answers blast-radius questions with visibility attached, so
"private" vs "public" callers are distinguishable at a glance. `who-calls`
and `impact` include **instantiation** sites (`new CacheService()`, PHP/
TypeScript/C#/Java) and **type relationships** — subclasses (`extends`),
interface implementations, trait use (PHP), and Go struct embedding all
appear as call sites, each labeled with its kind (`[new]`, `[extends]`,
`[implements]`, `[uses]`, `[embeds]`). Python class bases count as
extends. Changing a base class therefore impacts its whole hierarchy —
including method **overrides**, which `impact` lists with an
`override` relation on the affected node.

Type **annotations** count too: parameter, return, and property types,
`instanceof` checks, and `catch` clauses all record `references` edges
(PHP, TypeScript, Java, Go), so constructor-injection sites surface in
`who-calls`. Fields, properties, constants, and enum cases are symbols
(searchable, with visibility), and `skopos deps` (CLI, REST
`/dependencies`, MCP `code_dependencies`) lists each file's imports —
the module-level dependency graph, scoping with `--path` like every
other query. Ruby (`include`/superclass) and Rust (`impl Trait for
Type`) hierarchies are recorded as well.

MCP tools: `code_search`, `code_symbol`, `code_outline`, `code_callers`,
`code_callees`, `code_impact`, `code_call_tree`, `code_dead`, `code_cycles`,
`code_branch_diff`, `code_index_status` — all take `workspace_id` and an
optional `branch`.

REST: everything under `/api/codeindex/{workspace}/…` (see `openapi.yaml`),
behind the API key when one is configured.

## Analysis notes

Symbols nested in a type use **qualified names** (`Class::method`) in graph
results, so same-named methods of different classes are distinct nodes; a
bare name in a query (`who-calls validate`) matches every class's method and
each result says which class it belongs to. Graph results always include the
`file:line` of the call site, and `impact` entries carry the definition
location of each affected symbol.

Call edges are **name-based**: the indexer records which names each
definition references, without resolving types. Calls through `$this`/`self`/
`static` are qualified with the enclosing class; calls on other objects keep
the bare method name (the receiver's type is not knowable syntactically), and
calls through interfaces, dynamic dispatch, callbacks, and reflection are
invisible to the graph. The tools are accurate about what they can see and
honest about the rest — treat `dead-code` and `cycles` as leads to verify,
not verdicts.

## Documentation in the index

Doc comments are indexed alongside the code they describe — PHPDoc,
JSDoc/TSDoc, Godoc, Python docstrings, Javadoc, C# XML docs. The summary
and tags the declaration cannot express (`@throws`, `@deprecated`, `@see`)
are kept; tags that restate the signature (`@param`, `@return`) are
dropped, because **the declaration always wins** — signatures, types, and
parameters come from the code, never from docs, and doc tags are routinely
stale.

Declaration modifiers (public/private/protected, static, abstract, final,
async, …) and attributes (PHP 8 `#[…]`, Python decorators, Java annotations,
C# attributes) are indexed too — they are part of the declaration, so they
can never be stale. They are searchable (see
[Searching by declaration properties](#searching-by-declaration-properties)),
and embeddings include attribute text so natural-language queries find
routed handlers.

Docs surface in three places:

- `skopos symbol X` / `code_symbol` — the full doc block under the definition.
- `skopos outline <file>` — a one-line summary per definition.
- Search — full-text and semantic matching both cover doc text, so
  "sends the password reset email" finds `queueResetNotification()` even
  though no identifier says so.

Semantic results label each hit with `matched_by` (`fts`, `vector`, or
`both`) so agents can judge confidence, and `skopos index status` reports
embedding coverage (`embedded` / `embeddable` plus the last pass error)
whenever embeddings are configured. Changing the embedding model (or an
upgrade that changes the embed text) is detected automatically: stored
vectors are dropped and rebuilt on the next pass.

Re-index after upgrading (`skopos index build` / `push`) to pick up docs
for previously indexed files; the extractor version bump handles cache
invalidation automatically.

## Housekeeping on the server

The server garbage-collects each workspace's index daily (and at startup):
blobs, symbols, and vectors no branch references — left behind by
extractor-version bumps and dropped branches — are reclaimed. The local
parse cache on pushing machines is pruned manually:

```sh
skopos index cache-clean            # drop payloads no cache entry references
skopos index cache-clean --all      # wipe the cache; next push re-parses
```

## Semantic search (optional, off by default)

Configure any OpenAI-compatible embeddings endpoint — including a local
Ollama, which keeps everything on your machine:

```toml
[codeindex.embeddings]
url = "http://localhost:11434/v1"
model = "nomic-embed-text"
# api_key = ""   # not needed for local servers
```

Embeddings are computed in the background after each push. `code_search` and
`/search?semantic=true` then fuse full-text and vector results with Reciprocal
Rank Fusion.

When the embeddings endpoint or the vector store fails, the server tries again
after 10 seconds, then 1, 5 and 15 minutes, then every hour, and continues
where it stopped. A push starts the next try at once. `skopos index status`
shows the last error until a pass gets through. A server restart ends the
retries: the next push of the workspace continues.

Vector storage is pluggable (`VectorStore` interface):

- **`sqlite` (default)** — brute-force cosine over BLOBs in the per-workspace
  index DB. Measured: ~120ms at 68k symbols; comfortable to ~300k per
  workspace. Zero moving parts.
- **`qdrant`** — external vector database over its REST API (works behind any
  HTTP proxy; no gRPC). One collection per workspace (`skopos-<slug>`),
  recreated automatically if the embedding model's dimensions change.
  For monorepo scale (millions of LOC):

```toml
[codeindex.embeddings]
url = "https://llm-router.example.com/v1"
model = "text-embedding-nomic-embed-text-v1.5"
vector_store = "qdrant"
qdrant_url = "https://qdrant.example.com"
# qdrant_api_key = ""
```

`skopos index drop-workspace` tears a workspace's index down completely —
the index DB and vectors in any backend, including the external collection.

## Languages

All 206 tree-sitter grammars are embedded (the binary grows by ~25MB).
Language detection is extension-based (linguist-style); mixed-language files
are handled per language (embedded scripts in Vue/Svelte/HTML templates,
Blade/PHP templates). Dependency and build-output directories (`vendor/`,
`node_modules/`, `dist/`, `bin/`, …) and files over 1 MiB are skipped;
unparseable or pathological files are indexed via error recovery under a 2s
per-file budget.

## What gets indexed

- `vendor/`, `node_modules/`, build/cache directories (see
  `DefaultExcludes` in parse.go) are always skipped, as are files >1 MiB.
- In git checkouts, **`.gitignore` rules apply**: built assets, caches, and
  dependencies under non-vendor names are excluded automatically. Set
  `SKOPOS_NO_GITIGNORE=1` to index everything.
