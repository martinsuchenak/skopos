package codeindex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/martinsuchenak/skopos/internal/auth"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/martinsuchenak/skopos/internal/codeindex/parse"
)

func marshalJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// ErrInvalidInput marks client mistakes (mirrors the domain packages).
var ErrInvalidInput = fmt.Errorf("invalid code index input")

// Service adds branch-fallback and graph semantics on top of Store.
type Service struct {
	store   *Store
	vectors VectorStore
	// embedGate: whether a workspace may use the embeddings endpoint at
	// all (embed.go); nil = every workspace may.
	embedGate EmbeddingsGate
	// embedPerPass is how many symbols one embedding pass takes (0 = 1024).
	embedPerPass int
}

func NewService(store *Store) *Service {
	return &Service{store: store, vectors: NewSQLiteVectorStore(store)}
}

// SetVectorStore swaps the vector backend (default: SQLite brute force;
// QdrantVectorStore for monorepo scale). Must be called before any
// embedding/search activity.
func (s *Service) SetVectorStore(vs VectorStore) {
	if vs != nil {
		s.vectors = vs
	}
}

// VectorStoreName reports the active vector backend (for status/logging).
func (s *Service) VectorStoreName() string { return s.vectors.Name() }

func (s *Service) Store() *Store { return s.store }

// resolveBranch applies fallback: an unindexed branch answers from the
// default branch, labeled as a fallback.
func (s *Service) resolveBranch(workspace, branch string) (resolved, label string, fallback bool, err error) {
	if branch == "" {
		branch = s.store.DefaultBranch(workspace)
	}
	indexed, err := s.store.BranchIndexed(workspace, branch)
	if err != nil {
		return "", "", false, err
	}
	if indexed {
		return branch, branch, false, nil
	}
	def := s.store.DefaultBranch(workspace)
	return def, fmt.Sprintf("%s (branch %q not indexed — showing %s)", def, branch, def), true, nil
}

// SearchResults carries hits plus which index state answered.
type SearchResults struct {
	Branch   string      `json:"branch"`
	Fallback bool        `json:"fallback,omitempty"`
	Note     string      `json:"note,omitempty"`
	Semantic bool        `json:"semantic,omitempty"`
	Hits     []SymbolHit `json:"hits"`
}

func (s *Service) Search(ctx context.Context, workspace, branch, query, pathPrefix string, limit int) (*SearchResults, error) {
	if err := auth.RequireWorkspace(ctx, workspace); err != nil {
		return nil, err
	}
	const maxQueryBytes = 256
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("%w: query is required", ErrInvalidInput)
	}
	if len(query) > maxQueryBytes {
		return nil, fmt.Errorf("%w: query too long (max %d bytes)", ErrInvalidInput, maxQueryBytes)
	}
	resolved, label, fallback, err := s.resolveBranch(workspace, branch)
	if err != nil {
		return nil, err
	}
	hits, err := s.store.Search(ctx, workspace, resolved, query, pathPrefix, limit)
	if err != nil {
		return nil, err
	}
	out := &SearchResults{Branch: label, Fallback: fallback, Hits: hits}
	if fallback {
		out.Note = label
	}
	return out, nil
}

func (s *Service) Symbol(ctx context.Context, workspace, branch, name string) (*SearchResults, error) {
	if err := auth.RequireWorkspace(ctx, workspace); err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	resolved, label, fallback, err := s.resolveBranch(workspace, branch)
	if err != nil {
		return nil, err
	}
	hits, err := s.store.Symbol(workspace, resolved, name, 0)
	if err != nil {
		return nil, err
	}
	out := &SearchResults{Branch: label, Fallback: fallback, Hits: hits}
	if fallback {
		out.Note = label
	}
	return out, nil
}

func (s *Service) Outline(ctx context.Context, workspace, branch, path string) (*SearchResults, error) {
	if err := auth.RequireWorkspace(ctx, workspace); err != nil {
		return nil, err
	}
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%w: path is required", ErrInvalidInput)
	}
	resolved, label, fallback, err := s.resolveBranch(workspace, branch)
	if err != nil {
		return nil, err
	}
	hits, err := s.store.Outline(workspace, resolved, strings.TrimPrefix(path, "/"))
	if err != nil {
		return nil, err
	}
	return &SearchResults{Branch: label, Fallback: fallback, Hits: hits}, nil
}

