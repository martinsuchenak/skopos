package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/martinsuchenak/skopos/internal/worker"
	"github.com/paularlott/cli"
)

// noShellEnv: a test that loads env files starts and ends without these.
func noShellEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"SKOPOS_SERVER_URL", "SKOPOS_API_KEY"} {
		t.Setenv(k, "") // restores the value afterwards
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A project's skopos-config.toml with only a [client] does not hide the
// worker's config from the worker commands.
func TestWorkerConfigIsNotHiddenByAClientConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(t.TempDir())
	global := filepath.Join(home, ".config", "skopos", configFileName)

	writeTestFile(t, configFileName, "[client]\nserver_url = \"https://a.internal\"\n")
	if got := findWorkerConfig(configFileName); got != configFileName {
		t.Fatalf("nothing else to find: %q", got)
	}
	writeTestFile(t, global, "[client]\n")
	if got := findWorkerConfig(configFileName); got != configFileName {
		t.Fatalf("the global one has no worker either: %q", got)
	}
	writeTestFile(t, global, "[client]\n\n[worker]\nid = \"worker-g\"\n")
	if got := findWorkerConfig(configFileName); got != global {
		t.Fatalf("the worker's config: %q, want %q", got, global)
	}
	if got := findConfig(configFileName); got != configFileName {
		t.Fatalf("other commands keep the config here: %q", got)
	}
	if got := findWorkerConfig("other.toml"); got != "other.toml" {
		t.Fatalf("a named config is used as named: %q", got)
	}
	writeTestFile(t, configFileName, "[worker]\nid = \"worker-h\"\n")
	if got := findWorkerConfig(configFileName); got != configFileName {
		t.Fatalf("a worker's config here comes first: %q", got)
	}
}

// The printed commands work from any folder, and survive a paste.
func TestPrintedConfigArgWorksFromAnyFolder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	here, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := runWorkerInit(&out, configFileName, "https://skopos.internal", nil); err != nil {
		t.Fatal(err)
	}
	want := " --config " + shellWord(filepath.Join(here, configFileName))
	for _, c := range []string{"runner add", "runner test", "check", "install"} {
		if !strings.Contains(out.String(), "skopos worker "+c+want) {
			t.Errorf("%s must carry%s:\n%s", c, want, out.String())
		}
	}
	if got, want := configArg(filepath.Join("conf", "w.toml")), " --config "+shellWord(filepath.Join(here, "conf", "w.toml")); got != want {
		t.Errorf("a relative path: %q, want %q", got, want)
	}
	if runtime.GOOS == "windows" {
		return
	}
	for in, want := range map[string]string{
		"/a/w.toml":     "/a/w.toml",
		"/a b/w.toml":   "'/a b/w.toml'",
		"/a$b/w.toml":   "'/a$b/w.toml'",
		"/it's/w.toml":  `'/it'\''s/w.toml'`,
		"/a;b`c/w.toml": "'/a;b`c/w.toml'",
	} {
		if got := configArg(in); got != " --config "+want {
			t.Errorf("configArg(%q) = %q, want %q", in, got, want)
		}
	}
}

