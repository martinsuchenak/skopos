package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/martinsuchenak/skopos/internal/apikeys"
	"github.com/paularlott/cli"
)

func init() {
	Register(keyCmd())
	Register(whoamiCmd())
}

func keyCmd() *cli.Command {
	return &cli.Command{
		Name:  "key",
		Usage: "Manage scoped API keys (requires the root key)",
		Commands: []*cli.Command{
			keyCreateCmd(),
			keyListCmd(),
			keyEditCmd(),
			keyRevokeCmd(),
			keyDeleteCmd(),
			keyGenerateRootCmd(),
			keyWhoCanCmd(),
		},
	}
}

// keyID is the command's <id> argument. The library refuses a missing one;
// this refuses one that is only spaces (an unset shell variable in quotes).
func keyID(cmd *cli.Command) (string, error) {
	id := strings.TrimSpace(cmd.GetStringArg("id"))
	if id == "" {
		return "", fmt.Errorf("the key's id is empty")
	}
	return id, nil
}

func keyClientFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: "server-url", DefaultValue: "http://localhost:8080", Usage: "Skopos server URL", EnvVars: []string{"SKOPOS_SERVER_URL"}, ConfigPath: []string{"client.server_url"}},
		&cli.StringFlag{Name: "api-key", Usage: "Skopos API key (root key for management)", EnvVars: []string{"SKOPOS_API_KEY"}, ConfigPath: []string{"client.api_key"}},
	}
}

func keyCreateCmd() *cli.Command {
	return &cli.Command{
		Name:  "create",
		Usage: "Create a scoped API key; the secret is printed once",
		Flags: append(keyClientFlags(),
			&cli.StringFlag{Name: "name", Usage: "Key name (e.g. ci, zcode-laptop)"},
			&cli.StringSliceFlag{Name: "workspace", Usage: "Workspace ID the key can access (repeat or comma-separate)"},
			&cli.StringSliceFlag{Name: "group", Usage: "Workspace group name or id the key holds (repeat or comma-separate)"},
			&cli.BoolFlag{Name: "all-workspaces", Usage: "Grant access to every workspace"},
			&cli.BoolFlag{Name: "approver", Usage: "Grant the approver permission (human-only workflow actions; never for agent or worker keys)"},
			&cli.BoolFlag{Name: "delegate", Usage: "Let the key name the person it acts for (X-Skopos-On-Behalf-Of; an integration recording people's decisions)"},
			&cli.BoolFlag{Name: "admin", Usage: "Grant the admin permission (change policy and configuration within the key's scope; never for agent or worker keys)"},
			&cli.BoolFlag{Name: "worker", Usage: "A pipeline worker's key: the only kind that is given the credentials the server holds for runs (a workspace's MCP servers). Not with --approver or --admin"},
			&cli.StringFlag{Name: "person", Usage: "Who the key belongs to: the person its captured prompts are recorded under (skopos capture)"},
			&cli.StringFlag{Name: "preset", Usage: "Limit the key to a capability preset (agent: MCP only — code read, blackboard and plans write; integration: REST — inbox write, plans and runs read)"},
			&cli.StringSliceFlag{Name: "capability", Usage: "Limit the key to these capabilities (rest, mcp, <area>:read|write; repeat or comma-separate); none = full access"},
		),
		Run: func(ctx context.Context, cmd *cli.Command) error {
			name := strings.TrimSpace(cmd.GetString("name"))
			if name == "" {
				return fmt.Errorf("--name is required")
			}
			workspaces := cmd.GetStringSlice("workspace")
			groups := cmd.GetStringSlice("group")
			all := cmd.GetBool("all-workspaces")
			if !all && len(workspaces) == 0 && len(groups) == 0 {
				return fmt.Errorf("pass --workspace <id>, --group <name>, or --all-workspaces")
			}
			if all {
				workspaces = []string{"*"}
			}
			body := map[string]any{"name": name, "workspaces": workspaces, "approver": cmd.GetBool("approver"), "delegate": cmd.GetBool("delegate"), "admin": cmd.GetBool("admin"), "worker": cmd.GetBool("worker")}
			if len(groups) > 0 {
				body["groups"] = groups
			}
			if person := strings.TrimSpace(cmd.GetString("person")); person != "" {
				body["person"] = person
			}
			if preset := strings.TrimSpace(cmd.GetString("preset")); preset != "" {
				body["preset"] = preset
			}
			if caps := cmd.GetStringSlice("capability"); len(caps) > 0 {
				body["capabilities"] = caps
			}
			var result apikeys.CreateResult
			if err := keysCall(ctx, cmd, http.MethodPost, "/api/keys", body, &result); err != nil {
				return err
			}
			fmt.Println("API key created — store it now, it is shown only once:")
			fmt.Printf("  %s\n", result.Secret)
			label := scopeLabel(result.Key) + permissionsLabel(result.Key.Approver, result.Key.Delegate, result.Key.Admin, result.Key.Worker) + personLabel(result.Key.Person)
			fmt.Printf("  id: %s  name: %s  scope: %s\n", result.Key.ID, result.Key.Name, label)
			if len(result.Key.Groups) > 0 {
				fmt.Printf("  groups: %s\n", strings.Join(result.Key.Groups, ", "))
			}
			fmt.Printf("  capabilities: %s\n", capabilitiesLabel(result.Key.Capabilities))
			return nil
		},
	}
}

