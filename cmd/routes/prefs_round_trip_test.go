package routes

import (
	"strings"
	"testing"
	"time"
)

// Preferences end to end: a person distils their captures by hand, a
// distil run reads them and answers candidates, the server keeps those
// with evidence, the person confirms one for themselves and an approver
// one for the workspace, and the next pipeline run of an item that person
// made carries both with its claim (a worker that says it takes them).
func TestIntegrationPreferences(t *testing.T) {
	sqlDB, baseURL := workerStack(t)
	root := workerClient{base: baseURL, key: "root-secret"}
	const ws = "github.com/globex/api"
	mustDo(t, root.req("POST", "/api/workspaces", `{"id":"`+ws+`"}`), 201)
	alex := workerClient{base: baseURL, key: mint(t, root, `{"name":"alex","person":"alex","workspaces":["`+ws+`"]}`)}
	sam := workerClient{base: baseURL, key: mint(t, root, `{"name":"sam","person":"sam","workspaces":["`+ws+`"],"approver":true}`)}
	leases := map[string]string{}
	worker := workerClient{base: baseURL, key: mint(t, root, `{"name":"worker-1","workspaces":["`+ws+`"]}`), lease: leases}
	mustDo(t, sam.req("PUT", "/api/workspaces/"+escapeWS(ws)+"/pipeline", `{"stages":{"plan":{"members":[{"runner":"claude"}]}},"watch":{"mode":"distil","runner":"claude"}}`), 200)

	// Nothing captured yet: nothing to distil.
	mustDo(t, alex.req("POST", "/api/preferences/distil", `{"workspace_id":"`+ws+`"}`), 400)
	now := time.Now().Add(-time.Hour).UnixMilli()
	for i, p := range []string{"no, keep handlers thin", "again: move that into the service", "write the test first"} {
		if _, err := sqlDB.Exec(`INSERT INTO captures (id, person, key_id, workspace_id, prompt, captured_ms) VALUES (?, 'alex', 'k', ?, ?, ?)`,
			"cap"+string(rune('1'+i)), ws, p, now+int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	mustDo(t, root.req("POST", "/api/preferences/distil", `{"workspace_id":"`+ws+`"}`), 400) // root's own captures: none
	started := mustJSON(t, alex.req("POST", "/api/preferences/distil", `{"workspace_id":"`+ws+`"}`), 201).(map[string]any)
	// A worker whose release does not run the stage is never handed it
	// (it would cancel the run as one it does not know).
	if old := worker.req("POST", "/api/runs/claim", `{"worker_id":"w0","runners":["claude"],"workspaces":["`+ws+`"],"features":["run_brief","run_preferences"]}`); old.code != 204 {
		t.Fatalf("an older worker's claim: %d %s", old.code, old.body)
	}
	run := claim(t, worker, `{"worker_id":"w1","runners":["claude"],"workspaces":["`+ws+`"],"features":["run_brief","run_preferences","run_advisory"]}`)
	if run["id"] != started["run_id"] || run["stage"] != "distil" || run["preferences"] != nil {
		t.Fatalf("the distil run: %v", run)
	}
	// The hidden item is not listed.
	if items := root.req("GET", "/api/inbox?workspace_id="+ws, ""); items.code != 200 || strings.Contains(items.body, "Distil") {
		t.Fatalf("the distil's item is listed: %d %s", items.code, items.body)
	}
	result := `{"summary":"handlers","candidates":[` +
		`{"text":"Keep HTTP handlers thin; logic goes in the service.","scope":"workspace","kind":"practice","evidence":["capture:cap1","capture:cap2"]},` +
		`{"text":"Write the failing test first.","scope":"personal","kind":"process","evidence":["capture:cap3"]},` +
		`{"text":"Invented.","scope":"personal","evidence":["capture:nope"]}]}`
	mustDo(t, worker.reqH("POST", "/api/runs/"+run["id"].(string)+"/report", `{"worker_id":"w1","status":"succeeded","summary":"handlers","watch":`+result+`}`, leases[run["id"].(string)]), 200)

	// The distil is about alex's captures: its run, the run's log and its
	// hidden item are alex's (and root's) alone, not the workspace's
	// approver's, nor another worker key's.
	runID, itemID := run["id"].(string), run["item_id"].(string)
	other := workerClient{base: baseURL, key: mint(t, root, `{"name":"worker-2","workspaces":["`+ws+`"],"worker":true}`)}
	for _, path := range []string{"/api/runs/" + runID, "/api/runs/" + runID + "/log", "/api/inbox/" + itemID, "/api/inbox/" + itemID + "/report"} {
		mustDo(t, sam.req("GET", path, ""), 404)
		mustDo(t, other.req("GET", path, ""), 404)
	}
	mustDo(t, alex.req("GET", "/api/runs/"+runID, ""), 200)
	if listed := sam.req("GET", "/api/runs?item_id="+itemID, ""); listed.code != 200 || strings.Contains(listed.body, runID) {
		t.Fatalf("sam's run list: %d %s", listed.code, listed.body)
	}
	if all := sam.req("GET", "/api/runs", ""); all.code != 200 || strings.Contains(all.body, runID) {
		t.Fatalf("sam's runs: %d %s", all.code, all.body)
	}
	mustDo(t, alex.req("GET", "/api/runs/"+runID, ""), 200)
	mustDo(t, alex.req("GET", "/api/inbox/"+itemID, ""), 200)
	mustDo(t, root.req("GET", "/api/runs/"+runID, ""), 200)

	mine := mustJSON(t, alex.req("GET", "/api/preferences?state=candidate", ""), 200).(map[string]any)["preferences"].([]any)
	if len(mine) != 2 {
		t.Fatalf("alex's candidates: %v", mine)
	}
	ids := map[string]string{}
	for _, p := range mine {
		m := p.(map[string]any)
		ids[m["scope"].(string)] = m["id"].(string)
	}
	// sam sees the workspace one only, and confirms it; alex confirms the
	// personal one, and may not confirm for the workspace.
	if theirs := mustJSON(t, sam.req("GET", "/api/preferences?state=candidate", ""), 200).(map[string]any)["preferences"].([]any); len(theirs) != 1 {
		t.Fatalf("sam's view: %v", theirs)
	}
	mustDo(t, alex.req("POST", "/api/preferences/"+ids["workspace:"+ws]+"/confirm", ""), 403)
	mustDo(t, sam.req("POST", "/api/preferences/"+ids["personal"]+"/confirm", ""), 404)
	mustDo(t, sam.req("POST", "/api/preferences/"+ids["workspace:"+ws]+"/confirm", `{"note":"agreed"}`), 200)
	mustDo(t, alex.req("POST", "/api/preferences/"+ids["personal"]+"/confirm", ""), 200)
	applying := mustJSON(t, alex.req("GET", "/api/preferences/applying?workspace_id="+ws, ""), 200).(map[string]any)["preferences"].([]any)
	if len(applying) != 2 {
		t.Fatalf("what applies to alex: %v", applying)
	}

	// An item alex makes: its plan run carries both, for a worker that
	// takes them; a worker that does not gets the run without them.
	item := mustJSON(t, alex.req("POST", "/api/inbox", `{"workspace_id":"`+ws+`","title":"add an endpoint","author_agent_id":"alex"}`), 201).(map[string]any)
	if item["person"] != "alex" {
		t.Fatalf("the item's person: %v", item)
	}
	mustDo(t, sam.req("POST", "/api/inbox/"+item["id"].(string)+"/queue", ""), 200)
	plan := claim(t, worker, `{"worker_id":"w1","runners":["claude"],"workspaces":["`+ws+`"],"features":["run_brief","run_preferences"]}`)
	pr, _ := plan["preferences"].(map[string]any)
	if plan["stage"] != "plan" || pr == nil || pr["count"] != float64(2) || !strings.Contains(pr["text"].(string), "Write the failing test first.") {
		t.Fatalf("the plan run's preferences: %v", plan)
	}
	var rev string
	_ = sqlDB.QueryRow(`SELECT preferences_rev FROM runs WHERE id = ?`, plan["id"]).Scan(&rev)
	if rev == "" || rev != pr["rev"] {
		t.Fatalf("the run records the revision: %q vs %v", rev, pr["rev"])
	}
	if got := mustJSON(t, root.req("GET", "/api/runs/"+plan["id"].(string), ""), 200).(map[string]any); got["preferences"] != nil {
		t.Fatalf("preferences are in the claim answer only: %v", got)
	}
	// Audited: the distil and both confirms.
	var n int
	_ = sqlDB.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action IN ('preference.distil', 'preference.confirm')`).Scan(&n)
	if n != 3 {
		t.Fatalf("audit entries: %d", n)
	}
}