// [client].api_key belongs to the server [client] names. A new worker on
// another server never sends it there: not from the check, not from the
// daemon. A worker set up before that goes on with it (it may be one server
// with two URLs) and only the check refuses it.
func TestWorkerKeepsTheClientKeyFromAnotherServer(t *testing.T) {
	noShellEnv(t)
	oldOpen := serverOpen
	t.Cleanup(func() { checkWorkerKey, serverOpen = noKeyCheck, oldOpen })
	checkWorkerKey, serverOpen = worker.CheckKey, worker.ServerOpen
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = append(sent, r.Header.Get("Authorization"))
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(t.TempDir())
	cfgPath := filepath.Join(home, ".config", "skopos", configFileName)
	setUp := func(clientServer string) (env, printed string) {
		t.Helper()
		sent = nil
		_ = os.Remove(workerEnvFilePath(cfgPath))
		writeTestFile(t, cfgPath, "[client]\nserver_url = \""+clientServer+"\"\napi_key = \"sk_agents\"\n")
		var out strings.Builder
		if err := runWorkerInit(&out, cfgPath, srv.URL, []string{"github.com/you/repo"}); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(workerEnvFilePath(cfgPath))
		return string(b), out.String()
	}
	check := func() string {
		t.Helper()
		problems, err := runWorkerChecks(cfgPath, workerEnvFilePath(cfgPath), home, home)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(problems, "\n")
	}
	leaked := func() bool { return strings.Contains(strings.Join(sent, "\n"), "sk_agents") }

	env, _ := setUp("http://agents.internal")
	if !strings.Contains(env, "\nSKOPOS_API_KEY=\n") {
		t.Fatalf("an empty line to fill in:\n%s", env)
	}
	if got := check(); !strings.Contains(got, "no API key for "+srv.URL) || !strings.Contains(got, "key for http://agents.internal") || leaked() {
		t.Errorf("the check says the key is missing and sends none: %s\n%q", got, sent)
	}
	// The daemon and pause stop, and send nothing of the agents'.
	run := func(args ...string) error {
		t.Helper()
		noShellEnv(t)
		old := os.Args
		defer func() { os.Args = old }()
		os.Args = args
		return workerCmd().Execute(context.Background())
	}
	if err := run("worker"); err == nil || !strings.Contains(err.Error(), "asks for a key, and [client].api_key is this machine's key for http://agents.internal") || leaked() {
		t.Errorf("the worker must not start on the agents' key: %v\n%q", err, sent)
	}
	if err := run("worker", "pause"); err == nil || !strings.Contains(err.Error(), "no API key for "+srv.URL) || leaked() {
		t.Errorf("pause: %v\n%q", err, sent)
	}

	// The key filled in, on that line or on one added below it, is used.
	writeTestFile(t, workerEnvFilePath(cfgPath), env+"SKOPOS_API_KEY=sk_worker\n")
	if got := check(); !strings.Contains(got, "refuses the worker's key") || !strings.Contains(strings.Join(sent, "\n"), "Bearer sk_worker") || leaked() {
		t.Errorf("the worker's own key: %s\n%q", got, sent)
	}

	// The same server, a trailing slash aside: [client]'s key is the worker's.
	if env, _ := setUp(srv.URL + "/"); strings.Contains(env, "\nSKOPOS_API_KEY=") {
		t.Errorf("nothing to keep apart:\n%s", env)
	}
	if got := check(); !strings.Contains(got, "refuses the worker's key") || !leaked() {
		t.Errorf("the same server gets the key: %s\n%q", got, sent)
	}

	// A worker from before: no empty line, so it keeps running on that key.
	other := clientConfig{ServerURL: "http://agents.internal", APIKey: "sk_agents"}
	noShellEnv(t)
	if key, foreign := workerKey("", srv.URL, other, nil); key != "sk_agents" || !foreign {
		t.Errorf("an existing worker keeps its key, and is told: %q %v", key, foreign)
	}
	if key, foreign := workerKey("", srv.URL, clientConfig{APIKey: "sk_k"}, nil); key != "sk_k" || foreign {
		t.Errorf("a [client] that names no server: %q %v", key, foreign)
	}
}

// A KEY= line with no value takes the value; one with a value is kept.
func TestAppendEnvVarFillsAnEmptyLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.env")
	writeTestFile(t, path, "A=1\nexport K=\nB=2\n")
	if added, err := appendEnvVar(path, "K", ""); err != nil || added {
		t.Fatalf("nothing to add: %v %v", added, err)
	}
	if added, err := appendEnvVar(path, "K", "v"); err != nil || !added {
		t.Fatalf("fill: %v %v", added, err)
	}
	if added, err := appendEnvVar(path, "K", "other"); err != nil || added {
		t.Fatalf("a set key stays: %v %v", added, err)
	}
	if got, _ := os.ReadFile(path); string(got) != "A=1\nK=v\nB=2\n" {
		t.Fatalf("%q", got)
	}
}

