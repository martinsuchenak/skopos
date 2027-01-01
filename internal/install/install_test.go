package install

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/martinsuchenak/skopos/internal/srvurl"
)

func TestSetTOMLSectionAppends(t *testing.T) {
	out := setTOMLSection("", "[mcp_servers.skopos]\nenabled = true\nurl = \"x\"\n")
	if !strings.Contains(out, `[mcp_servers.skopos]`) || !strings.Contains(out, `url = "x"`) {
		t.Fatalf("expected appended block, got:\n%s", out)
	}
}

func TestSetTOMLSectionReplacesOnlySkopos(t *testing.T) {
	content := `[other]
foo = 1

[mcp_servers.skopos]
enabled = true
url = "old"

[mcp_servers.skopos.http_headers]
Authorization = "Bearer old"

[more]
bar = 2
`
	block := `[mcp_servers.skopos]
enabled = true
url = "new"

[mcp_servers.skopos.http_headers]
Authorization = "Bearer new"
`
	out := setTOMLSection(content, block)
	if strings.Contains(out, `"old"`) {
		t.Errorf("old value should be replaced:\n%s", out)
	}
	if !strings.Contains(out, `[other]`) || !strings.Contains(out, `foo = 1`) {
		t.Errorf("other table must be preserved:\n%s", out)
	}
	if !strings.Contains(out, `[more]`) || !strings.Contains(out, `bar = 2`) {
		t.Errorf("more table must be preserved:\n%s", out)
	}
	if !strings.Contains(out, `url = "new"`) || !strings.Contains(out, `Bearer new`) {
		t.Errorf("new block missing:\n%s", out)
	}
	// exactly one skopos table header
	if strings.Count(out, "[mcp_servers.skopos]") != 1 {
		t.Errorf("expected exactly one skopos table, got %d", strings.Count(out, "[mcp_servers.skopos]"))
	}
}

func TestSetTOMLSectionMigratesLegacyHeadersSubtable(t *testing.T) {
	// Installs from before the http_headers fix wrote [mcp_servers.skopos.headers];
	// re-running install must replace that subtable, not leave it behind.
	content := `[mcp_servers.skopos]
url = "old"

[mcp_servers.skopos.headers]
Authorization = "Bearer old"
`
	block := `[mcp_servers.skopos]
enabled = true
url = "new"
`
	out := setTOMLSection(content, block)
	if strings.Contains(out, "mcp_servers.skopos.headers") || strings.Contains(out, `"old"`) {
		t.Errorf("legacy headers subtable should be removed:\n%s", out)
	}
}

// ReplaceTOMLSection must treat array tables ([[worker.accounts]]) as part of
// the [worker] section when replacing (worker init re-runs).
func TestReplaceTOMLSectionCoversArrayTables(t *testing.T) {
	content := `[client]
server_url = "https://skopos.example"

[worker]
id = "worker-old"

[[worker.accounts]]
name = "stale"
`
	out := ReplaceTOMLSection(content, "worker", "[worker]\nid = \"worker-new\"\n")
	if strings.Contains(out, "stale") || strings.Contains(out, "worker-old") {
		t.Errorf("old worker section (incl. array tables) must be replaced:\n%s", out)
	}
	if !strings.Contains(out, `[client]`) || !strings.Contains(out, "skopos.example") {
		t.Errorf("client section must be preserved:\n%s", out)
	}
	if !strings.Contains(out, `id = "worker-new"`) || strings.Count(out, "[[worker.") != 0 {
		t.Errorf("new section missing or old array table leaked:\n%s", out)
	}
}