// GraphResults carries edges plus index-state labeling.
type GraphResults struct {
	Branch   string    `json:"branch"`
	Fallback bool      `json:"fallback,omitempty"`
	Note     string    `json:"note,omitempty"`
	Edges    []EdgeHit `json:"edges"`
}

func (s *Service) Callers(ctx context.Context, workspace, branch, name, pathPrefix string, limit int) (*GraphResults, error) {
	return s.CallersOfKinds(ctx, workspace, branch, name, pathPrefix, limit, nil)
}

// CallersOfKinds restricts caller edges to the given kinds; ["call"] is
// true call sites (type references and definitions excluded — inclusive
// edges made compliant agents wrong in measured benchmarks).
func (s *Service) CallersOfKinds(ctx context.Context, workspace, branch, name, pathPrefix string, limit int, kinds []string) (*GraphResults, error) {
	if err := auth.RequireWorkspace(ctx, workspace); err != nil {
		return nil, err
	}
	resolved, label, fallback, err := s.resolveBranch(workspace, branch)
	if err != nil {
		return nil, err
	}
	edges, err := s.store.CallersOfKinds(ctx, workspace, resolved, name, pathPrefix, limit, kinds)
	if err != nil {
		return nil, err
	}
	out := &GraphResults{Branch: label, Fallback: fallback, Edges: edges}
	if fallback {
		out.Note = label
	}
	return out, nil
}

func (s *Service) Callees(ctx context.Context, workspace, branch, name, pathPrefix string, limit int) (*GraphResults, error) {
	if err := auth.RequireWorkspace(ctx, workspace); err != nil {
		return nil, err
	}
	resolved, label, fallback, err := s.resolveBranch(workspace, branch)
	if err != nil {
		return nil, err
	}
	edges, err := s.store.Callees(ctx, workspace, resolved, name, pathPrefix, limit)
	if err != nil {
		return nil, err
	}
	out := &GraphResults{Branch: label, Fallback: fallback, Edges: edges}
	if fallback {
		out.Note = label
	}
	return out, nil
}

