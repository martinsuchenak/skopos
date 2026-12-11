package cmd

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/martinsuchenak/skopos/internal/captures"
	"github.com/martinsuchenak/skopos/internal/workspace"
	"github.com/paularlott/cli"
)

// skopos capture: the operator's own words in hands-on agent sessions. The
// prompt hook pipes its input to `skopos capture hook`, which sends the
// prompt (and the agent's message it answered) to the server when capture
// is switched on: client.capture = true in the config, or SKOPOS_CAPTURE=1.
// A prompt that starts with #nocapture is never sent.

func init() {
	Register(captureCmd())
}

// noCaptureMark keeps a prompt out of the record.
const noCaptureMark = "#nocapture"

// transcriptTail is how much of a session transcript is read for the
// agent's last message.
const transcriptTail = 512 << 10

// Bounds on what the hook sends: well inside the server's request limit
// (1 MB) and above what it keeps, so the server masks before it cuts.
const (
	hookPromptMax  = 256 << 10
	hookContextMax = 16 << 10
)

func captureClientFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: "server-url", DefaultValue: "http://localhost:8080", Usage: "Skopos server URL", EnvVars: []string{"SKOPOS_SERVER_URL"}, ConfigPath: []string{"client.server_url"}},
		&cli.StringFlag{Name: "api-key", Usage: "Skopos API key", EnvVars: []string{"SKOPOS_API_KEY"}, ConfigPath: []string{"client.api_key"}},
	}
}

func captureCmd() *cli.Command {
	return &cli.Command{
		Name:     "capture",
		Usage:    "Record your own words in hands-on agent sessions (the operator's brain: evidence for preferences you confirm later)",
		Commands: []*cli.Command{captureHookCmd(), captureTranscriptCmd(), captureListCmd(), captureForgetCmd()},
	}
}

func captureHookCmd() *cli.Command {
	return &cli.Command{
		Name:  "hook",
		Usage: "Send the prompt a UserPromptSubmit hook received on stdin, when capture is on (the skopos prompt hook calls this)",
		Flags: append(captureClientFlags(),
			&cli.BoolFlag{Name: "enabled", Usage: "Capture is on (default off)", EnvVars: []string{"SKOPOS_CAPTURE"}, ConfigPath: []string{"client.capture"}},
			&cli.StringFlag{Name: "agent", Usage: "The agent CLI the hook belongs to (claude-code, codex, …)"},
			&cli.IntFlag{Name: "timeout", DefaultValue: 5, Usage: "Seconds to wait for the server"},
		),
		Run: func(ctx context.Context, cmd *cli.Command) error {
			if !cmd.GetBool("enabled") {
				return nil
			}
			raw, err := io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
			if err != nil {
				return err
			}
			in, ok := hookCapture(raw, cmd.GetString("agent"))
			if !ok {
				return nil
			}
			ctx, cancel := context.WithTimeout(ctx, time.Duration(cmd.GetInt("timeout"))*time.Second)
			defer cancel()
			return apiDo(ctx, strings.TrimRight(cmd.GetString("server-url"), "/"), cmd.GetString("api-key"), "cli", "capture", http.MethodPost, "/api/captures", in, nil)
		},
	}
}

// hookCapture builds a capture from a hook's input; ok=false = nothing to
// send (no prompt, or one marked #nocapture).
func hookCapture(raw []byte, agent string) (captures.Input, bool) {
	var h struct {
		SessionID      string `json:"session_id"`
		TranscriptPath string `json:"transcript_path"`
		Cwd            string `json:"cwd"`
		Prompt         string `json:"prompt"`
		UserPrompt     string `json:"user_prompt"`
	}
	if err := json.Unmarshal(raw, &h); err != nil {
		return captures.Input{}, false
	}
	prompt := strings.TrimSpace(h.Prompt)
	if prompt == "" {
		prompt = strings.TrimSpace(h.UserPrompt)
	}
	if prompt == "" || strings.HasPrefix(strings.ToLower(prompt), noCaptureMark) {
		return captures.Input{}, false
	}
	dir := h.Cwd
	if dir == "" {
		dir, _ = os.Getwd()
	}
	in := captures.Input{SessionID: h.SessionID, Agent: agent, Prompt: prompt}
	in.Host, _ = os.Hostname()
	if ws, err := workspace.Resolve(dir); err == nil {
		in.WorkspaceID = ws
	}
	if out, err := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output(); err == nil {
		in.Branch = strings.TrimSpace(string(out))
	}
	if h.TranscriptPath != "" {
		in.Context = lastAgentMessage(h.TranscriptPath)
	}
	if len(in.Prompt) > hookPromptMax {
		in.Prompt = strings.ToValidUTF8(in.Prompt[:hookPromptMax], "")
	}
	if len(in.Context) > hookContextMax {
		in.Context = strings.ToValidUTF8(in.Context[len(in.Context)-hookContextMax:], "")
	}
	return in, true
}