func keyListCmd() *cli.Command {
	return &cli.Command{
		Name:  "list",
		Usage: "List API keys (including revoked)",
		Flags: keyClientFlags(),
		Run: func(ctx context.Context, cmd *cli.Command) error {
			var keys []apikeys.Key
			if err := keysCall(ctx, cmd, http.MethodGet, "/api/keys", nil, &keys); err != nil {
				return err
			}
			if len(keys) == 0 {
				fmt.Println("no API keys")
				return nil
			}
			for _, k := range keys {
				status := ""
				if k.RevokedAt != nil {
					status = "  [revoked]"
				}
				caps := ""
				if k.Capabilities != nil {
					caps = "  [" + capabilitiesLabel(k.Capabilities) + "]"
				}
				fmt.Printf("%s  %-20s %-17s %s%s%s%s%s\n", k.ID, k.Name, k.Prefix, scopeLabel(k), permissionsLabel(k.Approver, k.Delegate, k.Admin, k.Worker), personLabel(k.Person), caps, status)
			}
			return nil
		},
	}
}

func keyRevokeCmd() *cli.Command {
	return &cli.Command{
		Name:      "revoke",
		Usage:     "Revoke an API key by id",
		Flags:     keyClientFlags(),
		Arguments: []cli.Argument{&cli.StringArg{Name: "id", Usage: "The key's id (skopos key list shows it)", Required: true}},
		Run: func(ctx context.Context, cmd *cli.Command) error {
			id, err := keyID(cmd)
			if err != nil {
				return err
			}
			if err := keysCall(ctx, cmd, http.MethodDelete, "/api/keys/"+id, nil, nil); err != nil {
				return err
			}
			fmt.Println("revoked")
			return nil
		},
	}
}

