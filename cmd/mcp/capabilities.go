package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/martinsuchenak/skopos/internal/auth"
	mcplib "github.com/paularlott/mcp"
)

// need is one area a tool requires, read or write.
type need struct {
	area  string
	write bool
}

// toolNeeds names what each tool requires from a capped key (key
// capabilities). A tool missing here is refused to every capped key;
// TestEveryToolHasCapabilityNeeds keeps the map complete.
var toolNeeds = map[string][]need{
	"blackboard_read":   {{auth.AreaBlackboard, false}},
	"blackboard_write":  {{auth.AreaBlackboard, true}},
	"blackboard_delete": {{auth.AreaBlackboard, true}},

	"code_search":       {{auth.AreaCode, false}},
	"code_find":         {{auth.AreaCode, false}},
	"code_symbol":       {{auth.AreaCode, false}},
	"code_outline":      {{auth.AreaCode, false}},
	"code_callers":      {{auth.AreaCode, false}},
	"code_callees":      {{auth.AreaCode, false}},
	"code_call_tree":    {{auth.AreaCode, false}},
	"code_impact":       {{auth.AreaCode, false}},
	"code_dependencies": {{auth.AreaCode, false}},
	"code_cycles":       {{auth.AreaCode, false}},
	"code_dead":         {{auth.AreaCode, false}},
	"code_branch_diff":  {{auth.AreaCode, false}},
	"code_index_status": {{auth.AreaCode, false}},

	"inbox_list":      {{auth.AreaInbox, false}},
	"inbox_read":      {{auth.AreaInbox, false}},
	"inbox_questions": {{auth.AreaInbox, false}},
	"inbox_create":    {{auth.AreaInbox, true}},
	"inbox_update":    {{auth.AreaInbox, true}},
	"inbox_claim":     {{auth.AreaInbox, true}},
	"inbox_complete":  {{auth.AreaInbox, true}},
	"inbox_convert":   {{auth.AreaInbox, true}, {auth.AreaPlans, false}},
	"inbox_discard":   {{auth.AreaInbox, true}},
	"inbox_reopen":    {{auth.AreaInbox, true}},
	"inbox_restore":   {{auth.AreaInbox, true}},

	"plan_read":                   {{auth.AreaPlans, false}},
	"plan_create":                 {{auth.AreaPlans, true}},
	"plan_add_item":               {{auth.AreaPlans, true}},
	"plan_update_item":            {{auth.AreaPlans, true}},
	"plan_archive":                {{auth.AreaPlans, true}},
	"plan_add_dependency":         {{auth.AreaPlans, true}},
	"plan_remove_dependency":      {{auth.AreaPlans, true}},
	"plan_add_plan_dependency":    {{auth.AreaPlans, true}},
	"plan_remove_plan_dependency": {{auth.AreaPlans, true}},

	"report_status": {{auth.AreaStatus, true}},

	// skopos_context returns sessions, blackboard entries, plans and inbox
	// items: it needs a read of each.
	"skopos_context": {{auth.AreaStatus, false}, {auth.AreaBlackboard, false}, {auth.AreaPlans, false}, {auth.AreaInbox, false}},

	"skopos_workspaces": {{auth.AreaWorkspaces, false}},

	// The watch tools answer only a watch run (runWatchTools), about its
	// own item; a run's preset holds neither area, so toolAllowed lets a
	// watch run through by its stage.
	"watch_record":      {{auth.AreaInbox, false}, {auth.AreaRuns, false}},
	"watch_item_record": {{auth.AreaInbox, false}, {auth.AreaRuns, false}},
	// A distil run reads a person's captures through it; only a distil
	// run's token passes (toolAllowed, by its stage).
	"distil_record":      {{auth.AreaStatus, false}, {auth.AreaInbox, false}},
	"watch_run_log":      {{auth.AreaInbox, false}, {auth.AreaRuns, false}},
	"watch_history":      {{auth.AreaInbox, false}, {auth.AreaRuns, false}},
	"workspace_pipeline": {{auth.AreaWorkspaces, false}},
}