// Impact returns the transitive set of symbols that (transitively) call the
// given name — everything potentially affected by changing it. BFS over the
// caller edges, bounded by maxDepth.
func (s *Service) Impact(ctx context.Context, workspace, branch, name string, maxDepth int) (*ImpactResults, error) {
	if err := auth.RequireWorkspace(ctx, workspace); err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	if maxDepth <= 0 || maxDepth > 10 {
		maxDepth = 3
	}
	resolved, label, fallback, err := s.resolveBranch(workspace, branch)
	if err != nil {
		return nil, err
	}

	// Roots: the exact name plus, when the input is a bare method name, every
	// qualified match (Class::name) — each is an independent traversal node.
	db, err := s.store.DB(workspace)
	if err != nil {
		return nil, err
	}
	rootRows, err := db.Query(`
		SELECT DISTINCT COALESCE(NULLIF(qual_name, ''), name)
		FROM symbols
		WHERE name = ? COLLATE NOCASE OR qual_name = ? COLLATE NOCASE`, name, name)
	if err != nil {
		return nil, err
	}
	var roots []string
	for rootRows.Next() {
		var r string
		if err := rootRows.Scan(&r); err != nil {
			_ = rootRows.Close()
			return nil, err
		}
		roots = append(roots, r)
	}
	_ = rootRows.Close()
	// The input name itself is always a root: a symbol row carries both name
	// and qual_name, so the query above yields only the qualified form and a
	// bare-name root (whose edges store the bare callee) would be lost.
	found := false
	for _, r := range roots {
		if strings.EqualFold(r, name) {
			found = true
			break
		}
	}
	if !found {
		roots = append(roots, name)
	}

	visited := map[string]int{}
	var frontier []string
	for _, r := range roots {
		visited[r] = 0
		frontier = append(frontier, r)
	}
	var affected []ImpactNode
	for depth := 1; depth <= maxDepth && len(frontier) > 0; depth++ {
		var next []string
		for _, cur := range frontier {
			edges, err := s.store.exactCallers(db, resolved, cur, 200)
			if err != nil {
				return nil, err
			}
			for _, e := range edges {
				caller := e.Caller
				if caller == "" || caller == cur {
					continue // file-scope call or self-loop
				}
				if _, seen := visited[caller]; !seen {
					visited[caller] = depth
					affected = append(affected, ImpactNode{Name: caller, Depth: depth})
					next = append(next, caller)
				}
			}
		}
		frontier = next
	}
	// Overrides: changing Base::method also changes every subclass's
	// override of it — direct subclasses with a same-named method.
	for _, root := range roots {
		if i := strings.Index(root, "::"); i > 0 {
			cls, method := root[:i], root[i+2:]
			for _, sub := range s.directSubclasses(workspace, resolved, cls) {
				ov := sub + "::" + method
				if _, seen := visited[ov]; !seen && s.symbolExists(workspace, resolved, ov) {
					visited[ov] = 0
					affected = append(affected, ImpactNode{Name: ov, Depth: 1, Relation: "override"})
				}
			}
		}
	}

	// Attach each affected symbol's definition location (path:line).
	if len(affected) > 0 {
		names := make([]string, len(affected))
		for i, a := range affected {
			names[i] = a.Name
		}
		locs, err := s.definitionLocations(workspace, resolved, names)
		if err == nil {
			for i := range affected {
				if loc, ok := locs[affected[i].Name]; ok {
					affected[i].Path, affected[i].Line = loc.path, loc.line
					affected[i].Modifiers = unmarshalStrings(loc.mods)
				}
			}
		}
	}
	sort.Slice(affected, func(i, j int) bool {
		if affected[i].Depth != affected[j].Depth {
			return affected[i].Depth < affected[j].Depth
		}
		return affected[i].Name < affected[j].Name
	})
	return &ImpactResults{
		Branch: label, Fallback: fallback, Root: name,
		Affected: affected,
	}, nil
}

// directSubclasses lists types whose extends/implements edge targets cls.
func (s *Service) directSubclasses(workspace, branch, cls string) []string {
	db, err := s.store.DB(workspace)
	if err != nil {
		return nil
	}
	rows, err := db.Query(`
		SELECT DISTINCT e.caller FROM edges e
		JOIN branch_files bf ON bf.hash = e.hash AND bf.branch = ?
		WHERE e.callee = ? AND e.kind IN ('extends','implements')`, branch, cls)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err == nil && c != "" {
			out = append(out, c)
		}
	}
	return out
}

// symbolExists reports a qualified symbol on the branch.
func (s *Service) symbolExists(workspace, branch, qual string) bool {
	db, err := s.store.DB(workspace)
	if err != nil {
		return false
	}
	var one int
	err = db.QueryRow(`
		SELECT 1 FROM symbols s
		JOIN branch_files bf ON bf.hash = s.hash AND bf.branch = ?
		WHERE s.qual_name = ? LIMIT 1`, branch, qual).Scan(&one)
	return err == nil
}

type defLoc struct {
	path string
	mods string
	line int
}