func whoamiCmd() *cli.Command {
	return &cli.Command{
		Name:  "whoami",
		Usage: "Show what the configured credential can access",
		Flags: keyClientFlags(),
		Run: func(ctx context.Context, cmd *cli.Command) error {
			var who struct {
				Root bool `json:"root"`
				Key  *struct {
					ID            string   `json:"id"`
					Name          string   `json:"name"`
					AllWorkspaces bool     `json:"all_workspaces"`
					Approver      bool     `json:"approver"`
					Delegate      bool     `json:"delegate"`
					Admin         bool     `json:"admin"`
					Worker        bool     `json:"worker"`
					Workspaces    []string `json:"workspaces"`
					Capabilities  []string `json:"capabilities"`
				} `json:"key"`
				Groups []struct {
					ID       string   `json:"id"`
					Name     string   `json:"name"`
					Members  []string `json:"members"`
					Patterns []string `json:"patterns"`
				} `json:"groups"`
				Workspaces []struct {
					ID   string `json:"id"`
					Name string `json:"name"`
					Via  string `json:"via"`
				} `json:"workspaces"`
			}
			if err := keysCall(ctx, cmd, http.MethodGet, "/api/whoami", nil, &who); err != nil {
				return err
			}
			if who.Root {
				fmt.Println("root key — full access")
			} else if who.Key != nil {
				label := scopeLabelKey(who.Key.AllWorkspaces, who.Key.Workspaces) + permissionsLabel(who.Key.Approver, who.Key.Delegate, who.Key.Admin, who.Key.Worker)
				fmt.Printf("key %s (%s) — scope: %s\n", who.Key.ID, who.Key.Name, label)
				fmt.Printf("  capabilities: %s\n", capabilitiesLabel(who.Key.Capabilities))
			}
			for _, g := range who.Groups {
				fmt.Printf("  group: %s", g.Name)
				if len(g.Members) > 0 {
					fmt.Printf("  members: %s", strings.Join(g.Members, ", "))
				}
				if len(g.Patterns) > 0 {
					fmt.Printf("  patterns: %s", strings.Join(g.Patterns, ", "))
				}
				fmt.Println()
			}
			for _, ws := range who.Workspaces {
				name := ws.Name
				line := ws.ID
				if name != "" && name != ws.ID {
					line = fmt.Sprintf("%s (%s)", ws.ID, name)
				}
				if ws.Via != "" {
					line += " — via " + ws.Via
				}
				fmt.Printf("  workspace: %s\n", line)
			}
			return nil
		},
	}
}

