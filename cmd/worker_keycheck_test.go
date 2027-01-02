package cmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/martinsuchenak/skopos/internal/worker"
)

// The other tests in this package check configs that name servers which do
// not exist: they must not look them up.
func init() {
	checkWorkerKey = noKeyCheck
	serverOpen = func(context.Context, string) (bool, error) { return false, nil }
	claudeLoginStatus = func(context.Context, *worker.Config, string) []string { return nil }
	checkServerConfig = func(context.Context, *worker.Config, string, string) ([]string, []string) { return nil, nil }
}

func noKeyCheck(context.Context, string, string, []string) worker.KeyReport {
	return worker.KeyReport{}
}

// `skopos worker check` asks the server about the key: one that holds the
// admin permission is a problem here, not a restart loop after install. A
// plain key passes. A server that cannot be reached is held back, not a
// problem: the worker starts and waits for it.
func TestWorkerCheckRefusesAdminKey(t *testing.T) {
	checkWorkerKey = worker.CheckKey
	t.Cleanup(func() { checkWorkerKey = noKeyCheck })
	answer := `{"root":false,"key":{"approver":false,"admin":true}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/whoami" || r.Header.Get("Authorization") != "Bearer sk_worker-key" {
			http.Error(w, "unexpected", http.StatusTeapot)
			return
		}
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()

	dir := t.TempDir()
	clone := filepath.Join(dir, "clone")
	if err := os.MkdirAll(filepath.Join(clone, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "skopos-config.toml")
	write := func(server string) {
		cfg := "[client]\nserver_url = \"" + server + "\"\napi_key = \"sk_worker-key\"\n\n[worker]\nid = \"worker-t\"\n\n[worker.repos.\"ws\"]\npath = \"" + clone + "\"\n\n[[worker.accounts]]\nname = \"a\"\nrunner = \"claude\"\nenv = { ANTHROPIC_API_KEY = \"k\" }\n"
		if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	adminProblems := func() []string {
		problems, err := runWorkerChecks(cfgPath, "", bin, dir)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range problems {
			if strings.Contains(p, "admin permission") {
				out = append(out, p)
			}
		}
		return out
	}

	write(srv.URL)
	if got := adminProblems(); len(got) != 1 {
		t.Fatalf("an admin worker key must be a problem: %v", got)
	}
	answer = `{"root":false,"key":{"approver":false,"admin":false}}`
	if got := adminProblems(); len(got) != 0 {
		t.Fatalf("a plain key passes: %v", got)
	}
	write("http://127.0.0.1:1")
	if got := adminProblems(); len(got) != 0 {
		t.Fatalf("an unreachable server is no problem of the key: %v", got)
	}
	problems, held, _, err := workerChecks(cfgPath, "", bin, dir, false)
	if err != nil || len(held) != 1 || !strings.Contains(held[0], "http://127.0.0.1:1 can't be asked") {
		t.Fatalf("an unreachable server is held back: problems %v, held %v, %v", problems, held, err)
	}

	// A key the server refuses is a problem; a workspace the key does not
	// reach is held back, since that can be put right on the server.
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
	}))
	defer refusing.Close()
	write(refusing.URL)
	problems, held, _, _ = workerChecks(cfgPath, "", bin, dir, false)
	if !strings.Contains(strings.Join(problems, "\n"), "refuses the worker's key") || len(held) != 0 {
		t.Fatalf("a refused key: problems %v, held %v", problems, held)
	}
	answer = `{"root":false,"workspaces":[{"id":"other"}],"key":{"id":"k-1","admin":false}}`
	write(srv.URL)
	problems, held, _, _ = workerChecks(cfgPath, "", bin, dir, false)
	if len(held) != 1 || !strings.Contains(held[0], "workspace ws:") || strings.Contains(strings.Join(problems, "\n"), "workspace ws:") {
		t.Fatalf("a workspace the key does not reach: problems %v, held %v", problems, held)
	}
}

// `skopos worker check` runs the stage check in the service's environment
// (its PATH, HOME and env file) and lists what the worker would hold back
// apart from the problems that keep it from starting.
func TestWorkerCheckRunsTheStageCheck(t *testing.T) {
	dir := t.TempDir()
	clone := filepath.Join(dir, "clone")
	if err := os.MkdirAll(filepath.Join(clone, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "skopos-config.toml")
	cfg := "[client]\nserver_url = \"http://127.0.0.1:1\"\napi_key = \"sk_worker-key\"\n\n[worker]\nid = \"worker-t\"\n\n[worker.repos.\"ws\"]\npath = \"" + clone + "\"\n\n[[worker.accounts]]\nname = \"a\"\nrunner = \"claude\"\nenv = { ANTHROPIC_API_KEY = \"k\" }\n"
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	envFile := filepath.Join(dir, "skopos-worker.env")
	if err := os.WriteFile(envFile, []byte("SHOP_PUSH_TOKEN=from-the-env-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var sawPath, sawToken, sawHome string
	stageCheck = func(_ context.Context, c *worker.Config) ([]string, []string) {
		sawPath, sawToken, sawHome = os.Getenv("PATH"), os.Getenv("SHOP_PUSH_TOKEN"), os.Getenv("HOME")
		return []string{"workspace ws, stage implement: not on the PATH runs get: bun"}, nil
	}
	t.Cleanup(func() {
		stageCheck = func(ctx context.Context, c *worker.Config) ([]string, []string) { return c.StageCheck(ctx) }
	})

	_, held, _, err := workerChecks(cfgPath, envFile, bin, dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 1 || sawPath != bin || sawHome != dir || sawToken != "from-the-env-file" {
		t.Fatalf("held %v; the check saw PATH %q, HOME %q, token %q", held, sawPath, sawHome, sawToken)
	}
	if os.Getenv("SHOP_PUSH_TOKEN") != "" {
		t.Fatal("the env file's values do not stay in this process")
	}
	var out strings.Builder
	printHeld(&out, held)
	if !strings.Contains(out.String(), "holds these back until they pass") || !strings.Contains(out.String(), "bun") {
		t.Fatalf("printed: %q", out.String())
	}
	if _, held, _, _ = workerChecks(cfgPath, envFile, bin, dir, false); held != nil {
		t.Fatal("without stages nothing runs")
	}

	// As root for a worker that runs as another user: no check, a note.
	configOwner = func(string) (int, bool) { return 4242, true }
	t.Cleanup(func() { configOwner = otherOwner })
	sawPath = ""
	_, held, notes, err := workerChecks(cfgPath, envFile, bin, dir, true)
	if err != nil || held != nil || sawPath != "" || len(notes) != 1 || !strings.Contains(notes[0], "did not run: they would run as root") || !strings.Contains(notes[0], "sudo -u 4242") {
		t.Fatalf("held %v, notes %v, ran %v", held, notes, sawPath != "")
	}
}

// A server that asks for no key (one machine, no authentication) needs none
// in the worker either; one that asks for a key still does.
func TestWorkerCheckWithoutAKey(t *testing.T) {
	old := serverOpen
	t.Cleanup(func() { serverOpen = old })
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "skopos-config.toml")
	if err := runWorkerInit(&strings.Builder{}, cfgPath, "http://localhost:8080", []string{"github.com/you/repo"}); err != nil {
		t.Fatal(err)
	}
	for _, open := range []bool{true, false} {
		asked := ""
		serverOpen = func(_ context.Context, base string) (bool, error) { asked = base; return open, nil }
		problems, err := runWorkerChecks(cfgPath, "", dir, dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(strings.Join(problems, "\n"), "no API key"); got == open || asked != "http://localhost:8080" {
			t.Errorf("server open %v: asked %q, problems %v", open, asked, problems)
		}
	}
}

// The commands that read a worker's config find it where the installer puts
// it, from any folder; a skopos-config.toml here comes first.
func TestWorkerCommandsFindTheGlobalConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	here := t.TempDir()
	t.Chdir(here)
	if got := findConfig(configFileName); got != configFileName {
		t.Fatalf("no config anywhere: %q", got)
	}
	global := filepath.Join(home, ".config", "skopos", configFileName)
	if err := os.MkdirAll(filepath.Dir(global), 0o700); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := runWorkerInit(&out, global, "https://skopos.internal", []string{"github.com/you/repo"}); err != nil {
		t.Fatal(err)
	}
	if got := findConfig(configFileName); got != global {
		t.Fatalf("found %q, want %q", got, global)
	}
	if strings.Contains(out.String(), "--config") || !strings.Contains(out.String(), "skopos worker check && skopos worker install") {
		t.Errorf("the printed commands find this config by themselves:\n%s", out.String())
	}
	if err := os.WriteFile(configFileName, []byte("[client]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := findConfig(configFileName); got != configFileName {
		t.Fatalf("the config here comes first: %q", got)
	}
	// Any other place has to be named.
	other := filepath.Join(t.TempDir(), "w.toml")
	out.Reset()
	if err := runWorkerInit(&out, other, "https://skopos.internal", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "skopos worker check --config "+other+" && skopos worker install --config "+other) {
		t.Errorf("the printed commands must name %s:\n%s", other, out.String())
	}
}