func TestMCEntryShapes(t *testing.T) {
	const url = "http://localhost:8080/mcp"
	claude := mcpEntry("claude-code", url, "k")
	if claude["type"] != "http" || claude["url"] != url {
		t.Errorf("claude-code: %v", claude)
	}
	if h := claude["headers"].(map[string]any)["Authorization"]; h != "Bearer k" {
		t.Errorf("claude-code headers: %v", h)
	}
	gemini := mcpEntry("gemini-cli", url, "k")
	// "url" selects the SSE transport in Gemini CLI; streamable HTTP is "httpUrl".
	if _, ok := gemini["url"]; ok {
		t.Errorf("gemini-cli must not use url: %v", gemini)
	}
	if _, ok := gemini["type"]; ok {
		t.Errorf("gemini-cli has no type key: %v", gemini)
	}
	if gemini["httpUrl"] != url || gemini["trust"] != true {
		t.Errorf("gemini-cli: %v", gemini)
	}
	kiro := mcpEntry("kiro", url, "")
	// Kiro infers remote servers from url alone; a type key is not part of its schema.
	if _, ok := kiro["type"]; ok {
		t.Errorf("kiro must not have type: %v", kiro)
	}
	if kiro["url"] != url {
		t.Errorf("kiro: %v", kiro)
	}
	oc := mcpEntry("opencode", url, "")
	if oc["type"] != "remote" || oc["url"] != url {
		t.Errorf("opencode: %v", oc)
	}
	cp := mcpEntry("github-copilot", url, "")
	if cp["type"] != "http" || cp["url"] != url {
		t.Errorf("github-copilot: %v", cp)
	}
}

func TestMergeJSONFileIdempotentAcrossURLKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	existing := `{"mcpServers":{"skopos":{"httpUrl":"http://localhost:8080/mcp","trust":true}}}`
	if err := os.WriteFile(path, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}
	var actions []string
	entry := mcpEntry("gemini-cli", "http://localhost:8080/mcp", "")
	if err := mergeJSONFile(path, []string{"mcpServers", "skopos"}, entry, Options{}, &actions); err != nil {
		t.Fatalf("merge: %v", err)
	}
	if len(actions) == 0 || !strings.Contains(actions[0], "already up-to-date") {
		t.Fatalf("expected idempotent skip, got %v", actions)
	}
}

func TestMergeJSONFilePreservesAndBacksUp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	orig := []byte(`{"mcpServers":{"other":{"url":"http://x"}},"hooks":{"Stop":[]}}`)
	if err := os.WriteFile(path, orig, 0o644); err != nil {
		t.Fatal(err)
	}

	var actions []string
	entry := map[string]any{"type": "http", "url": "http://localhost:8080/mcp"}
	if err := mergeJSONFile(path, []string{"mcpServers", "skopos"}, entry, Options{}, &actions); err != nil {
		t.Fatalf("merge: %v", err)
	}

	data, _, err := readJSONMap(path)
	if err != nil {
		t.Fatal(err)
	}
	servers, ok := data["mcpServers"].(map[string]any)
	if !ok {
		t.Fatalf("mcpServers missing: %v", data)
	}
	if _, ok := servers["other"]; !ok {
		t.Error("existing 'other' entry should be preserved")
	}
	if _, ok := servers["skopos"]; !ok {
		t.Error("skopos entry should be added")
	}
	if _, err := os.Stat(path + ".skopos.bak"); err != nil {
		t.Error("backup file should exist")
	}

	// Config files can embed the API key: both the file and its backup must be
	// owner-only, including when the file already existed with wider perms.
	for _, p := range []string{path, path + ".skopos.bak"} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s: expected mode 0600, got %o", p, info.Mode().Perm())
		}
	}
}

func TestMergeCodexTOMLEscapesAPIKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	var actions []string
	o := Options{URL: "http://localhost:8080/mcp", APIKey: `ab"cd`}
	if err := mergeCodexTOML(path, o, &actions); err != nil {
		t.Fatalf("merge: %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// A key containing a double quote must be escaped so the TOML stays parseable.
	if !strings.Contains(string(out), `Authorization = "Bearer ab\"cd"`) {
		t.Errorf("expected escaped Authorization header, got:\n%s", out)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("expected mode 0600, got %o", info.Mode().Perm())
	}
}

func TestAppendBlockActionIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "AGENTS.md")
	content := "some existing notes\n"

	var a1, a2 []string
	if err := appendBlockAction(path, content, Options{}, &a1); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(path)
	if err := appendBlockAction(path, content, Options{}, &a2); err != nil {
		t.Fatal(err)
	}
	second, _ := os.ReadFile(path)

	if strings.Count(string(second), "<!-- skopos:begin -->") != 1 {
		t.Errorf("expected exactly one skopos block after second append, got %d", strings.Count(string(second), "<!-- skopos:begin -->"))
	}
	if string(first) != string(second) {
		t.Error("second append should not change the file (idempotent)")
	}
}

