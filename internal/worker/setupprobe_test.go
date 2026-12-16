package worker

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/martinsuchenak/skopos/internal/repoprobe"
)

// An idle worker reads origin's default branch of a clone it has — not its
// checkout — and reports the probe; a workspace without a clone is not
// offered.
func TestMaybeProbeSetups(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := t.TempDir()
	run := func(dir string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	origin := filepath.Join(root, "origin")
	_ = os.MkdirAll(origin, 0o755)
	run(origin, "init", "-q", "-b", "main")
	_ = os.WriteFile(filepath.Join(origin, "go.mod"), []byte("module github.com/acme/shop\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(origin, "e2e"), 0o755)
	_ = os.WriteFile(filepath.Join(origin, "e2e", "a_test.go"), []byte("package e2e\n"), 0o644)
	run(origin, "add", "-A")
	run(origin, "commit", "-q", "-m", "base")
	clone := filepath.Join(root, "clone")
	run(root, "clone", "-q", origin, clone)
	// The clone's checkout says something else: the probe reads origin's.
	_ = os.WriteFile(filepath.Join(clone, "package.json"), []byte(`{"scripts":{"test":"jest"}}`), 0o644)

	var mu sync.Mutex
	var asked []string
	var got struct {
		Probe *repoprobe.Proposal `json:"probe"`
		Error string              `json:"error"`
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/workers/worker-1/setup-probes", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Workspaces []string `json:"workspaces"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		asked = in.Workspaces
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"probes": []SetupProbeJob{{WorkspaceID: "github.com/acme/shop"}}})
	})
	mux.HandleFunc("POST /api/workers/worker-1/setup-probes/{ws...}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		_ = json.NewDecoder(r.Body).Decode(&got)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	w := &Worker{cfg: &Config{ID: "worker-1", StateDir: t.TempDir(), Workspaces: []string{"github.com/acme/shop", "no-clone"},
		Repos: map[string]*Repo{
			"github.com/acme/shop": {Path: clone, DefaultBranch: "main"},
			"no-clone":             {Path: filepath.Join(root, "missing"), DefaultBranch: "main"},
		}}, client: NewClient(srv.URL, "k"), log: slog.Default()}
	w.maybeProbeSetups(context.Background())

	if len(asked) != 1 || asked[0] != "github.com/acme/shop" {
		t.Fatalf("offered: %v", asked)
	}
	if got.Error != "" || got.Probe == nil {
		t.Fatalf("report: %+v", got)
	}
	if got.Probe.Config.Kits == nil || !strings.Contains(strings.Join(*got.Probe.Config.Kits, ","), "go") {
		t.Fatalf("kits from origin's go.mod: %+v", got.Probe.Config)
	}
	if strings.Contains(strings.Join(*got.Probe.Config.Kits, ","), "node") {
		t.Fatalf("the checkout's own file was read: %+v", *got.Probe.Config.Kits)
	}
	if len(got.Probe.Testing) == 0 {
		t.Fatalf("e2e/ not seen: %+v", got.Probe)
	}
}