func keyEditCmd() *cli.Command {
	return &cli.Command{
		Name:      "edit",
		Usage:     "Change a key's name, scope, permissions or capabilities (only what is given changes)",
		Arguments: []cli.Argument{&cli.StringArg{Name: "id", Usage: "The key's id (skopos key list shows it)", Required: true}},
		Flags: append(keyClientFlags(),
			&cli.StringFlag{Name: "name", Usage: "New key name"},
			&cli.StringSliceFlag{Name: "workspace", Usage: "Workspace IDs the key can access (repeat or comma-separate; replaces the current list)"},
			&cli.StringSliceFlag{Name: "group", Usage: "Workspace group names or ids the key holds (replaces the current list)"},
			&cli.BoolFlag{Name: "clear-groups", Usage: "Remove the key from every group"},
			&cli.BoolFlag{Name: "all-workspaces", Usage: "Grant access to every workspace (replaces the list)"},
			&cli.BoolFlag{Name: "approver", Usage: "Grant the approver permission"},
			&cli.BoolFlag{Name: "no-approver", Usage: "Remove the approver permission"},
			&cli.BoolFlag{Name: "delegate", Usage: "Grant the delegate permission (the key may name the person it acts for)"},
			&cli.BoolFlag{Name: "no-delegate", Usage: "Remove the delegate permission"},
			&cli.BoolFlag{Name: "admin", Usage: "Grant the admin permission (change policy and configuration within the key's scope)"},
			&cli.BoolFlag{Name: "no-admin", Usage: "Remove the admin permission"},
			&cli.BoolFlag{Name: "worker", Usage: "Make it a worker key (given the credentials the server holds for runs; not with approver or admin)"},
			&cli.BoolFlag{Name: "no-worker", Usage: "Make it an ordinary key again"},
			&cli.StringFlag{Name: "person", Usage: "Who the key belongs to (- = no one)"},
			&cli.StringFlag{Name: "preset", Usage: "Set the key's capabilities to a preset (joined with --capability)"},
			&cli.StringSliceFlag{Name: "capability", Usage: "Set the key's capabilities (replaces the current list)"},
			&cli.BoolFlag{Name: "full-access", Usage: "Remove every capability limit"},
		),
		Run: func(ctx context.Context, cmd *cli.Command) error {
			id, err := keyID(cmd)
			if err != nil {
				return err
			}
			body := map[string]any{}
			if name := strings.TrimSpace(cmd.GetString("name")); name != "" {
				body["name"] = name
			}
			if cmd.GetBool("all-workspaces") {
				body["workspaces"] = []string{"*"}
			} else if workspaces := cmd.GetStringSlice("workspace"); len(workspaces) > 0 {
				body["workspaces"] = workspaces
			}
			switch {
			case cmd.GetBool("clear-groups"):
				body["groups"] = []string{}
			case len(cmd.GetStringSlice("group")) > 0:
				body["groups"] = cmd.GetStringSlice("group")
			}
			switch {
			case cmd.GetBool("no-approver"):
				body["approver"] = false
			case cmd.GetBool("approver"):
				body["approver"] = true
			}
			switch {
			case cmd.GetBool("no-delegate"):
				body["delegate"] = false
			case cmd.GetBool("delegate"):
				body["delegate"] = true
			}
			switch {
			case cmd.GetBool("no-admin"):
				body["admin"] = false
			case cmd.GetBool("admin"):
				body["admin"] = true
			}
			switch {
			case cmd.GetBool("no-worker"):
				body["worker"] = false
			case cmd.GetBool("worker"):
				body["worker"] = true
			}
			switch person := strings.TrimSpace(cmd.GetString("person")); person {
			case "":
			case "-":
				body["person"] = ""
			default:
				body["person"] = person
			}
			switch {
			case cmd.GetBool("full-access"):
				body["capabilities"] = []string{}
			default:
				if caps := cmd.GetStringSlice("capability"); len(caps) > 0 {
					body["capabilities"] = caps
				}
				if preset := strings.TrimSpace(cmd.GetString("preset")); preset != "" {
					body["preset"] = preset
				}
			}
			if len(body) == 0 {
				return fmt.Errorf("nothing to edit: pass --name, --workspace, --group, --approver, --delegate, --admin, --worker, --person, --all-workspaces, --preset, --capability or --full-access")
			}
			var key apikeys.Key
			if err := keysCall(ctx, cmd, http.MethodPatch, "/api/keys/"+id, body, &key); err != nil {
				return err
			}
			label := scopeLabel(key) + permissionsLabel(key.Approver, key.Delegate, key.Admin, key.Worker) + personLabel(key.Person)
			fmt.Printf("updated %s  name: %s  scope: %s\n", key.ID, key.Name, label)
			if len(key.Groups) > 0 {
				fmt.Printf("  groups: %s\n", strings.Join(key.Groups, ", "))
			}
			fmt.Printf("  capabilities: %s\n", capabilitiesLabel(key.Capabilities))
			return nil
		},
	}
}

func keyDeleteCmd() *cli.Command {
	return &cli.Command{
		Name:  "delete",
		Usage: "Hard-delete a key (row and scope; usually an old revoked key — use revoke for active keys)",
		Flags: append(keyClientFlags(),
			&cli.BoolFlag{Name: "force", Usage: "Hard-delete even an active key without revoking first"},
		),
		Arguments: []cli.Argument{&cli.StringArg{Name: "id", Usage: "The key's id (skopos key list shows it)", Required: true}},
		Run: func(ctx context.Context, cmd *cli.Command) error {
			id, err := keyID(cmd)
			if err != nil {
				return err
			}
			path := "/api/keys/" + id + "?hard=true"
			if !cmd.GetBool("force") {
				// Without --force, refuse active keys: revoking first
				// terminates their SSE streams and keeps the audit trail
				// until the operator deliberately removes it.
				var keys []apikeys.Key
				if err := keysCall(ctx, cmd, http.MethodGet, "/api/keys", nil, &keys); err == nil {
					for _, k := range keys {
						if k.ID == id && k.RevokedAt == nil {
							return fmt.Errorf("key %s is still active — revoke it first (skopos key revoke) or pass --force", k.ID)
						}
					}
				}
			}
			if err := keysCall(ctx, cmd, http.MethodDelete, path, nil, nil); err != nil {
				return err
			}
			fmt.Println("deleted")
			return nil
		},
	}
}

