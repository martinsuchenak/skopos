package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHookCapture(t *testing.T) {
	dir := t.TempDir()
	transcript := filepath.Join(dir, "t.jsonl")
	lines := []string{
		`{"type":"user","message":{"role":"user","content":"add a test"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"I added it with testify."}]}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash"}]}}`,
		`not json`,
	}
	if err := os.WriteFile(transcript, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hook := func(prompt string) []byte {
		b, _ := json.Marshal(map[string]string{"session_id": "s1", "transcript_path": transcript, "cwd": dir, "prompt": prompt})
		return b
	}
	in, ok := hookCapture(hook("no, the standard library only"), "claude-code")
	if !ok || in.Prompt != "no, the standard library only" || in.SessionID != "s1" || in.Agent != "claude-code" {
		t.Fatalf("capture = %+v, %v", in, ok)
	}
	if in.Context != "I added it with testify." {
		t.Fatalf("context = %q (the newest text message, tool calls passed over)", in.Context)
	}
	for _, skip := range []string{"", "   ", "#nocapture my token is x", "#NoCapture x"} {
		if _, ok := hookCapture(hook(skip), "claude-code"); ok {
			t.Errorf("%q was captured", skip)
		}
	}
	if _, ok := hookCapture([]byte("garbage"), "x"); ok {
		t.Error("unreadable input was captured")
	}
	// The older field name is still read.
	b, _ := json.Marshal(map[string]string{"user_prompt": "always squash", "cwd": dir})
	if in, ok := hookCapture(b, "x"); !ok || in.Prompt != "always squash" || in.Context != "" {
		t.Fatalf("user_prompt = %+v, %v", in, ok)
	}
}

func TestParseAge(t *testing.T) {
	for in, want := range map[string]string{"7d": "168h0m0s", "24h": "24h0m0s", "90m": "1h30m0s"} {
		d, err := parseAge(in)
		if err != nil || d.String() != want {
			t.Errorf("parseAge(%q) = %v, %v", in, d, err)
		}
	}
	if _, err := parseAge("soon"); err == nil {
		t.Error("parseAge(soon) passed")
	}
}

// A codex transcript: the newest assistant message (response_item), event
// lines passed over.
func TestHookCaptureCodex(t *testing.T) {
	dir := t.TempDir()
	transcript := filepath.Join(dir, "rollout.jsonl")
	lines := []string{
		`{"type":"session_meta","payload":{"id":"s"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"I used a global."}]}}`,
		`{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"x"}}`,
	}
	if err := os.WriteFile(transcript, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]string{"session_id": "s", "transcript_path": transcript, "cwd": dir, "prompt": "no globals"})
	in, ok := hookCapture(b, "codex")
	if !ok || in.Context != "I used a global." || in.Agent != "codex" {
		t.Fatalf("capture = %+v, %v", in, ok)
	}
}

// An opencode export: each typed prompt with its time, id and the agent's
// text before it; parts opencode added itself and #nocapture left out.
func TestOpencodeCaptures(t *testing.T) {
	doc := `{"info":{"id":"ses_1","directory":""},"messages":[
	 {"info":{"id":"m1","role":"user","time":{"created":1790000000000}},"parts":[{"type":"text","text":"add a flag"},{"type":"text","text":"file contents","synthetic":true}]},
	 {"info":{"id":"m2","role":"assistant","time":{"created":1790000001000}},"parts":[{"type":"reasoning","text":"think"},{"type":"text","text":"Added --x."}]},
	 {"info":{"id":"m3","role":"user","time":{"created":1790000002000}},"parts":[{"type":"text","text":"no, call it --dry-run"}]},
	 {"info":{"id":"m4","role":"user","time":{"created":1790000003000}},"parts":[{"type":"text","text":"#nocapture secret"}]}]}`
	ins, err := opencodeCaptures([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if len(ins) != 2 || ins[0].Prompt != "add a flag" || ins[1].Context != "Added --x." || ins[1].SourceID != "opencode:m3" ||
		ins[1].SessionID != "ses_1" || ins[1].Agent != "opencode" || ins[1].CapturedAt.UnixMilli() != 1790000002000 {
		t.Fatalf("captures = %+v", ins)
	}
	if _, err := opencodeCaptures([]byte(`{"type":"assistant"}`)); err == nil {
		t.Fatal("not an export was read")
	}
}