// definitionLocations batch-resolves name -> first definition (path, line)
// on a branch; names without a match are absent from the result.
func (s *Service) definitionLocations(workspace, branch string, names []string) (map[string]defLoc, error) {
	db, err := s.store.DB(workspace)
	if err != nil {
		return nil, err
	}
	out := map[string]defLoc{}
	const chunk = 100
	for start := 0; start < len(names); start += chunk {
		end := start + chunk
		if end > len(names) {
			end = len(names)
		}
		qmarks := strings.Repeat("?,", end-start)
		qmarks = strings.TrimSuffix(qmarks, ",")
		// Names appear in both IN lists; build the argument slice explicitly —
		// append(args, args[1:]...) would alias and corrupt the slice.
		queryArgs := make([]any, 0, 2*(end-start)+1)
		queryArgs = append(queryArgs, branch)
		for _, n := range names[start:end] {
			queryArgs = append(queryArgs, n)
		}
		for _, n := range names[start:end] {
			queryArgs = append(queryArgs, n)
		}
		rows, err := db.Query(`
			SELECT COALESCE(NULLIF(s.qual_name,''), s.name), bf.path, s.line, s.modifiers
			FROM symbols s
			JOIN branch_files bf ON bf.hash = s.hash AND bf.branch = ?
			WHERE s.name IN (`+qmarks+`) OR s.qual_name IN (`+qmarks+`)
			GROUP BY 1`, queryArgs...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var n, p string
			var l int
			var m string
			if err := rows.Scan(&n, &p, &l, &m); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if _, seen := out[n]; !seen {
				out[n] = defLoc{path: p, line: l, mods: m}
			}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ImpactNode is one transitively-affected symbol, with where it is defined.
type ImpactNode struct {
	Name      string   `json:"name"`
	Depth     int      `json:"depth"`
	Path      string   `json:"path,omitempty"`
	Line      int      `json:"line,omitempty"`
	Modifiers []string `json:"modifiers,omitempty"`
	Relation  string   `json:"relation,omitempty"` // "override": subclass method overriding a root
}

// ImpactResults is the transitive-caller set for a symbol.
type ImpactResults struct {
	Branch   string       `json:"branch"`
	Fallback bool         `json:"fallback,omitempty"`
	Root     string       `json:"root"`
	Affected []ImpactNode `json:"affected"`
}

// Dependencies lists per-file import edges on a branch (module graph).
func (s *Service) Dependencies(ctx context.Context, workspace, branch, pathPrefix string) ([]FileDeps, error) {
	if err := auth.RequireWorkspace(ctx, workspace); err != nil {
		return nil, err
	}
	resolved, _, _, err := s.resolveBranch(workspace, branch)
	if err != nil {
		return nil, err
	}
	return s.store.Dependencies(ctx, workspace, resolved, pathPrefix)
}

// GC removes index content no branch references; reclaimed symbol ids are
// returned so their vectors can be dropped too (DeleteVectors).
func (s *Service) GC(ctx context.Context, workspace string) ([]int64, error) {
	return s.store.GC(ctx, workspace)
}

// DeleteVectors removes vectors for the given symbol IDs (companion to GC).
func (s *Service) DeleteVectors(ctx context.Context, workspace string, ids []int64) error {
	if err := auth.RequireWorkspace(ctx, workspace); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	return s.vectors.Delete(ctx, workspace, ids)
}

// Status lists indexed branches, enriched with embedding coverage when a
// vector store is configured (coverage is workspace-wide; rows repeat it).
func (s *Service) Status(ctx context.Context, workspace string) ([]BranchStatus, error) {
	if err := auth.RequireWorkspace(ctx, workspace); err != nil {
		return nil, err
	}
	out, err := s.store.Status(workspace)
	if err != nil || len(out) == 0 {
		return out, err
	}
	embedded, hasVectors, err := s.vectors.Count(ctx, workspace)
	if err == nil && hasVectors {
		embeddable := s.store.EmbeddableCount(ctx, workspace)
		lastErr, _ := s.store.GetMeta(workspace, "embedding_error")
		for i := range out {
			out[i].Embeddable = embeddable
			out[i].Embedded = int(embedded)
			out[i].EmbeddingError = lastErr
		}
	}
	return out, nil
}

// DropBranch removes a branch's index state.
func (s *Service) DropBranch(ctx context.Context, workspace, branch string) error {
	if err := auth.RequireWorkspace(ctx, workspace); err != nil {
		return err
	}
	if branch == "" {
		return fmt.Errorf("%w: branch is required", ErrInvalidInput)
	}
	return s.store.DropBranch(workspace, branch)
}

// DropWorkspace tears down a workspace's entire index: vectors (any
// backend, including external stores) and the index database itself.
func (s *Service) DropWorkspace(ctx context.Context, workspace string) error {
	if err := auth.RequireWorkspace(ctx, workspace); err != nil {
		return err
	}
	if strings.TrimSpace(workspace) == "" {
		return fmt.Errorf("%w: workspace is required", ErrInvalidInput)
	}
	if err := s.vectors.DropWorkspace(ctx, workspace); err != nil {
		return err
	}
	return s.store.DeleteWorkspace(workspace)
}

// ---- ingest (shared by CLI and REST push) ----

// Build parses every supported file under root, returning the file results
// and the git HEAD sha of that checkout ("" when git is unavailable).
func Build(ctx context.Context, ex *parse.Extractor, root, branch string) ([]*parse.FileResult, string, error) {
	return BuildWithProgress(ctx, ex, root, branch, nil)
}

// BuildWithProgress is Build with a progress callback: report is invoked
// after each file parses, carrying files done / total found.
func BuildWithProgress(ctx context.Context, ex *parse.Extractor, root, branch string, report func(done, total int)) ([]*parse.FileResult, string, error) {
	return BuildWithCache(ctx, ex, root, branch, report, nil)
}

// BuildWithCache adds a parse cache: files whose (mtime, size, extractor)
// are unchanged reuse the stored blob for their content hash instead of
// re-parsing. Hits must materialize the full stored payload — a stub would
// upload/commit an empty entry whenever the receiving store lacks the blob
// (fresh server, dropped workspace, second server).
func BuildWithCache(ctx context.Context, ex *parse.Extractor, root, branch string, report func(done, total int), cacher BuildCacher) ([]*parse.FileResult, string, error) {
	files, err := parse.Walk(root)
	if err != nil {
		return nil, "", err
	}
	if report != nil {
		report(0, len(files))
	}
	out := make([]*parse.FileResult, 0, len(files))
	for _, f := range files {
		// A worker indexing while idle stops as soon as a run arrives; the
		// files parsed so far stay in the cache.
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		var res *parse.FileResult
		if cacher != nil {
			if info, serr := os.Stat(f); serr == nil {
				if hash, ok := cacher.CacheLookup(ctx, f, info.ModTime().UnixNano(), info.Size()); ok {
					if full, has := cacher.CacheBlob(hash); has {
						full.Path = f
						res = full
					}
				}
			}
		}
		if res == nil {
			var perr error
			res, perr = ex.ParseFile(f)
			if perr != nil {
				continue // unreadable file: skip, keep going
			}
			if cacher != nil {
				if info, serr := os.Stat(f); serr == nil {
					_ = cacher.CachePut(ctx, f, info.ModTime().UnixNano(), info.Size(), res.Hash)
					// Keep the payload retrievable so future cache hits can
					// materialize (AddBlob is insert-if-absent).
					if st, isStore := cacher.(*Store); isStore {
						_ = st.AddBlob(st.cacheWorkspace, res)
					}
				}
			}
		}
		// Store paths relative to the indexed root so the index is portable.
		if rel, rerr := filepath.Rel(root, res.Path); rerr == nil {
			res.Path = rel
		}
		out = append(out, res)
		if report != nil {
			report(len(out), len(files))
		}
	}
	head := gitHead(root)
	return out, head, nil
}

// CommitLocal materializes results into a workspace's index DB directly
// (used for local builds; the remote path negotiates via Manifest/AddBlob).
// gitDefaultBranch resolves the repo's actual default branch from
// origin/HEAD (returns "" when undeterminable).
func gitDefaultBranch(root string) string {
	out, err := exec.Command("git", "-C", root, "symbolic-ref", "--short", "refs/remotes/origin/HEAD").Output()
	if err != nil {
		return ""
	}
	// "origin/trunk" -> "trunk"
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "origin/")
}

func CommitLocal(store *Store, workspace, branch, source string, results []*parse.FileResult, head string) error {
	entries := make([]FileEntry, 0, len(results))
	for _, res := range results {
		if err := store.AddBlob(workspace, res); err != nil {
			return err
		}
		entries = append(entries, FileEntry{Path: strings.TrimPrefix(res.Path, "/"), Hash: res.Hash})
	}
	// Record the repo's real trunk (origin/HEAD) so diff-base resolution
	// never guesses on non-main/master trunks (trunk, develop, ...).
	if def := gitDefaultBranch("."); def != "" {
		if err := store.SetMeta(workspace, "default_branch", def); err != nil {
			return err
		}
	}
	return store.Commit(workspace, branch, head, source, entries)
}

func gitHead(root string) string {
	out, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(bytes.TrimSpace(out)))
}