func keyGenerateRootCmd() *cli.Command {
	return &cli.Command{
		Name:  "generate-root",
		Usage: "Generate a strong root key for the server configuration (offline; nothing is sent anywhere)",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "quiet", Usage: "Print only the key itself (for scripting)"},
		},
		Run: func(_ context.Context, cmd *cli.Command) error {
			secret, err := apikeys.GenerateSecret()
			if err != nil {
				return err
			}
			if cmd.GetBool("quiet") {
				fmt.Println(secret)
				return nil
			}
			fmt.Println("Generated root key (256 bits) — set it as the server's root credential:")
			fmt.Println()
			fmt.Printf("  %s\n", secret)
			fmt.Println()
			fmt.Println("Where to configure it on the server:")
			fmt.Println("  skopos-config.toml [auth] api_key = \"...\"   (or the SKOPOS_API_KEY env var)")
			fmt.Println()
			fmt.Println("Rotation notes:")
			fmt.Println("  - the previous root key stops working as soon as the server restarts with the new one")
			fmt.Println("  - update every client (skopos install --api-key, [client] api_key) afterwards")
			fmt.Println("  - prefer minting scoped keys per agent (skopos key create) instead of sharing the root")
			fmt.Println("  - the old root key cannot be recovered or re-derived — store this one now")
			return nil
		},
	}
}

func scopeLabel(k apikeys.Key) string {
	return scopeLabelKey(k.AllWorkspaces, k.Workspaces)
}

func scopeLabelKey(all bool, workspaces []string) string {
	if all {
		return "* (all workspaces)"
	}
	return strings.Join(workspaces, ", ")
}

// keysCall performs an authenticated API-keys HTTP call for a parsed command.
func keysCall(ctx context.Context, cmd *cli.Command, method, path string, body any, out any) error {
	return keysDo(ctx, strings.TrimRight(cmd.GetString("server-url"), "/"), cmd.GetString("api-key"), method, path, body, out)
}

// keysDo performs the HTTP call, decoding into out when non-nil.
func keysDo(ctx context.Context, serverURL, apiKey, method, path string, body any, out any) error {
	return apiDo(ctx, serverURL, apiKey, "", "api keys", method, path, body, out)
}

// apiDo is the CLI's REST call: via names the surface for the audit log
// ("" = none), what labels errors.
func apiDo(ctx context.Context, serverURL, apiKey, via, what, method, path string, body any, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return fmt.Errorf("encoding request: %w", err)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, serverURL+path, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if via != "" {
		req.Header.Set("X-Skopos-Via", via)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("contacting server: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s", apiErrorMessage(what, resp))
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return fmt.Errorf("decoding response: %w", err)
		}
	}
	return nil
}

// capabilitiesLabel renders a key's capabilities ("full access" when it has
// none).
func capabilitiesLabel(caps []string) string {
	if caps == nil {
		return "full access"
	}
	if len(caps) == 0 {
		return "none"
	}
	return strings.Join(caps, ", ")
}

// personLabel names who a key belongs to ("" when no one).
func personLabel(person string) string {
	if person == "" {
		return ""
	}
	return "  [person " + person + "]"
}

// permissionsLabel marks a key's workflow permissions in listings.
func permissionsLabel(approver, delegate, admin, worker bool) string {
	out := ""
	if worker {
		out += "  [worker]"
	}
	if approver {
		out += "  [approver]"
	}
	if delegate {
		out += "  [delegate]"
	}
	if admin {
		out += "  [admin]"
	}
	return out
}