// lastAgentMessage reads the agent's newest text message from a session
// transcript (JSON lines) of Claude Code or codex, "" when there is none.
func lastAgentMessage(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	if st, err := f.Stat(); err == nil && st.Size() > transcriptTail {
		if _, err := f.Seek(st.Size()-transcriptTail, io.SeekStart); err != nil {
			return ""
		}
	}
	last := ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), transcriptTail)
	for sc.Scan() {
		var e struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			// codex: {"type":"response_item","payload":{"type":"message",
			// "role":"assistant","content":[{"type":"output_text",…}]}}
			Payload struct {
				Type    string          `json:"type"`
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		switch {
		case e.Type == "assistant":
		case e.Type == "response_item" && e.Payload.Type == "message" && e.Payload.Role == "assistant":
			e.Message.Content = e.Payload.Content
		default:
			continue
		}
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(e.Message.Content, &parts) != nil {
			var text string
			if json.Unmarshal(e.Message.Content, &text) == nil && strings.TrimSpace(text) != "" {
				last = text
			}
			continue
		}
		var b strings.Builder
		for _, p := range parts {
			if (p.Type == "text" || p.Type == "output_text") && strings.TrimSpace(p.Text) != "" {
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				b.WriteString(p.Text)
			}
		}
		if b.Len() > 0 {
			last = b.String()
		}
	}
	return last
}

func captureTranscriptCmd() *cli.Command {
	return &cli.Command{
		Name:      "transcript",
		Usage:     "Send the prompts of a finished session from its export (opencode export <session> | skopos capture transcript -); each prompt keeps its time and is sent once",
		Arguments: []cli.Argument{&cli.StringArg{Name: "file", Usage: "The session export (JSON from `opencode export`); - reads standard input", Required: true}},
		Flags: append(captureClientFlags(),
			&cli.StringFlag{Name: "workspace", Usage: "The workspace (default: the one the session's folder belongs to)"},
		),
		Run: func(ctx context.Context, cmd *cli.Command) error {
			var raw []byte
			var err error
			if name := cmd.GetStringArg("file"); name == "-" {
				raw, err = io.ReadAll(io.LimitReader(os.Stdin, 64<<20))
			} else {
				raw, err = os.ReadFile(name)
			}
			if err != nil {
				return err
			}
			ins, err := opencodeCaptures(raw)
			if err != nil {
				return err
			}
			if ws := cmd.GetString("workspace"); ws != "" {
				for i := range ins {
					ins[i].WorkspaceID = ws
				}
			}
			server := strings.TrimRight(cmd.GetString("server-url"), "/")
			sent, again, old := 0, 0, 0
			reach := time.Now().Add(-30*24*time.Hour + time.Hour)
			for _, in := range ins {
				if !in.CapturedAt.IsZero() && in.CapturedAt.Before(reach) {
					old++ // no distil reads that far back; the server refuses it
					continue
				}
				err := apiDo(ctx, server, cmd.GetString("api-key"), "cli", "capture", http.MethodPost, "/api/captures", in, nil)
				switch {
				case err == nil:
					sent++
				case strings.Contains(err.Error(), "captured already"):
					again++
				default:
					return fmt.Errorf("after %d sent: %w", sent, err)
				}
			}
			fmt.Printf("%d prompts sent, %d sent before, %d older than 30 days left out\n", sent, again, old)
			return nil
		},
	}
}