// A server or key exported in the shell wins over the worker's own, which
// the service uses: the check and a worker started by hand say so, and
// never show a key.
func TestShellEnvOverridesAreNamed(t *testing.T) {
	env := filepath.Join(t.TempDir(), "w.env")
	writeTestFile(t, env, "SKOPOS_SERVER_URL=https://workers.internal\nSKOPOS_API_KEY=sk_worker\n")
	client := clientConfig{ServerURL: "https://agents.internal", APIKey: "sk_agents"}
	for _, c := range []struct {
		name   string
		shell  shellEnv
		env    string
		client clientConfig
		want   string
	}{
		{"both", shellEnv{"https://agents.internal", "sk_agents"}, env, client, "SKOPOS_SERVER_URL SKOPOS_API_KEY"},
		{"the same values", shellEnv{"https://workers.internal/", "sk_worker"}, env, client, ""},
		{"only the key", shellEnv{"", "sk_agents"}, env, client, "SKOPOS_API_KEY"},
		{"nothing exported", shellEnv{}, env, client, ""},
		{"against [client]", shellEnv{"https://x.internal", "sk_x"}, "", client, "SKOPOS_SERVER_URL SKOPOS_API_KEY"},
		{"all from the environment (a container)", shellEnv{"https://x.internal", "sk_x"}, "", clientConfig{}, ""},
		{"a template's placeholder", shellEnv{"https://x.internal", "sk_x"}, "", clientConfig{ServerURL: "https://skopos.example.com"}, ""},
	} {
		names, _ := c.shell.overrides(c.env, c.client)
		if got := strings.Join(names, " "); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}

	shell := shellEnv{"https://agents.internal", "sk_agents"}
	note := shell.shellNote(env, client, shell.server, shell.key, "skopos worker")
	for _, want := range []string{"this command uses https://agents.internal", "own server is https://workers.internal", "env -u SKOPOS_SERVER_URL -u SKOPOS_API_KEY skopos worker"} {
		if !strings.Contains(note, want) {
			t.Errorf("the note lacks %q: %s", want, note)
		}
	}
	if strings.Contains(note, "sk_") {
		t.Errorf("no key in the note: %s", note)
	}
	if note := shell.shellNote(env, client, "https://flag.internal", "sk_flag", "skopos worker"); note != "" {
		t.Errorf("flags win over both: %s", note)
	}
}

// init does not take an exported key that is for another server, and at a
// terminal asks before it takes any.
func TestWorkerInitExportedKey(t *testing.T) {
	agents := clientConfig{ServerURL: "https://agents.internal", APIKey: "sk_agents"}
	for _, c := range []struct {
		name string
		o    workerInitOptions
		want string
	}{
		{"its own server", workerInitOptions{ServerURL: "https://w.internal", APIKey: "sk_w"}, ""},
		{"exported with another server", workerInitOptions{ServerURL: "https://w.internal", APIKey: "sk_x", ShellURL: "https://x.internal"}, "https://x.internal"},
		{"exported with this server", workerInitOptions{ServerURL: "https://w.internal", APIKey: "sk_x", ShellURL: "https://w.internal/", Client: agents}, ""},
		{"the agents' key", workerInitOptions{ServerURL: "https://w.internal", APIKey: "sk_agents", Client: agents}, "https://agents.internal"},
		{"the agents' key for their server", workerInitOptions{APIKey: "sk_agents", Client: agents}, ""},
	} {
		if got := c.o.keyIsFor(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	var out strings.Builder
	o := workerInitOptions{ServerURL: "https://w.internal", APIKey: "sk_agents", Client: agents}
	dropForeignKey(&out, &o)
	if o.APIKey != "" || !strings.Contains(out.String(), "the key for https://agents.internal") || strings.Contains(out.String(), "sk_") {
		t.Errorf("dropped, and said so: %q\n%s", o.APIKey, out.String())
	}

	secret := func(in *bufio.Reader, out io.Writer, label string) string { return promptTo(in, out, label, "") }
	ask := func(answers ...string) string {
		o := workerInitOptions{ServerURL: "https://w.internal", Workspaces: []string{"gitea.internal/you/repo"}, APIKey: "sk_shell",
			Push: "none", RepoPaths: map[string]string{}, Clone: map[string]bool{}}
		askWorkerInit(bufio.NewReader(strings.NewReader(strings.Join(answers, "\n")+"\n")), io.Discard, &o, secret)
		return o.APIKey
	}
	if got := ask("", "sk_typed", ""); got != "sk_typed" {
		t.Errorf("Enter leaves the shell's key out and asks for the worker's: %q", got)
	}
	if got := ask("y", ""); got != "sk_shell" {
		t.Errorf("yes takes it: %q", got)
	}
}

// `worker check` ends with its own code when only something outside the
// config is missing, and main gets it through the command library.
func TestExitCode(t *testing.T) {
	held := exitError{errors.New("held"), exitHeld}
	c := &cli.Command{Name: "x", Run: func(context.Context, *cli.Command) error { return held }}
	old := os.Args
	defer func() { os.Args = old }()
	os.Args = []string{"x"}
	err := c.Execute(context.Background())
	if ExitCode(err) != exitHeld || err.Error() != "held" {
		t.Errorf("%v: %d", err, ExitCode(err))
	}
	if ExitCode(fmt.Errorf("wrapped: %w", held)) != exitHeld || ExitCode(errors.New("other")) != 1 || ExitCode(nil) != 0 {
		t.Error("any other error is 1, none is 0")
	}
}
