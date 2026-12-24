package codeindex

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/martinsuchenak/skopos/internal/auth"
	"math"
	"math/rand"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/martinsuchenak/skopos/internal/codeindex/parse"
)

// Embedder produces vectors for symbol descriptions. Any OpenAI-compatible
// /v1/embeddings endpoint works — including local Ollama / LM Studio, which
// keeps embeddings fully local without CGO.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	Model() string
}

// OpenAIEmbedder talks to an OpenAI-compatible embeddings endpoint.
type OpenAIEmbedder struct {
	BaseURL   string // e.g. http://localhost:11434/v1 or https://api.openai.com/v1
	ModelName string
	APIKey    string // optional (local servers need none)
}

func (e *OpenAIEmbedder) Model() string { return e.ModelName }

func (e *OpenAIEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	body, _ := json.Marshal(map[string]any{"model": e.ModelName, "input": texts})
	url := strings.TrimRight(e.BaseURL, "/") + "/embeddings"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.APIKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("embedding request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("embedding endpoint returned %s", resp.Status)
	}
	var out struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decoding embeddings: %w", err)
	}
	if len(out.Data) != len(texts) {
		return nil, fmt.Errorf("embedding endpoint returned %d of %d vectors", len(out.Data), len(texts))
	}
	vecs := make([][]float32, len(texts))
	for _, d := range out.Data {
		if d.Index < 0 || d.Index >= len(vecs) {
			return nil, fmt.Errorf("embedding endpoint returned out-of-range index %d", d.Index)
		}
		vecs[d.Index] = normalize(d.Embedding)
	}
	return vecs, nil
}

func normalize(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return v
	}
	inv := float32(1 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
	return v
}

// ---- vector storage (brute-force SQLite BLOBs) ----

// embeddableKinds are the symbol kinds worth embedding (definitions, not
// every type alias).
var embeddableKinds = map[string]bool{
	"func": true, "method": true, "class": true, "interface": true,
	"struct": true, "enum": true, "trait": true,
	"property": true, "field": true, "const": true, "case": true,
}

func vecToBlob(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(x))
	}
	return b
}

func blobToVec(b []byte) []float32 {
	v := make([]float32, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return v
}

// EmbedPending embeds symbols of a workspace that lack vectors. Each pass
// walks all candidate symbol ids in cursor pages (checking the vector store
// for gaps) and embeds up to embedBatchPerPass of them; the embedding
// manager loops until a pass makes no progress. This stays correct for any
// vector backend (SQLite or external) and any corpus size.
// embedPolicyVersion bumps when the embed INPUT text construction changes;
// stored vectors predate/mismatch the model+policy and must be rebuilt.
const embedPolicyVersion = 1

func embeddingVersionFor(embedder Embedder) string {
	return embedder.Model() + "/policy" + fmt.Sprint(embedPolicyVersion)
}

// ensureEmbeddingVersion drops stored vectors when the model or embed-text
// policy changed since they were built, so the pass rebuilds from scratch.
func (s *Service) ensureEmbeddingVersion(workspace string, embedder Embedder) error {
	current := embeddingVersionFor(embedder)
	db, err := s.store.DB(workspace)
	if err != nil {
		return err
	}
	var stored string
	err = db.QueryRow(`SELECT value FROM meta WHERE key = 'embedding_version'`).Scan(&stored)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		// Not read is not changed: the vectors stay.
		return fmt.Errorf("reading the embedding version: %w", err)
	}
	if stored == current {
		return nil
	}
	if n, exists, err := s.vectors.Count(context.Background(), workspace); err == nil && exists && n > 0 {
		if err := s.vectors.DropWorkspace(context.Background(), workspace); err != nil {
			return err
		}
	}
	// Stamp immediately, not on success: a multi-pass drain re-enters this
	// check between passes and must not drop the vectors pass one just wrote.
	return s.store.SetMeta(workspace, "embedding_version", current)
}

// RecordEmbeddingSuccess stamps the version and clears any pass error.
func (s *Service) RecordEmbeddingSuccess(workspace string, embedder Embedder) {
	_ = s.store.SetMeta(workspace, "embedding_version", embeddingVersionFor(embedder))
	_ = s.store.SetMeta(workspace, "embedding_run_at", time.Now().UTC().Format(time.RFC3339))
	_ = s.store.SetMeta(workspace, "embedding_error", "")
}

// RecordEmbeddingError surfaces a failed pass in index status.
func (s *Service) RecordEmbeddingError(workspace string, err error) {
	_ = s.store.SetMeta(workspace, "embedding_error", err.Error())
	_ = s.store.SetMeta(workspace, "embedding_run_at", time.Now().UTC().Format(time.RFC3339))
}