func TestAppendBlockActionStripsNestedMarkers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "CLAUDE.md")
	// Content that already carries markers must not be wrapped a second time.
	content := "<!-- skopos:begin -->\ninner text\n<!-- skopos:end -->\n"
	var actions []string
	if err := appendBlockAction(path, content, Options{}, &actions); err != nil {
		t.Fatal(err)
	}
	out, _ := os.ReadFile(path)
	if strings.Count(string(out), "<!-- skopos:begin -->") != 1 || strings.Count(string(out), "<!-- skopos:end -->") != 1 {
		t.Errorf("expected exactly one marker pair, got:\n%s", out)
	}
}

func TestAgentBlockRenders(t *testing.T) {
	for _, agent := range Agents {
		b := renderAgentBlock(agent)
		if strings.Contains(b, "{{") {
			t.Errorf("%s: unresolved placeholder in block:\n%s", agent, b)
		}
		for _, want := range []string{
			"<!-- skopos:version:",
			"Code exploration: pick by question shape",
			"one skopos query before grep",
			"`skopos mode`",
			fmt.Sprintf("agent_type %q", agent),
		} {
			if !strings.Contains(b, want) {
				t.Errorf("%s: block missing %q", agent, want)
			}
		}
		// Markers are owned by appendBlockAction, never the asset itself.
		if strings.Contains(b, "skopos:begin") || strings.Contains(b, "skopos:end") {
			t.Errorf("%s: block must not embed markers", agent)
		}
	}
	claude := renderAgentBlock("claude-code")
	if !strings.Contains(claude, `Skill(skill: "skopos"`) {
		t.Error("claude-code block should reference the exploration skill")
	}
	codex := renderAgentBlock("codex")
	if strings.Contains(codex, `Skill(skill: "skopos"`) {
		t.Error("non-claude block should not reference the Claude skill")
	}
	kiro := renderAgentBlock("kiro")
	// Kiro steering needs frontmatter to be picked up by the IDE.
	if !strings.HasPrefix(kiro, "---\n") || !strings.Contains(kiro, "alwaysApply: true") {
		t.Errorf("kiro steering missing frontmatter:\n%s", kiro[:min(200, len(kiro))])
	}
}