// opencodeCaptures reads an `opencode export` document: each prompt the
// person typed (text parts, not ones opencode added itself), with the text
// of the agent's message before it, its time and its message id.
func opencodeCaptures(raw []byte) ([]captures.Input, error) {
	var doc struct {
		Info struct {
			ID        string `json:"id"`
			Directory string `json:"directory"`
		} `json:"info"`
		Messages []struct {
			Info struct {
				ID   string `json:"id"`
				Role string `json:"role"`
				Time struct {
					Created int64 `json:"created"`
				} `json:"time"`
			} `json:"info"`
			Parts []struct {
				Type      string `json:"type"`
				Text      string `json:"text"`
				Synthetic bool   `json:"synthetic"`
			} `json:"parts"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Info.ID == "" {
		return nil, fmt.Errorf("not an opencode session export (opencode export <session>); Claude Code and codex send prompts through their hook")
	}
	var ws, branch string
	if doc.Info.Directory != "" {
		if w, err := workspace.Resolve(doc.Info.Directory); err == nil {
			ws = w
		}
		if out, err := exec.Command("git", "-C", doc.Info.Directory, "rev-parse", "--abbrev-ref", "HEAD").Output(); err == nil {
			branch = strings.TrimSpace(string(out))
		}
	}
	host, _ := os.Hostname()
	var out []captures.Input
	last := ""
	for _, m := range doc.Messages {
		var b strings.Builder
		for _, p := range m.Parts {
			if p.Type == "text" && !p.Synthetic && strings.TrimSpace(p.Text) != "" {
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				b.WriteString(p.Text)
			}
		}
		text := strings.TrimSpace(b.String())
		switch m.Info.Role {
		case "assistant":
			if text != "" {
				last = text
			}
		case "user":
			if text == "" || strings.HasPrefix(strings.ToLower(text), noCaptureMark) {
				continue
			}
			in := captures.Input{WorkspaceID: ws, Branch: branch, SessionID: doc.Info.ID, Agent: "opencode", Host: host,
				Prompt: text, Context: last, SourceID: "opencode:" + m.Info.ID}
			if m.Info.Time.Created > 0 {
				in.CapturedAt = time.UnixMilli(m.Info.Time.Created).UTC()
			}
			if len(in.Prompt) > hookPromptMax {
				in.Prompt = strings.ToValidUTF8(in.Prompt[:hookPromptMax], "")
			}
			if len(in.Context) > hookContextMax {
				in.Context = strings.ToValidUTF8(in.Context[len(in.Context)-hookContextMax:], "")
			}
			out = append(out, in)
		}
	}
	return out, nil
}

func captureListCmd() *cli.Command {
	return &cli.Command{
		Name:  "list",
		Usage: "List your captured prompts, newest first",
		Flags: append(captureClientFlags(),
			&cli.StringFlag{Name: "workspace", Usage: "Only this workspace's"},
			&cli.StringFlag{Name: "since", Usage: "Only since this long ago, e.g. 24h or 7d"},
			&cli.IntFlag{Name: "limit", DefaultValue: 50, Usage: "At most this many (up to 500)"},
			&cli.StringFlag{Name: "person", Usage: "Another person's (root key only)"},
			&cli.BoolFlag{Name: "json", Usage: "Print JSON"},
		),
		Run: func(ctx context.Context, cmd *cli.Command) error {
			q := url.Values{"limit": {strconv.Itoa(cmd.GetInt("limit"))}}
			if ws := strings.TrimSpace(cmd.GetString("workspace")); ws != "" {
				q.Set("workspace_id", ws)
			}
			if p := strings.TrimSpace(cmd.GetString("person")); p != "" {
				q.Set("person", p)
			}
			if s := strings.TrimSpace(cmd.GetString("since")); s != "" {
				d, err := parseAge(s)
				if err != nil {
					return err
				}
				q.Set("since", time.Now().Add(-d).UTC().Format(time.RFC3339))
			}
			var out struct {
				Captures []captures.Capture `json:"captures"`
			}
			if err := apiDo(ctx, strings.TrimRight(cmd.GetString("server-url"), "/"), cmd.GetString("api-key"), "cli", "captures", http.MethodGet, "/api/captures?"+q.Encode(), nil, &out); err != nil {
				return err
			}
			if cmd.GetBool("json") {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(out.Captures)
			}
			if len(out.Captures) == 0 {
				fmt.Println("no captures")
				return nil
			}
			for _, c := range out.Captures {
				where := c.WorkspaceID
				if c.Branch != "" {
					where += "@" + c.Branch
				}
				fmt.Printf("%s  %s  %s  %s\n", c.ID, c.CapturedAt.Local().Format("2006-01-02 15:04"), c.Agent, where)
				fmt.Printf("  %s\n", oneLine(c.Prompt, 200))
			}
			return nil
		},
	}
}

func captureForgetCmd() *cli.Command {
	return &cli.Command{
		Name:  "forget",
		Usage: "Delete one captured prompt (--id) or all of yours (--all)",
		Flags: append(captureClientFlags(),
			&cli.StringFlag{Name: "id", Usage: "The capture to delete"},
			&cli.BoolFlag{Name: "all", Usage: "Delete every capture of yours"},
			&cli.StringFlag{Name: "person", Usage: "With --all: another person's (root key only)"},
		),
		Run: func(ctx context.Context, cmd *cli.Command) error {
			server, key := strings.TrimRight(cmd.GetString("server-url"), "/"), cmd.GetString("api-key")
			id := strings.TrimSpace(cmd.GetString("id"))
			switch {
			case id != "" && cmd.GetBool("all"):
				return fmt.Errorf("give --id or --all, not both")
			case id != "":
				if err := apiDo(ctx, server, key, "cli", "captures", http.MethodDelete, "/api/captures/"+url.PathEscape(id), nil, nil); err != nil {
					return err
				}
				fmt.Printf("deleted %s\n", id)
			case cmd.GetBool("all"):
				path := "/api/captures"
				if p := strings.TrimSpace(cmd.GetString("person")); p != "" {
					path += "?" + url.Values{"person": {p}}.Encode()
				}
				var out struct {
					Deleted int64 `json:"deleted"`
				}
				if err := apiDo(ctx, server, key, "cli", "captures", http.MethodDelete, path, nil, &out); err != nil {
					return err
				}
				fmt.Printf("deleted %d captures\n", out.Deleted)
			default:
				return fmt.Errorf("give --id or --all")
			}
			return nil
		},
	}
}

// parseAge reads a duration that may be in days ("7d").
func parseAge(s string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil || days < 0 {
			return 0, fmt.Errorf("invalid age %q", s)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid age %q (e.g. 24h or 7d)", s)
	}
	return d, nil
}
