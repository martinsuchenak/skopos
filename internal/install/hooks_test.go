package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hookTestHome builds a fake HOME with a stub skopos + git on PATH so the
// hook scripts run their real logic against controlled outputs.
type hookTestEnv struct {
	home    string
	binDir  string
	project string
}

func newHookEnv(t *testing.T) *hookTestEnv {
	t.Helper()
	env := &hookTestEnv{home: t.TempDir(), binDir: t.TempDir(), project: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(env.home, ".claude", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(env.binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Stub skopos: index status succeeds (in-project); search returns a hit.
	if err := os.WriteFile(filepath.Join(env.binDir, "skopos"), []byte("#!/bin/sh\ncase \"$1\" in\n  index) echo \"main  10 files  20 symbols\"; exit 0;;\n  search) echo '{\"hits\":[{\"name\":\"LoadConfig\",\"qualified\":\"Auth::LoadConfig\",\"kind\":\"func\",\"path\":\"auth.go\",\"line\":42}]}' ; exit 0;;\n  mode) echo \"${SKOPOS_TEST_MODE:-local}\"; exit 0;;\n  *) exit 0;;\nesac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(env.project, ".git", "HEAD"), []byte("ref: refs/heads/feat/x"), 0o644)
	// Prepend stubs to PATH via env when invoking scripts.
	return env
}

func (e *hookTestEnv) runHook(t *testing.T, script, stdin string) string {
	t.Helper()
	// Install the scripts into the fake hooks dir first.
	for name, src := range hookScripts {
		if err := os.WriteFile(filepath.Join(e.home, ".claude", "hooks", name), []byte(src), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runScript(t, e, script, stdin)
	if err != nil {
		t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return out
}

func runScript(t *testing.T, e *hookTestEnv, script, stdin string) (string, error) {
	t.Helper()
	return runWithEnv(t,
		filepath.Join(e.home, ".claude", "hooks", script),
		stdin,
		[]string{"PATH=" + e.binDir + ":" + os.Getenv("PATH"), "HOME=" + e.home, "TMPDIR=" + e.home},
		e.project,
	)
}

func TestHooksSyntaxValid(t *testing.T) {
	for name := range hookScripts {
		if name == "skopos-common.sh" {
			continue
		}
		out, err := runWithEnv(t, "bash -n "+filepath.Join("assets", "hooks", name), "", nil, ".")
		if err != nil {
			t.Errorf("%s: syntax error: %v\n%s", name, err, out)
		}
	}
}

func TestHookSessionEmitsBriefing(t *testing.T) {
	env := newHookEnv(t)
	out := env.runHook(t, "skopos-session.sh", `{}`)
	// Default stub mode is local: guidance must route to the CLI, not MCP.
	if !strings.Contains(out, "Local code index is active") || !strings.Contains(out, "skopos search") || !strings.Contains(out, "main  10 files") {
		t.Fatalf("session briefing missing local-mode content:\n%s", out)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("not valid JSON: %v\n%s", err, out)
	}
}

func TestHookSessionRemoteModeRoutesToMCP(t *testing.T) {
	env := newHookEnv(t)
	if err := os.Setenv("SKOPOS_TEST_MODE", "remote http://127.0.0.1:9999"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Unsetenv("SKOPOS_TEST_MODE") })
	out := env.runHook(t, "skopos-session.sh", `{}`)
	if !strings.Contains(out, "skopos_context") || !strings.Contains(out, "code_search") {
		t.Fatalf("remote session briefing must name MCP tools:\n%s", out)
	}
	if strings.Contains(out, "no MCP tools") {
		t.Fatalf("local wording leaked into remote mode:\n%s", out)
	}
}

func TestHookPromptPrefetchesSymbols(t *testing.T) {
	env := newHookEnv(t)
	out := env.runHook(t, "skopos-prompt.sh", `{"user_prompt":"how does LoadConfig work in the auth flow","num_turns":3}`)
	if !strings.Contains(out, "Relevant symbols") {
		t.Fatalf("expected code pre-fetch:\n%s", out)
	}
}

func TestHookPromptCheckpointEvery10Turns(t *testing.T) {
	env := newHookEnv(t)
	out := env.runHook(t, "skopos-prompt.sh", `{"user_prompt":"please continue with the implementation","num_turns":10}`)
	if !strings.Contains(out, "checkpoint") {
		t.Fatalf("expected checkpoint reminder:\n%s", out)
	}
}

func TestHookPreToolNudgesSymbolGrep(t *testing.T) {
	env := newHookEnv(t)
	out := env.runHook(t, "skopos-pre-tool.sh", `{"tool_name":"Grep","tool_input":{"pattern":"LoadConfig"}}`)
	if !strings.Contains(out, "who-calls") { // CLI wording in local mode
		t.Fatalf("expected grep nudge:\n%s", out)
	}
	// Literal-string greps are legitimately grep's job — no nudge.
	out = env.runHook(t, "skopos-pre-tool.sh", `{"tool_name":"Grep","tool_input":{"pattern":"TODO: fix"}}`)
	if out != "" {
		t.Fatalf("literal grep must not be nudged:\n%s", out)
	}
}

func TestHookPostToolRemindsToRecord(t *testing.T) {
	env := newHookEnv(t)
	out := env.runHook(t, "skopos-post-tool.sh", `{"tool_name":"Edit","tool_input":{"file_path":"/x/svc.go"}}`)
	if !strings.Contains(out, "blackboard_write") {
		t.Fatalf("expected memory reminder:\n%s", out)
	}
}

func TestHookStopExtractsKnowledge(t *testing.T) {
	env := newHookEnv(t)
	out := env.runHook(t, "skopos-stop.sh", `{"num_turns":8}`)
	if !strings.Contains(out, "ARCHITECTURAL DECISIONS") {
		t.Fatalf("expected extraction categories:\n%s", out)
	}
}

func TestHookSilentWhenSkoposUnavailable(t *testing.T) {
	env := newHookEnv(t)
	for name, src := range hookScripts {
		if err := os.WriteFile(filepath.Join(env.home, ".claude", "hooks", name), []byte(src), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Replace the stub with one that fails (not in a skopos project).
	if err := os.WriteFile(filepath.Join(env.binDir, "skopos"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := runWithEnv(t, filepath.Join(env.home, ".claude", "hooks", "skopos-session.sh"), `{}`,
		[]string{"PATH=" + env.binDir + ":" + os.Getenv("PATH"), "HOME=" + env.home, "TMPDIR=" + env.home}, env.project)
	if err != nil {
		t.Fatalf("hook must not fail the agent: %v\n%s", err, out)
	}
	if out != "" {
		t.Fatalf("hook must be silent when unavailable, got:\n%s", out)
	}
}

func TestMergeHookSettingsRegistersAllMatchers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	// Pre-existing foreign hook must survive.
	if err := os.WriteFile(path, []byte(`{"hooks":{"PostToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"/other/hook.sh"}]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var actions []string
	events := []hookEvent{
		{event: "PreToolUse", matcher: "Grep", script: "skopos-pre-tool.sh"},
		{event: "PreToolUse", matcher: "Agent", script: "skopos-pre-tool.sh"},
		{event: "PreToolUse", matcher: "Bash", script: "skopos-pre-tool.sh"},
	}
	if err := mergeHookSettings(path, "/h", events, Options{}, &actions); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	var v struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	var ours []string
	for _, e := range v.Hooks["PreToolUse"] {
		for _, h := range e.Hooks {
			if strings.Contains(h.Command, "skopos-pre-tool.sh") {
				ours = append(ours, e.Matcher)
			}
		}
	}
	if len(ours) != 3 {
		t.Fatalf("expected 3 matcher entries (Grep, Agent, Bash), got %v (all=%+v)", ours, v.Hooks["PreToolUse"])
	}
	// Foreign hook preserved.
	if len(v.Hooks["PostToolUse"]) != 1 || v.Hooks["PostToolUse"][0].Hooks[0].Command != "/other/hook.sh" {
		t.Fatalf("foreign hook lost: %+v", v.Hooks["PostToolUse"])
	}
	// Re-run is a no-op.
	var actions2 []string
	if err := mergeHookSettings(path, "/h", events, Options{}, &actions2); err != nil {
		t.Fatal(err)
	}
	raw2, _ := os.ReadFile(path)
	if string(raw2) != string(raw) {
		t.Fatal("idempotent re-run must not change settings")
	}
}

// Minimal Linux installs have no uuidgen: the session still gets an id, and
// the briefing doesn't claim that reporting is off.
func TestHookSessionIDWithoutUuidgen(t *testing.T) {
	env := newHookEnv(t)
	t.Setenv("SKOPOS_TEST_MODE", "remote http://127.0.0.1:9999")
	// What a missing uuidgen looks like to the pipe: no output, a failure.
	if err := os.WriteFile(filepath.Join(env.binDir, "uuidgen"), []byte("#!/bin/sh\nexit 127\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out := env.runHook(t, "skopos-session.sh", `{}`)
	if !strings.Contains(out, "This session's id is ") || strings.Contains(out, "index-only profile") {
		t.Fatalf("briefing without uuidgen:\n%s", out)
	}
	id, err := os.ReadFile(filepath.Join(env.project, ".skopos-session"))
	if err != nil || len(strings.TrimSpace(string(id))) < 10 {
		t.Fatalf("session file: %q, %v", id, err)
	}
}