func TestInstallClaudeCodeGlobalLayout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := t.TempDir()
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })

	if _, err := Install(Options{Agent: "claude-code", URL: "http://localhost:8080/mcp", APIKey: "k"}); err != nil {
		t.Fatalf("install: %v", err)
	}

	// MCP entry goes to ~/.claude.json (user scope), not settings.json.
	claudeJSON, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		t.Fatalf("expected %s to be written: %v", filepath.Join(home, ".claude.json"), err)
	}
	data, _, err := readJSONMap(filepath.Join(home, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	entry := getNested(data, []string{"mcpServers", "skopos"})
	if entry == nil || entry["type"] != "http" || entry["url"] != "http://localhost:8080/mcp" {
		t.Fatalf("mcpServers.skopos missing or wrong shape in ~/.claude.json: %s", claudeJSON)
	}

	// settings.json holds hooks only — Claude Code ignores mcpServers there.
	settings, _, err := readJSONMap(filepath.Join(home, ".claude", "settings.json"))
	if err != nil {
		t.Fatalf("settings.json: %v", err)
	}
	if _, ok := settings["mcpServers"]; ok {
		t.Error("settings.json must not carry mcpServers")
	}
	hooks, ok := settings["hooks"].(map[string]any)
	if !ok || len(hooks) == 0 {
		t.Fatalf("hooks missing from settings.json: %v", settings)
	}

	// CLAUDE.md gets exactly one managed block.
	claudeMd, err := os.ReadFile(filepath.Join(home, ".claude", "CLAUDE.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(claudeMd), "<!-- skopos:begin -->") != 1 {
		t.Errorf("expected exactly one block marker, got:\n%s", claudeMd)
	}
	if !strings.Contains(string(claudeMd), "Code exploration: pick by question shape") {
		t.Errorf("CLAUDE.md missing mandatory block:\n%s", claudeMd)
	}

	// Both slash commands ship: /skopos-report and /skopos.
	for _, c := range []string{"skopos-report.md", "skopos.md"} {
		if _, err := os.Stat(filepath.Join(home, ".claude", "commands", c)); err != nil {
			t.Errorf("command %s missing: %v", c, err)
		}
	}
}

func TestInstallCopilotGlobalInstructions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// Copy the global MCP file location decision: instructions go personal-global.
	if _, err := Install(Options{Agent: "github-copilot", URL: "http://localhost:8080/mcp", Scope: "global"}); err != nil {
		t.Fatalf("install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".github", "copilot-instructions.md")); err != nil {
		t.Errorf("personal instructions missing: %v", err)
	}
}

func TestResolveAgents(t *testing.T) {
	got, err := resolveAgents("all")
	if err != nil || len(got) != len(Agents) {
		t.Fatalf("all: got %v err %v", got, err)
	}
	got, err = resolveAgents("kiro")
	if err != nil || len(got) != 1 || got[0] != "kiro" {
		t.Fatalf("kiro: got %v err %v", got, err)
	}
	if _, err := resolveAgents("nope"); err == nil {
		t.Fatal("expected error for unknown agent")
	}
}

func TestInstallDryRunWritesNothing(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	results, err := Install(Options{Agent: "kiro", URL: "http://example/mcp", APIKey: "k", Scope: "project", DryRun: true})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if len(results) != 1 || len(results[0].Actions) == 0 {
		t.Fatalf("expected actions, got %+v", results)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("dry-run should write nothing, got %v", entries)
	}
}

func TestInstallZCodeLayout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := t.TempDir()
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })

	// Pre-existing config with foreign keys — the merge must preserve them.
	cfg := filepath.Join(home, ".zcode", "cli", "config.json")
	_ = os.MkdirAll(filepath.Dir(cfg), 0o755)
	_ = os.WriteFile(cfg, []byte(`{"plugins":{"enabledPlugins":{"x@y":true}},"mcp":{"servers":{"other":{"url":"http://x"}}}}`), 0o644)

	if _, err := Install(Options{Agent: "zcode", URL: "http://localhost:8080/mcp", APIKey: "k"}); err != nil {
		t.Fatalf("install: %v", err)
	}
	data, _, err := readJSONMap(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := data["plugins"]; !ok {
		t.Error("foreign plugins key lost")
	}
	servers := data["mcp"].(map[string]any)["servers"].(map[string]any)
	if _, ok := servers["other"]; !ok {
		t.Error("foreign MCP server lost")
	}
	entry := servers["skopos"].(map[string]any)
	if entry["type"] != "http" || entry["url"] != "http://localhost:8080/mcp" {
		t.Errorf("skopos entry: %v", entry)
	}

	hooks := data["hooks"].(map[string]any)
	if hooks["enabled"] != true {
		t.Error("hooks.enabled must be true (ZCode gates config hooks)")
	}
	events := hooks["events"].(map[string]any)
	pre := events["PreToolUse"].([]any)
	if len(pre) != 3 {
		t.Fatalf("PreToolUse matchers: %d", len(pre))
	}

	for _, c := range []string{"skopos.md", "skopos-report.md"} {
		if _, err := os.Stat(filepath.Join(home, ".zcode", "commands", c)); err != nil {
			t.Errorf("command %s missing: %v", c, err)
		}
	}
	agentsMd, _ := os.ReadFile(filepath.Join(home, ".zcode", "AGENTS.md"))
	if !strings.Contains(string(agentsMd), "Code exploration: pick by question shape") {
		t.Error("AGENTS.md block missing")
	}
	if _, err := os.Stat(filepath.Join(home, ".zcode", "hooks", "skopos-session.sh")); err != nil {
		t.Errorf("hook script missing: %v", err)
	}

	// Idempotent re-run: no duplicate registrations.
	var results []Result
	results, err = Install(Options{Agent: "zcode", URL: "http://localhost:8080/mcp", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	data2, _, _ := readJSONMap(cfg)
	pre2 := data2["hooks"].(map[string]any)["events"].(map[string]any)["PreToolUse"].([]any)
	if len(pre2) != 3 {
		t.Fatalf("re-run added duplicates: %d", len(pre2))
	}
	_ = results
}

// A srv+ server URL: agent configs get it resolved (agents can't look SRV
// up); the skopos client config keeps srv+ (the CLI resolves it itself).
func TestInstallSRVURL(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := t.TempDir()
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	defer srvurl.SetLookup(func(_ context.Context, name string) ([]*net.SRV, error) {
		return []*net.SRV{{Target: "127.0.0.1.", Port: 24680}}, nil
	})()

	if _, err := Install(Options{Agent: "zcode", URL: "srv+http://skopos.service.consul/mcp", APIKey: "k", Workflow: "remote"}); err != nil {
		t.Fatalf("install: %v", err)
	}
	data, _, err := readJSONMap(filepath.Join(home, ".zcode", "cli", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	entry := data["mcp"].(map[string]any)["servers"].(map[string]any)["skopos"].(map[string]any)
	if entry["url"] != "http://127.0.0.1:24680/mcp" {
		t.Errorf("agent entry url: %v", entry["url"])
	}
	client, _ := os.ReadFile(filepath.Join(home, ".config", "skopos", "skopos-config.toml"))
	if !strings.Contains(string(client), `server_url = "srv+http://skopos.service.consul"`) {
		t.Errorf("client config: %s", client)
	}
}

// codex gets the capture hook: the script under ~/.codex/hooks and one
// UserPromptSubmit entry in config.toml, not added twice.
func TestInstallCodexCaptureHook(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := t.TempDir()
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	for range 2 {
		if _, err := Install(Options{Agent: "codex", URL: "http://localhost:8080/mcp", APIKey: "k"}); err != nil {
			t.Fatalf("install: %v", err)
		}
	}
	script := filepath.Join(home, ".codex", "hooks", "skopos-capture.sh")
	if st, err := os.Stat(script); err != nil || st.Mode()&0o100 == 0 {
		t.Fatalf("script: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if n := strings.Count(string(raw), "[[hooks.UserPromptSubmit]]"); n != 1 || !strings.Contains(string(raw), script) || !strings.Contains(string(raw), "[mcp_servers.skopos]") {
		t.Fatalf("config.toml (%d entries):\n%s", n, raw)
	}
}

// A plain `skopos install` connects the whole client side: the hooks and the
// CLI use the server that the MCP entry points at. (They used to resolve to
// local mode, and the session hook told the agent there was no server.)
func TestInstallConnectsClientByDefault(t *testing.T) {
	const local = "http://localhost:8080"
	installed := func(t *testing.T, o Options) (config, common, actions string) {
		t.Helper()
		o.Agent = "claude-code"
		results, err := Install(o)
		if err != nil {
			t.Fatalf("install: %v", err)
		}
		home := os.Getenv("HOME")
		c, _ := os.ReadFile(filepath.Join(home, ".config", "skopos", "skopos-config.toml"))
		h, _ := os.ReadFile(filepath.Join(home, ".claude", "hooks", "skopos-common.sh"))
		return string(c), string(h), strings.Join(results[0].Actions, "\n")
	}
	fresh := func(t *testing.T, config string) {
		t.Helper()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Chdir(t.TempDir())
		if config != "" {
			if err := os.MkdirAll(filepath.Join(home, ".config", "skopos"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, ".config", "skopos", "skopos-config.toml"), []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	t.Run("new machine", func(t *testing.T) {
		fresh(t, "")
		config, common, _ := installed(t, Options{})
		if !strings.Contains(config, `server_url = "`+local+`"`) {
			t.Errorf("client config: %q", config)
		}
		if strings.Contains(common, "export SKOPOS_API_KEY") {
			t.Error("no key was given: none may be baked in, an empty one would hide the config's")
		}
	})
	t.Run("with a key", func(t *testing.T) {
		fresh(t, "")
		config, common, _ := installed(t, Options{URL: "https://s.example.com/mcp", APIKey: "k1"})
		if !strings.Contains(config, `api_key = "k1"`) || !strings.Contains(common, `export SKOPOS_API_KEY="k1"`) {
			t.Errorf("config %q, hooks have the key: %v", config, strings.Contains(common, "k1"))
		}
	})
	t.Run("another server is configured", func(t *testing.T) {
		before := "[client]\nserver_url = 'https://s.example.com' # ours\napi_key = \"k\"\n"
		fresh(t, before)
		config, _, actions := installed(t, Options{})
		if config != before || !strings.Contains(actions, "client config kept") {
			t.Errorf("config %q\nactions %s", config, actions)
		}
		config, _, _ = installed(t, Options{Workflow: "remote"})
		if !strings.Contains(config, local) || strings.Contains(config, "s.example.com") {
			t.Errorf("--workflow remote switches: %q", config)
		}
	})
	t.Run("this server is configured, no key given", func(t *testing.T) {
		before := "[client]\nserver_url = \"" + local + "/\"\napi_key = \"k\"\ncapture = true\n"
		fresh(t, before)
		if config, _, _ := installed(t, Options{}); config != before {
			t.Errorf("the config, with its key, must stay: %q", config)
		}
		config, _, _ := installed(t, Options{APIKey: "k2"})
		if !strings.Contains(config, `"k2"`) || !strings.Contains(config, "capture = true") {
			t.Errorf("a new key replaces the old one and nothing else: %q", config)
		}
	})
	t.Run("nothing written", func(t *testing.T) {
		for name, o := range map[string]Options{
			"local":   {Workflow: "local"},
			"project": {Scope: "project"},
			"dry run": {DryRun: true},
		} {
			fresh(t, "")
			if config, _, _ := installed(t, o); config != "" {
				t.Errorf("%s: wrote a client config: %q", name, config)
			}
		}
	})
	t.Run("local after a default install", func(t *testing.T) {
		fresh(t, "")
		installed(t, Options{APIKey: "k1"})
		config, common, actions := installed(t, Options{Workflow: "local"})
		if strings.Contains(config, "server_url") || strings.Contains(config, "k1") || strings.Contains(common, "k1") {
			t.Errorf("still connected: config %q", config)
		}
		if !strings.Contains(actions, "local mode") {
			t.Errorf("actions: %s", actions)
		}
		// Another server's connection is not this install's to remove.
		before := "[client]\nserver_url = \"https://s.example.com\"\n"
		fresh(t, before)
		config, _, actions = installed(t, Options{Workflow: "local"})
		if config != before || !strings.Contains(actions, "still in remote mode") {
			t.Errorf("config %q\nactions %s", config, actions)
		}
	})
	t.Run("installing again changes nothing", func(t *testing.T) {
		fresh(t, "")
		first, hooks, _ := installed(t, Options{APIKey: "k1"})
		again, hooksAgain, _ := installed(t, Options{APIKey: "k1"})
		if first != again || hooks != hooksAgain {
			t.Errorf("config %q, then %q; hooks equal: %v", first, again, hooks == hooksAgain)
		}
	})
	t.Run("unknown workflow", func(t *testing.T) {
		fresh(t, "")
		if _, err := Install(Options{Agent: "claude-code", Workflow: "remot"}); err == nil {
			t.Error("a misspelt workflow is refused")
		}
		if left, _ := os.ReadDir(os.Getenv("HOME")); len(left) != 0 {
			t.Errorf("refused after writing %v", left)
		}
	})
}

func TestInstallWarnsWithoutJq(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	t.Setenv("PATH", t.TempDir())
	results, err := Install(Options{Agent: "claude-code"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(results[0].Actions, "\n"), "jq isn't on your PATH") {
		t.Errorf("actions: %v", results[0].Actions)
	}
}