// EmbeddingsGate says whether a workspace may use the embeddings endpoint:
// what is embedded (symbol names, signatures, doc summaries) and every
// semantic query goes to that endpoint, so a workspace's runner policy
// covers it like a runner. known is false while the answer cannot be given
// yet (the policy is not wired, or could not be read): nothing is sent and
// nothing is dropped.
type EmbeddingsGate func(ctx context.Context, workspace string) (allowed, known bool)

// SetEmbeddingsGate installs the policy check (nil = every workspace may).
func (s *Service) SetEmbeddingsGate(fn EmbeddingsGate) { s.embedGate = fn }

// ErrEmbeddingsHeld: the pass did nothing because the workspace's policy
// does not allow the embeddings endpoint (or cannot be read yet). Not a
// failure: the embedding manager records neither success nor an error.
var ErrEmbeddingsHeld = errors.New("embeddings are held by the workspace's runner policy")

// embeddingsRefused is the status note of a workspace the policy keeps
// away from the embeddings endpoint.
const embeddingsRefused = "not embedded: the workspace's runner policy does not allow the embeddings endpoint"

// embeddingsAllowed applies the gate. skip: do nothing now; drop: the
// workspace may not be embedded, so vectors it has must go.
func (s *Service) embeddingsAllowed(ctx context.Context, workspace string) (allowed, drop bool) {
	if s.embedGate == nil {
		return true, false
	}
	ok, known := s.embedGate(ctx, workspace)
	if !known {
		return false, false
	}
	return ok, !ok
}

// Embedded reports whether a workspace has stored vectors.
func (s *Service) Embedded(ctx context.Context, workspace string) bool {
	n, exists, err := s.vectors.Count(ctx, workspace)
	return err == nil && exists && n > 0
}

// dropEmbeddings removes a workspace's vectors and forgets their version,
// so a later pass (the policy allows it again) rebuilds from scratch.
func (s *Service) dropEmbeddings(ctx context.Context, workspace string) error {
	if s.Embedded(ctx, workspace) {
		if err := s.vectors.DropWorkspace(ctx, workspace); err != nil {
			return err
		}
	}
	_ = s.store.SetMeta(workspace, "embedding_version", "")
	_ = s.store.SetMeta(workspace, "embedding_error", embeddingsRefused)
	_ = s.store.SetMeta(workspace, "embedding_run_at", time.Now().UTC().Format(time.RFC3339))
	return nil
}