// runTools are the tools a run's agent token may call: what a pipeline
// stage needs and nothing more (the worker allowlists the same names for
// the agent CLI — internal/worker/agentmcp.go; TestRunToolsMatchWorker
// keeps the two in step). The run preset's capabilities alone would also
// allow plan_create, plan_archive and the inbox reads.
var runTools = map[string]bool{
	"skopos_context": true, "blackboard_read": true, "blackboard_write": true, "plan_read": true,
	"code_search": true, "code_find": true, "code_symbol": true, "code_outline": true,
	"code_callers": true, "code_callees": true, "code_call_tree": true, "code_impact": true,
	"code_dependencies": true, "code_branch_diff": true, "code_index_status": true,
}

// runImplementTools are added for an implement run: it marks its plan's
// steps (the plans service narrows that to the run's own plan).
var runImplementTools = map[string]bool{"plan_update_item": true}

// toolAllowed reports whether the caller may use tool. Uncapped callers
// (root, internal, keys without capabilities) may use every tool; a run
// principal only its stage's tools.
func toolAllowed(ctx context.Context, tool string) bool {
	p := auth.PrincipalFromContext(ctx)
	if !p.Capped() {
		return true
	}
	if p.Run != nil && p.Run.Stage == "watch" && runWatchTools[tool] {
		return true
	}
	if p.Run != nil && p.Run.Stage == "distil" && tool == "distil_record" {
		return true
	}
	if p.Run != nil && !runTools[tool] && (p.Run.Stage != "implement" || !runImplementTools[tool]) {
		return false
	}
	needs, ok := toolNeeds[tool]
	if !ok {
		return false
	}
	for _, n := range needs {
		if !p.Allows(n.area, n.write) {
			return false
		}
	}
	return true
}

// guardTool wraps a tool's handler with the capability check, so a call
// through tools/call and one through lean mode's execute_tool are refused
// alike.
func guardTool(name string, handler mcplib.ToolHandler) mcplib.ToolHandler {
	return func(ctx context.Context, req *mcplib.ToolRequest) (*mcplib.ToolResponse, error) {
		if !toolAllowed(ctx, name) {
			return nil, mcplib.NewToolErrorInvalidParams("this key's capabilities do not allow " + name)
		}
		return handler(ctx, req)
	}
}

// filterToolsList applies a capped key's capabilities at the protocol level:
// tools/list hides the tools it may not call, and tools/call of one is
// refused before the library validates its arguments (guardTool still
// covers lean mode's execute_tool). Everything else passes through.
func filterToolsList(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !auth.PrincipalFromContext(r.Context()).Capped() {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "reading request body", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		// A batch would slip past the checks below (they read one request):
		// capped keys send one request at a time.
		if t := bytes.TrimSpace(body); len(t) > 0 && t[0] == '[' {
			writeRPCError(w, nil, -32600, "batch requests are not accepted for a key with capabilities; send one request at a time")
			return
		}
		// The method is read on its own, whatever shape params has: a
		// request whose params don't parse (a number where a name belongs)
		// used to skip every check below and get the unfiltered tool list
		// or the full instructions. A body that is not a JSON-RPC object at
		// all is refused: a capped key gets nothing this can't classify.
		var envelope struct {
			ID     any             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(body, &envelope) != nil {
			writeRPCError(w, nil, -32700, "the request is not a JSON-RPC object")
			return
		}
		var params struct {
			Name      string `json:"name"`
			Arguments struct {
				Name string `json:"name"`
			} `json:"arguments"`
		}
		paramsOK := len(envelope.Params) == 0 || json.Unmarshal(envelope.Params, &params) == nil
		if envelope.Method == "tools/call" {
			if !paramsOK {
				writeRPCError(w, envelope.ID, -32602, "tools/call params must name the tool")
				return
			}
			name := params.Name
			// execute_tool's target too: the library validates its
			// arguments before guardTool runs, and those errors would
			// describe a tool the key may not use.
			if name == mcplib.ExecuteToolName {
				name = params.Arguments.Name
			}
			if name != mcplib.ToolSearchName && name != mcplib.ExecuteToolName && !toolAllowed(r.Context(), name) {
				writeRPCError(w, envelope.ID, -32602, "this key's capabilities do not allow "+name)
				return
			}
		}
		if envelope.Method != "tools/list" && envelope.Method != "initialize" {
			next.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, r)
		out := rec.Body.Bytes()
		if rec.Code == http.StatusOK {
			// Fail closed: an answer this can't rewrite (not JSON, another
			// shape) would hand a capped key the full tool list.
			rewrite := filterToolsJSON
			if envelope.Method == "initialize" {
				rewrite = cappedInitializeJSON
			}
			filtered, ok := []byte(nil), false
			if strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
				filtered, ok = rewrite(r.Context(), out)
			}
			if !ok {
				writeRPCError(w, envelope.ID, -32603, "could not limit the "+envelope.Method+" answer to this key's capabilities")
				return
			}
			out = filtered
		}
		for k, v := range rec.Header() {
			if k == "Content-Length" {
				continue
			}
			w.Header()[k] = v
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(out)
	})
}

