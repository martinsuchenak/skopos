package worker

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// An idle worker takes the server's outcome checks for the workspaces it
// can reach, looks each pull request up with the push token and reports
// what it found; a pull request on another repository is never looked up.
func TestMaybeCheckOutcomes(t *testing.T) {
	var mu sync.Mutex
	results := map[string]OutcomeCheckResult{}
	var asked []string
	forgeCalls := map[string]int{}
	mux := http.NewServeMux()
	var srvURL string
	mux.HandleFunc("POST /api/workers/worker-1/outcome-checks", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Workspaces []string `json:"workspaces"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		asked = in.Workspaces
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"checks": []OutcomeCheckJob{
			{ItemID: "merged", WorkspaceID: "ws", PRURL: srvURL + "/o/r/pulls/1"},
			{ItemID: "open", WorkspaceID: "ws", PRURL: srvURL + "/o/r/pulls/2"},
			{ItemID: "foreign", WorkspaceID: "ws", PRURL: srvURL + "/other/repo/pulls/3"},
			{ItemID: "refused", WorkspaceID: "ws", PRURL: srvURL + "/o/r/pulls/4"},
		}})
	})
	mux.HandleFunc("POST /api/workers/worker-1/outcome-checks/{item}", func(w http.ResponseWriter, r *http.Request) {
		var in OutcomeCheckResult
		_ = json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		results[r.PathValue("item")] = in
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/v1/repos/{owner}/{repo}/pulls/{n}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token tok" {
			http.Error(w, "no token", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		forgeCalls[r.PathValue("owner")+"/"+r.PathValue("repo")+"/"+r.PathValue("n")]++
		mu.Unlock()
		switch r.PathValue("n") {
		case "1":
			_, _ = w.Write([]byte(`{"number":1,"state":"closed","merged":true,"merged_at":"2026-12-01T10:00:00Z","merge_commit_sha":"m1","head":{"ref":"b","sha":"h1"}}`))
		case "2":
			_, _ = w.Write([]byte(`{"number":2,"state":"open","head":{"ref":"b2","sha":"h2"}}`))
		default:
			http.Error(w, "forbidden", http.StatusForbidden)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	srvURL = srv.URL

	t.Setenv("OUTCOME_TOKEN", "tok")
	repo := &Repo{Path: t.TempDir(), DefaultBranch: "main"}
	repo.Push.Kind, repo.Push.RemoteURL, repo.Push.TokenEnv = "gitea", srv.URL+"/o/r.git", "OUTCOME_TOKEN"
	noToken := &Repo{Path: t.TempDir(), DefaultBranch: "main"}
	noToken.Push.Kind, noToken.Push.RemoteURL, noToken.Push.TokenEnv = "gitea", srv.URL+"/o/x.git", "UNSET_OUTCOME_TOKEN"
	w := &Worker{cfg: &Config{ID: "worker-1", StateDir: t.TempDir(), Workspaces: []string{"ws", "ws-no-token", "ws-unknown"},
		Repos: map[string]*Repo{"ws": repo, "ws-no-token": noToken}}, client: NewClient(srv.URL, "k"), log: slog.Default()}

	w.maybeCheckOutcomes(context.Background())

	if len(asked) != 1 || asked[0] != "ws" {
		t.Fatalf("asks only for workspaces it can look up: %v", asked)
	}
	if r := results["merged"]; r.State != "merged" || r.MergeSHA != "m1" || r.HeadSHA != "h1" || r.MergedAt == nil || r.Error != "" {
		t.Fatalf("merged: %+v", r)
	}
	if r := results["open"]; r.State != "open" || r.HeadSHA != "h2" || r.Error != "" {
		t.Fatalf("open: %+v", r)
	}
	if r := results["foreign"]; r.State != "" || !strings.Contains(r.Error, "not on this worker's push remote") {
		t.Fatalf("a pull request on another repository: %+v", r)
	}
	if forgeCalls["other/repo/3"] != 0 {
		t.Fatal("another repository's pull request was looked up with this token")
	}
	if r := results["refused"]; r.State != "" || r.Error != "the forge answered 403" {
		t.Fatalf("a refused look-up: %+v", r)
	}

	// Not again before outcomeClaimEvery.
	results = map[string]OutcomeCheckResult{}
	w.maybeCheckOutcomes(context.Background())
	if len(results) != 0 {
		t.Fatal("asked again before the interval")
	}
}

// A server from before outcome checks is asked again only hours later.
func TestMaybeCheckOutcomesOldServer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	t.Setenv("OUTCOME_TOKEN", "tok")
	repo := &Repo{Path: t.TempDir(), DefaultBranch: "main"}
	repo.Push.Kind, repo.Push.RemoteURL, repo.Push.TokenEnv = "gitea", srv.URL+"/o/r.git", "OUTCOME_TOKEN"
	w := &Worker{cfg: &Config{ID: "worker-1", StateDir: t.TempDir(), Workspaces: []string{"ws"}, Repos: map[string]*Repo{"ws": repo}},
		client: NewClient(srv.URL, "k"), log: slog.Default()}
	w.maybeCheckOutcomes(context.Background())
	if d := time.Until(w.nextOutcomeClaim); d < outcomeServerOld-time.Minute {
		t.Fatalf("an old server is asked again in %v", d)
	}
}

// A server that refuses the key (not a worker key) is asked again only
// hours later.
func TestMaybeCheckOutcomesRefusedKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "outcome checks are for worker keys", http.StatusForbidden)
	}))
	defer srv.Close()
	t.Setenv("OUTCOME_TOKEN", "tok")
	repo := &Repo{Path: t.TempDir(), DefaultBranch: "main"}
	repo.Push.Kind, repo.Push.RemoteURL, repo.Push.TokenEnv = "gitea", srv.URL+"/o/r.git", "OUTCOME_TOKEN"
	w := &Worker{cfg: &Config{ID: "worker-1", StateDir: t.TempDir(), Workspaces: []string{"ws"}, Repos: map[string]*Repo{"ws": repo}},
		client: NewClient(srv.URL, "k"), log: slog.Default()}
	w.maybeCheckOutcomes(context.Background())
	if d := time.Until(w.nextOutcomeClaim); d < outcomeServerOld-time.Minute {
		t.Fatalf("a refused key is asked again in %v", d)
	}
}

// An srv+ push remote names a service, not the host the forge's pages
// carry: the pull request is matched by owner and repository.
func TestPRNumberOfSRV(t *testing.T) {
	c, err := newPRClient("gitea", "srv+https://git.service/acme/shop.git", "t")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := c.numberOf("https://git.example/acme/shop/pulls/4"); n != 4 || err != nil {
		t.Fatalf("%d, %v", n, err)
	}
	if _, err := c.numberOf("https://git.example/acme/other/pulls/4"); err == nil {
		t.Fatal("another repository is refused")
	}
}

func TestPRNumberOf(t *testing.T) {
	gh, err := newPRClient("github", "https://github.com/Acme/Shop.git", "t")
	if err != nil {
		t.Fatal(err)
	}
	for url, want := range map[string]int{
		"https://github.com/acme/shop/pull/12":  12,
		"https://github.com/Acme/Shop/pull/7":   7,
		"https://github.com/acme/other/pull/1":  0,
		"https://evil.example/acme/shop/pull/1": 0,
		"https://github.com/acme/shop/issues/1": 0,
		"https://github.com/acme/shop/pull/x":   0,
		"https://github.com/acme/shop/pull/1/x": 0,
		"not a url":                             0,
	} {
		n, err := gh.numberOf(url)
		if n != want || (want == 0) != (err != nil) {
			t.Fatalf("%s: %d, %v (want %d)", url, n, err, want)
		}
	}
}