func (s *Service) EmbedPending(ctx context.Context, workspace string, embedder Embedder) (int, error) {
	// The workspace's policy first: one that does not allow the embeddings
	// endpoint sends nothing there, and loses the vectors it had.
	if allowed, drop := s.embeddingsAllowed(ctx, workspace); !allowed {
		if drop {
			if err := s.dropEmbeddings(ctx, workspace); err != nil {
				return 0, err
			}
		}
		return 0, ErrEmbeddingsHeld
	}
	if err := s.ensureEmbeddingVersion(workspace, embedder); err != nil {
		return 0, err
	}
	db, err := s.store.DB(workspace)
	if err != nil {
		return 0, err
	}
	const page = 512
	perPass := s.embedPerPass
	if perPass <= 0 {
		perPass = 1024
	}

	var toEmbedIDs []int64
	cursor := int64(0)
	for len(toEmbedIDs) < perPass {
		rows, err := db.QueryContext(ctx, `
			SELECT s.id, s.kind FROM symbols s
			WHERE s.id > ? AND s.name != ''
			ORDER BY s.id
			LIMIT ?`, cursor, page)
		if err != nil {
			return 0, err
		}
		var pageIDs []int64
		for rows.Next() {
			var id int64
			var kind string
			if err := rows.Scan(&id, &kind); err != nil {
				_ = rows.Close()
				return 0, err
			}
			cursor = id
			if embeddableKinds[kind] {
				pageIDs = append(pageIDs, id)
			}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		if len(pageIDs) > 0 {
			missing, err := s.vectors.Missing(ctx, workspace, pageIDs)
			if err != nil {
				return 0, err
			}
			toEmbedIDs = append(toEmbedIDs, missing...)
		}
		if cursor == 0 || len(toEmbedIDs) >= perPass {
			break
		}
		// detect end of table: a page smaller than the cursor page means done
		if len(pageIDs) == 0 && cursor > 0 {
			// keep scanning: page had only non-embeddable kinds
			var maxID int64
			if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM symbols`).Scan(&maxID); err != nil {
				return 0, err
			}
			if cursor >= maxID {
				break
			}
		}
	}
	if len(toEmbedIDs) == 0 {
		return 0, nil
	}
	if len(toEmbedIDs) > perPass {
		toEmbedIDs = toEmbedIDs[:perPass]
	}

	// Fetch the text for the missing ids.
	texts := make([]string, len(toEmbedIDs))
	for start := 0; start < len(toEmbedIDs); start += page {
		end := start + page
		if end > len(toEmbedIDs) {
			end = len(toEmbedIDs)
		}
		qmarks := make([]string, end-start)
		args := make([]any, 0, end-start+1)
		for i, id := range toEmbedIDs[start:end] {
			qmarks[i] = "?"
			args = append(args, id)
		}
		rows, err := db.QueryContext(ctx, `
			SELECT s.id, s.name, s.signature, s.doc, s.attrs FROM symbols s
			WHERE s.id IN (`+strings.Join(qmarks, ",")+`)`, args...)
		if err != nil {
			return 0, err
		}
		byID := map[int64]string{}
		for rows.Next() {
			var id int64
			var name, sig, doc, attrsJSON string
			if err := rows.Scan(&id, &name, &sig, &doc, &attrsJSON); err != nil {
				_ = rows.Close()
				return 0, err
			}
			byID[id] = embedText(name, sig, doc, unmarshalStrings(attrsJSON))
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		for i, id := range toEmbedIDs[start:end] {
			texts[start+i] = byID[id]
		}
	}

	// Batches embed concurrently: sequential round-trips make a full pass
	// ~minutes on large repos for no benefit.
	const batch = 64
	const workers = 4
	type result struct {
		n   int
		err error
	}
	results := make(chan result, (len(texts)+batch-1)/batch)
	jobs := make(chan [2]int)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := range jobs {
				start, end := r[0], r[1]
				vecs, err := embedder.Embed(ctx, texts[start:end])
				if err == nil {
					err = s.vectors.Add(ctx, workspace, toEmbedIDs[start:end], vecs)
				}
				// The store leaves empty vectors out: only what it kept is
				// progress, or the manager would ask for the rest forever.
				kept := 0
				for _, v := range vecs {
					if len(v) > 0 {
						kept++
					}
				}
				if err == nil && kept < end-start {
					err = fmt.Errorf("embedding endpoint returned %d empty vectors of %d", end-start-kept, end-start)
				} else if err != nil {
					kept = 0
				}
				results <- result{kept, err}
			}
		}()
	}
	go func() {
		for start := 0; start < len(texts); start += batch {
			end := start + batch
			if end > len(texts) {
				end = len(texts)
			}
			jobs <- [2]int{start, end}
		}
		close(jobs)
	}()
	go func() { wg.Wait(); close(results) }()
	done, firstErr := 0, error(nil)
	anyErr := false
	for r := range results {
		if r.err != nil {
			anyErr = true
			if firstErr == nil {
				firstErr = r.err
			}
		}
		done += r.n
	}
	if anyErr {
		if done > 0 {
			return done, nil // partial progress; the next pass continues
		}
		return 0, firstErr
	}
	return done, nil
}

// SemanticSearch fuses FTS and vector results with Reciprocal Rank Fusion.
// When no embeddings exist the result degrades to the plain FTS search with
// semantic=false.
func (s *Service) SemanticSearch(ctx context.Context, workspace, branch, query, pathPrefix string, limit int, embedder Embedder) (*SearchResults, error) {
	if err := auth.RequireWorkspace(ctx, workspace); err != nil {
		return nil, err
	}
	base, err := s.Search(ctx, workspace, branch, query, pathPrefix, limit)
	if err != nil || embedder == nil {
		return base, err
	}
	// The query itself goes to the embeddings endpoint: not for a workspace
	// whose policy refuses it. The plain text search answers instead.
	if allowed, _ := s.embeddingsAllowed(ctx, workspace); !allowed {
		return base, nil
	}
	vecs, err := embedder.Embed(ctx, []string{query})
	if err != nil || len(vecs) != 1 || len(vecs[0]) == 0 {
		return base, nil // embedding unavailable: graceful degradation
	}
	db, err := s.store.DB(workspace)
	if err != nil {
		return base, nil
	}
	resolved := base.Branch
	if base.Fallback {
		// resolveBranch labeled the fallback; recompute the resolved name.
		resolved = s.store.DefaultBranch(workspace)
	}
	ids, err := s.vectors.Search(ctx, workspace, vecs[0], 50)
	if err != nil || len(ids) == 0 {
		return base, nil
	}
	// Map vector hits to symbols visible on the branch.
	qmarks := make([]string, len(ids))
	args := make([]any, 0, len(ids)+1)
	args = append(args, resolved)
	for i, id := range ids {
		qmarks[i] = "?"
		args = append(args, id)
	}
	rows, err := db.Query(`
		SELECT DISTINCT s.id, s.name, s.kind, bf.path, s.line, s.signature, s.lang, s.doc, s.modifiers, s.attrs
		FROM symbols s
		JOIN branch_files bf ON bf.hash = s.hash AND bf.branch = ?
		WHERE s.id IN (`+strings.Join(qmarks, ",")+`)
		ORDER BY bf.path, s.line`, args...)
	if err != nil {
		return base, nil
	}
	defer func() { _ = rows.Close() }()
	idOrder := map[int64]int{}
	for i, id := range ids {
		idOrder[id] = i
	}
	var vecHits []SymbolHit
	for rows.Next() {
		var id int64
		var h SymbolHit
		var mods, attrs string
		if err := rows.Scan(&id, &h.Name, &h.Kind, &h.Path, &h.Line, &h.Signature, &h.Lang, &h.Doc, &mods, &attrs); err != nil {
			return base, nil
		}
		h.Modifiers, h.Attrs = unmarshalStrings(mods), unmarshalStrings(attrs)
		h.rank = idOrder[id]
		vecHits = append(vecHits, h)
	}
	_ = rows.Close()
	// The join returns rows in path order; RRF must credit vector rank, so
	// restore the vector-store ranking before fusing.
	sort.Slice(vecHits, func(i, j int) bool { return vecHits[i].rank < vecHits[j].rank })

	// RRF fusion (k=60) over FTS and vector rankings. Each (name, path)
	// key is scored once per leg at its BEST rank — repeated definitions
	// (the same CSS selector at several lines, generated code) would
	// otherwise pool their credit and outrank the true best match — while
	// a hit found by both legs still earns both credits.
	const rrfK = 60
	dedupe := func(hits []SymbolHit) []SymbolHit {
		seen := make(map[string]bool, len(hits))
		out := make([]SymbolHit, 0, len(hits))
		for _, h := range hits {
			key := h.Name + "\x00" + h.Path
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, h)
		}
		return out
	}
	score := map[string]float64{}
	merged := map[string]SymbolHit{}
	matchedBy := map[string]string{}
	for i, h := range dedupe(base.Hits) {
		key := h.Name + "\x00" + h.Path
		score[key] += 1.0 / float64(rrfK+i+1)
		merged[key] = h
		matchedBy[key] = "fts"
	}
	for i, h := range dedupe(vecHits) {
		key := h.Name + "\x00" + h.Path
		score[key] += 1.0 / float64(rrfK+i+1)
		if prev, ok := merged[key]; !ok {
			merged[key] = h
			matchedBy[key] = "vector"
		} else {
			_ = prev
			matchedBy[key] = "both"
		}
	}
	keys := make([]string, 0, len(score))
	for k := range score {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return score[keys[i]] > score[keys[j]] })
	limit = clampLimit(limit, 50, 200)
	if len(keys) > limit {
		keys = keys[:limit]
	}
	out := &SearchResults{Branch: base.Branch, Fallback: base.Fallback, Note: base.Note, Semantic: true}
	for _, k := range keys {
		h := merged[k]
		h.MatchedBy = matchedBy[k]
		out.Hits = append(out.Hits, h)
	}
	return out, nil
}

// ---- async embedding worker ----

// embedDocChars caps how much of the doc text joins the embedding input:
// the summary carries the semantics, the tail is usually tag noise.
const embedDocChars = 400

// embedText builds the text vectorized for a symbol. CamelCase identifiers
// are opaque to embedding models ("likeEscape" never surfaces the word
// "escape"), so the split subtokens are appended — the same trick the FTS
// name_parts column uses — and the doc summary is included: doc comments
// are natural language, which is what the model actually understands.
// Changing this only affects newly embedded symbols; rebuild the workspace
// index to refresh existing vectors.
func embedText(name, sig, doc string, attrs []string) string {
	text := name
	if parts := parse.SplitIdentifier(name); parts != strings.ToLower(name) {
		text += " " + parts
	}
	if sig != "" {
		text += "\n" + sig
	}
	if doc != "" {
		summary := doc
		if i := strings.IndexByte(summary, '\n'); i > 0 {
			summary = summary[:i] // first paragraph
		}
		summary = parse.Truncate(summary, embedDocChars)
		text += "\n" + summary
	}
	// Attributes carry routing/DI semantics ("Route('/users')" says more
	// than the handler name); keep them short.
	for _, a := range attrs {
		text += "\n" + parse.Truncate(a, 80)
	}
	return text
}

// EmbeddingManager runs embedding in the background after commits when an
// embedder is configured.
type EmbeddingManager struct {
	service  *Service
	embedder Embedder
	onError  func(workspace string, err error)

	mu    sync.Mutex
	jobs  map[string]bool
	again map[string]bool // a pass was asked for while one was running
	// waiting holds a channel per workspace whose job waits to retry; closing
	// it starts the retry at once.
	waiting map[string]chan struct{}
	// retryDelays are the waits after failed passes in a row; the last one
	// repeats until a pass gets through.
	retryDelays []time.Duration
}

// embedRetryDelays: an endpoint or vector store that restarts is back within
// the first ones; the last keeps a longer outage cheap.
var embedRetryDelays = []time.Duration{
	10 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour,
}

func NewEmbeddingManager(service *Service, embedder Embedder) *EmbeddingManager {
	return &EmbeddingManager{
		service: service, embedder: embedder,
		jobs: map[string]bool{}, again: map[string]bool{},
		waiting:     map[string]chan struct{}{},
		retryDelays: embedRetryDelays,
	}
}

// SetErrorHandler installs a callback for background pass failures; without
// one, failed passes are silent (the enqueue path has no caller to surface
// errors to).
func (m *EmbeddingManager) SetErrorHandler(fn func(workspace string, err error)) { m.onError = fn }

// Enqueue schedules an embedding pass for a workspace (deduplicated).
func (m *EmbeddingManager) Enqueue(workspace string) {
	if m == nil || m.embedder == nil {
		return
	}
	m.mu.Lock()
	if m.jobs[workspace] {
		// A pass is running: ask for one more after it. What changed since
		// it started (a commit, the workspace's policy) must not be missed
		// because it was already past that point.
		// A job waiting to retry goes on now.
		m.again[workspace] = true
		if wake, ok := m.waiting[workspace]; ok {
			close(wake)
			delete(m.waiting, workspace)
		}
		m.mu.Unlock()
		return
	}
	m.jobs[workspace] = true
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			delete(m.jobs, workspace)
			rerun := m.again[workspace]
			delete(m.again, workspace)
			m.mu.Unlock()
			if rerun {
				m.Enqueue(workspace)
			}
		}()
		m.drain(workspace)
	}()
}

// drain runs passes until nothing is left to embed. A failed pass is recorded
// and tried again after a wait; a pass that embeds something starts the waits
// from the first one again.
func (m *EmbeddingManager) drain(workspace string) {
	failures := 0
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		n, err := m.service.EmbedPending(ctx, workspace, m.embedder)
		cancel()
		switch {
		case errors.Is(err, ErrEmbeddingsHeld):
			return // the policy keeps this workspace away from the endpoint
		case err != nil:
			m.service.RecordEmbeddingError(workspace, err)
			if m.onError != nil {
				m.onError(workspace, err)
			}
			m.waitRetry(workspace, m.retryDelays[min(failures, len(m.retryDelays)-1)])
			failures++
		case n == 0:
			m.service.RecordEmbeddingSuccess(workspace, m.embedder)
			return
		default:
			failures = 0
		}
	}
}

// waitRetry waits for d, or until the workspace is enqueued again.
func (m *EmbeddingManager) waitRetry(workspace string, d time.Duration) {
	m.mu.Lock()
	if m.again[workspace] { // asked for during the failed pass
		delete(m.again, workspace)
		m.mu.Unlock()
		return
	}
	wake := make(chan struct{})
	m.waiting[workspace] = wake
	m.mu.Unlock()

	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-wake:
	}
	// The next pass covers whatever was asked for during the wait.
	m.mu.Lock()
	delete(m.waiting, workspace)
	delete(m.again, workspace)
	m.mu.Unlock()
}

// RandomEmbedder is a deterministic test embedder: hash-seeded pseudo-random
// vectors (no network). NOT a real semantic model — test use only.
type RandomEmbedder struct{ Dims int }

func (r *RandomEmbedder) Model() string { return "random-test" }

func (r *RandomEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		rnd := rand.New(rand.NewSource(int64(hashText(t))))
		v := make([]float32, r.Dims)
		for j := range v {
			v[j] = rnd.Float32()
		}
		out[i] = normalize(v)
	}
	return out, nil
}

func hashText(s string) uint64 {
	var h uint64
	for _, c := range s {
		h = h*31 + uint64(c)
	}
	return h
}