// filterToolsJSON drops the tools the caller may not use from a tools/list
// JSON-RPC response.
func filterToolsJSON(ctx context.Context, raw []byte) ([]byte, bool) {
	var resp map[string]any
	if json.Unmarshal(raw, &resp) != nil {
		return nil, false
	}
	result, _ := resp["result"].(map[string]any)
	tools, _ := result["tools"].([]any)
	if result == nil || tools == nil {
		return nil, false
	}
	kept := make([]any, 0, len(tools))
	for _, t := range tools {
		tool, _ := t.(map[string]any)
		name, _ := tool["name"].(string)
		// The lean meta-tools stay: tool_search finds, execute_tool's
		// target is checked by guardTool.
		if name == mcplib.ToolSearchName || name == mcplib.ExecuteToolName || toolAllowed(ctx, name) {
			kept = append(kept, t)
		}
	}
	result["tools"] = kept
	out, err := json.Marshal(resp)
	if err != nil {
		return nil, false
	}
	return out, true
}

// cappedInitializeJSON replaces the server instructions in a capped key's
// initialize answer: the full text tells agents to report status, create
// plans and work the inbox, which such a key may not do.
func cappedInitializeJSON(ctx context.Context, raw []byte) ([]byte, bool) {
	var resp map[string]any
	if json.Unmarshal(raw, &resp) != nil {
		return nil, false
	}
	result, _ := resp["result"].(map[string]any)
	if result == nil {
		return nil, false
	}
	result["instructions"] = cappedInstructions(ctx)
	out, err := json.Marshal(resp)
	if err != nil {
		return nil, false
	}
	return out, true
}

// cappedInstructions describes only what the caller's key may use.
func cappedInstructions(ctx context.Context) string {
	can := func(tool string) bool { return toolAllowed(ctx, tool) }
	var b strings.Builder
	b.WriteString("You are connected to **skopos**, shared memory and a code index for AI agents, with a key limited to the tools listed in tools/list. Pass `workspace_id` to every call.\n")
	if can("skopos_context") {
		b.WriteString("\n- Start with `skopos_context` (`workspace_id`, `branch`): recorded knowledge, active plans and sessions in one call.")
	}
	if can("blackboard_read") {
		b.WriteString("\n- `blackboard_read` (`workspace_id`, `branch`): decisions, findings, bugs and debt other agents and people recorded.")
	}
	if can("blackboard_write") {
		b.WriteString("\n- `blackboard_write`: record a decision and why, a bug you found, a non-obvious constraint — scope `branch` (with `branch_name`) or `project`; type decision, finding, warning, bug or debt; always set `author_agent_id`. Be selective.")
	}
	if can("code_search") {
		b.WriteString("\n- Code index (pass `branch`): `code_search` for names, signatures and text (`semantic: true` for meaning), `code_symbol` for exact definitions, `code_callers` / `code_callees` / `code_impact` for the call graph, `code_outline` for a file's definitions, `code_index_status` for which branches are indexed. The index can lag the newest commits; confirm in the files.")
	}
	if can("plan_read") {
		b.WriteString("\n- `plan_read`: a plan and its items (pass `item_id` for one item).")
	}
	if can("plan_update_item") {
		b.WriteString("\n- `plan_update_item`: mark an item `in_progress` or `done` as you work on it.")
	}
	if can("inbox_read") {
		b.WriteString("\n- `inbox_list` / `inbox_read`: captured work items, read only; `inbox_questions`: the questions asked about an item and the answers given.")
	}
	if can("report_status") {
		b.WriteString("\n- `report_status`: checkpoint what you are doing (never `stuck` or `orphaned`).")
	}
	return b.String()
}

// writeRPCError answers with a JSON-RPC error.
func writeRPCError(w http.ResponseWriter, id any, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message},
	})
}
