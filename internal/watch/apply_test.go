package watch

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/confrev"
	"github.com/martinsuchenak/skopos/internal/dbtime"
	"github.com/martinsuchenak/skopos/internal/inbox"
	"github.com/martinsuchenak/skopos/internal/pipeline"
	"github.com/martinsuchenak/skopos/internal/repoprobe"
	"github.com/martinsuchenak/skopos/internal/runs"
	"github.com/martinsuchenak/skopos/internal/wsconfig"
)

func TestValueIsCheckedWhenRecorded(t *testing.T) {
	conn := testDB(t)
	res := Result{Proposals: []Proposal{
		{Target: "config", Name: "checks", Change: "run the tests", Value: json.RawMessage(`{"kits":["go"],"checks":["go test ./..."]}`)},
		{Target: "config", Name: "check_timeout", Change: "longer", Value: json.RawMessage(`{"check_timeout":"soon"}`)},
		{Target: "pipeline", Name: "watch", Change: "off", Value: json.RawMessage(`{"stages":{"review":{"members":[{"runner":"codex"}]}}}`)},
		{Target: "pipeline", Name: "review", Change: "x", Value: json.RawMessage(`{"watch":{"mode":"off"}}`)},
		{Target: "brief", Name: "security", Change: "tighter", Value: json.RawMessage(`"{\"text\":\"Look at auth first.\"}"`)},
		{Target: "repository", Name: "AGENTS.md", Change: "a line", Value: json.RawMessage(`{"x":1}`)},
		{Target: "config", Name: "checks", Change: "c", Value: json.RawMessage(`{"checks":["a"]}`), Base: json.RawMessage(`{"checks":["b"]}`)},
	}}
	obs, props := check(context.Background(), conn, "ws", res)
	if len(props) != 7 {
		t.Fatalf("every proposal is kept, the bad values left out: %d %+v", len(props), obs)
	}
	if props[0].Name != "checks,kits" || !strings.Contains(string(props[0].Value), `"kits":["go"]`) {
		t.Fatalf("a config value names what it sets: %+v", props[0])
	}
	if props[1].Value != nil || props[3].Value != nil || props[5].Value != nil {
		t.Fatalf("refused values are left out: %s | %s | %s", props[1].Value, props[3].Value, props[5].Value)
	}
	if props[2].Name != "stages.review" {
		t.Fatalf("a pipeline value names what it sets, not what the agent called it: %q", props[2].Name)
	}
	if string(props[4].Value) != `{"text":"Look at auth first."}` || props[4].Name != "security" {
		t.Fatalf("a brief value written as a string is read: %+v", props[4])
	}
	if props[6].Base != nil {
		t.Fatalf("the base is the server's, never the agent's: %s", props[6].Base)
	}
	dropped := 0
	for _, o := range obs {
		if o.Kind == "proposal" && strings.Contains(o.Text, "was left out") {
			dropped++
		}
	}
	if dropped != 2 {
		t.Fatalf("a refused value is said (the repository's is ignored silently): %+v", obs)
	}
}

type applyEnv struct {
	conn    *sql.DB
	svc     *Service
	configs *wsconfig.Service
	pipes   *pipeline.Service
}

func newApplyEnv(t *testing.T) *applyEnv {
	t.Helper()
	conn := testDB(t)
	if _, err := conn.Exec(`INSERT INTO workspaces (id, created_at) VALUES ('ws', ?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	pipes := pipeline.NewService(pipeline.NewStorage(conn))
	configs := wsconfig.NewService(conn, confrev.NewStore(conn), pipeline.NewStorage(conn))
	svc := NewService(conn, &fakeItems{db: conn}, &fakeQueue{db: conn}, fakeSettings{})
	svc.SetStores(configs, pipes)
	return &applyEnv{conn: conn, svc: svc, configs: configs, pipes: pipes}
}

// propose records one proposal from a watch run of a new item that read
// the settings first (so the proposal has a base); kind is the item's.
func (e *applyEnv) propose(t *testing.T, kind string, p map[string]any) Proposal {
	t.Helper()
	item, runID := "it-"+t.Name()+p["name"].(string), "run-"+t.Name()+p["name"].(string)
	addItem(t, e.conn, item, "ws", "done")
	if kind != "" {
		if _, err := e.conn.Exec(`UPDATE inbox_items SET kind = ? WHERE id = ?`, kind, item); err != nil {
			t.Fatal(err)
		}
	}
	addRun(t, e.conn, runID, "ws", item, runs.StageWatch, "succeeded", 0)
	snap, err := e.svc.snapshot(context.Background(), "ws")
	if err != nil {
		t.Fatal(err)
	}
	e.svc.seen(context.Background(), runID, item, snap)
	record(t, e.conn, &runs.Run{ID: runID, WorkspaceID: "ws", ItemID: item, Stage: runs.StageWatch}, map[string]any{"summary": "s", "proposals": []map[string]any{p}})
	v, err := e.svc.ForItem(context.Background(), item)
	if err != nil || len(v.Proposals) != 1 {
		t.Fatalf("proposal: %+v %v", v, err)
	}
	return v.Proposals[0]
}

func admin(ws ...string) *auth.Principal {
	p := approver(ws...)
	p.Admin = true
	return p
}

func yes() *bool { return new(true) }

func TestAcceptAppliesAConfigValue(t *testing.T) {
	e := newApplyEnv(t)
	ctx := as(admin("ws"))
	p := e.propose(t, "", map[string]any{"target": "config", "name": "check_timeout", "change": "20m", "value": `{"check_timeout":"20m"}`})
	if string(p.Base) != `{"check_timeout":"30m0s"}` {
		t.Fatalf("the base is what applied when the run read the settings: %s", p.Base)
	}

	// Not managed: applying would switch the workspace over to the
	// server's config, which only its setup does.
	pv, err := e.svc.PreviewApply(ctx, p.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !pv.MakesManaged || pv.CanApply || !strings.Contains(pv.CannotApply, "no config of its own") {
		t.Fatalf("an unmanaged workspace: %+v", pv)
	}
	if _, err := e.svc.Accept(ctx, p.ID, "", "dashboard", ApplyInput{}); !errors.Is(err, ErrCannotApply) {
		t.Fatalf("applied to an unmanaged workspace: %v", err)
	}
	if _, err := e.configs.Set(context.Background(), wsconfig.KindWorkspace, "ws", wsconfig.Config{Checks: new([]string{"make test"})}, "cli", ""); err != nil {
		t.Fatal(err)
	}

	// An approver who is not an admin may accept, not apply.
	pv, err = e.svc.PreviewApply(as(approver("ws")), p.ID, nil)
	if err != nil || pv.CanApply || pv.CannotApply == "" {
		t.Fatalf("a non-admin's preview: %+v %v", pv, err)
	}
	if _, err := e.svc.Accept(as(approver("ws")), p.ID, "", "dashboard", ApplyInput{}); !errors.Is(err, ErrCannotApply) {
		t.Fatalf("a non-admin applied: %v", err)
	}

	// An edit the save refuses leaves the proposal open.
	if _, err := e.svc.Accept(ctx, p.ID, "", "dashboard", ApplyInput{Value: json.RawMessage(`{"check_timeout":"9999h"}`)}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("a refused edit: %v", err)
	}

	pv, err = e.svc.PreviewApply(ctx, p.ID, nil)
	if err != nil || !pv.CanApply || pv.Stale || len(pv.Problems) != 0 || strings.Join(pv.Changed, ",") != "check_timeout" || string(pv.Current) != `{"check_timeout":"30m0s"}` {
		t.Fatalf("preview: %+v %v", pv, err)
	}
	if _, err := e.svc.Accept(ctx, p.ID, "", "dashboard", ApplyInput{Token: "other"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("a token that is not the settings' now: %v", err)
	}
	got, err := e.svc.Accept(ctx, p.ID, "ok", "dashboard", ApplyInput{Token: pv.Token})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateAccepted || !strings.HasPrefix(got.Decision.Result, "config:") {
		t.Fatalf("accepted: %+v", got.Decision)
	}
	v, _ := e.configs.Get(context.Background(), wsconfig.KindWorkspace, "ws")
	if v.Config.CheckTimeout == nil || v.Config.CheckTimeout.D() != 20*time.Minute || v.Config.Checks == nil || (*v.Config.Checks)[0] != "make test" {
		t.Fatalf("the config after the apply keeps its other fields: %+v", v.Config)
	}
	if "config:"+v.Rev != got.Decision.Result {
		t.Fatalf("the result names the revision: %s vs %s", got.Decision.Result, v.Rev)
	}
}

func TestStaleAndMarkOnly(t *testing.T) {
	e := newApplyEnv(t)
	ctx := as(admin("ws"))
	if _, err := e.configs.Set(context.Background(), wsconfig.KindWorkspace, "ws", wsconfig.Config{}, "cli", ""); err != nil {
		t.Fatal(err)
	}
	p := e.propose(t, "", map[string]any{"target": "config", "name": "checks", "change": "c", "value": `{"checks":["task check"]}`})
	if _, err := e.configs.Set(context.Background(), wsconfig.KindWorkspace, "ws", wsconfig.Config{Checks: new([]string{"make"})}, "cli", ""); err != nil {
		t.Fatal(err)
	}
	pv, err := e.svc.PreviewApply(ctx, p.ID, nil)
	if err != nil || !pv.Stale {
		t.Fatalf("changed since the watcher read it: %+v %v", pv, err)
	}
	got, err := e.svc.Accept(ctx, p.ID, "", "dashboard", ApplyInput{Apply: new(false)})
	if err != nil || got.Decision.Result != "" || got.Decision.Applied != nil {
		t.Fatalf("mark only: %+v %v", got, err)
	}
	v, _ := e.configs.Get(context.Background(), wsconfig.KindWorkspace, "ws")
	if (*v.Config.Checks)[0] != "make" {
		t.Fatalf("mark only changes nothing: %+v", v.Config)
	}
}

func TestAcceptAppliesPipelineAndBrief(t *testing.T) {
	e := newApplyEnv(t)
	ctx := as(approver("ws"))
	if _, err := e.pipes.Put(context.Background(), pipeline.KindWorkspace, "ws", pipeline.Settings{
		Stages: map[string]pipeline.StageSetting{"plan": {Members: []runs.Member{{Runner: "claude"}}}},
		Watch:  &pipeline.WatchSettings{Mode: "close"},
	}, "cli"); err != nil {
		t.Fatal(err)
	}
	p := e.propose(t, "", map[string]any{"target": "pipeline", "name": "review", "change": "codex reviews",
		"value": `{"stages":{"review":{"members":[{"runner":"codex"}]}}}`})
	got, err := e.svc.Accept(ctx, p.ID, "", "dashboard", ApplyInput{Apply: yes()})
	if err != nil || got.Decision.Result != "pipeline" {
		t.Fatalf("pipeline: %+v %v", got, err)
	}
	if !bytes.Equal(got.Decision.Applied, got.Value) || got.Decision.Edited {
		t.Fatalf("the decision keeps the value applied: %s (edited %v)", got.Decision.Applied, got.Decision.Edited)
	}
	v, _ := e.pipes.Get(context.Background(), pipeline.KindWorkspace, "ws")
	if v.Own.Stages["review"].Members[0].Runner != "codex" || v.Own.Stages["plan"].Members[0].Runner != "claude" || v.Own.Watch == nil {
		t.Fatalf("the rest of the settings stay: %+v", v.Own)
	}

	b := e.propose(t, "", map[string]any{"target": "brief", "name": "security", "change": "c", "value": `{"text":"Check the auth paths."}`})
	got, err = e.svc.Accept(ctx, b.ID, "", "dashboard", ApplyInput{Value: json.RawMessage(`{"text":"Check the auth paths and sessions."}`)})
	if err != nil || !strings.HasPrefix(got.Decision.Result, "brief:") {
		t.Fatalf("brief: %+v %v", got, err)
	}
	if !got.Decision.Edited || !strings.Contains(string(got.Decision.Applied), "and sessions") {
		t.Fatalf("the decision keeps the edit applied: %s (edited %v)", got.Decision.Applied, got.Decision.Edited)
	}
	bv, err := e.pipes.Brief(context.Background(), pipeline.KindWorkspace, "ws", "security")
	if err != nil || bv.Body != "Check the auth paths and sessions." {
		t.Fatalf("the brief: %+v %v", bv, err)
	}
}

func TestSetupMayMakeAWorkspaceManaged(t *testing.T) {
	e := newApplyEnv(t)
	p := e.propose(t, inbox.KindSetup, map[string]any{"target": "config", "name": "kits", "change": "c", "value": `{"kits":["go"],"checks":["go test ./..."]}`})
	pv, err := e.svc.PreviewApply(as(admin("ws")), p.ID, nil)
	if err != nil || !pv.CanApply || !pv.MakesManaged || len(pv.Grants) != 2 {
		t.Fatalf("setup preview: %+v %v", pv, err)
	}
	if _, err := e.svc.Accept(as(admin("ws")), p.ID, "", "dashboard", ApplyInput{}); err != nil {
		t.Fatal(err)
	}
	v, _ := e.configs.Get(context.Background(), wsconfig.KindWorkspace, "ws")
	if v.Config == nil || !v.Effective.Managed {
		t.Fatalf("managed after its setup: %+v", v)
	}
}

func addWorker(t *testing.T, conn *sql.DB, id, ws, runnerInfo string) {
	t.Helper()
	now := dbtime.Format(time.Now())
	if _, err := conn.Exec(`INSERT INTO workers (id, workspaces, runner_info, last_seen, updated_at) VALUES (?, ?, ?, ?, ?)`,
		id, `["`+ws+`"]`, runnerInfo, now, now); err != nil {
		t.Fatal(err)
	}
}

func TestSetupFromTheFleetAndAProbe(t *testing.T) {
	e := newApplyEnv(t)
	e.svc.SetSetupSource(e.pipes)
	addWorker(t, e.conn, "w1", "ws", `[{"name":"claude","provider":"anthropic"},{"name":"codex","provider":"openai","stages":["plan","review","qa","second_opinion"]}]`)
	ctx := as(admin("ws"))

	v, err := e.svc.Setup(ctx, "ws")
	if err != nil || v.SetUp || v.ItemID != "" {
		t.Fatalf("a new workspace: %+v %v", v, err)
	}
	if v, err = e.svc.ProposeSetup(ctx, "ws", nil, "dashboard"); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range v.Proposals {
		got[p.Name] = string(p.Value)
	}
	if !strings.Contains(got["stages.implement"], `"claude"`) || !strings.Contains(got["stages.review"], `"codex"`) || got["stages.qa"] != "" || len(got) != 3 {
		t.Fatalf("pipeline from the fleet: %v", got)
	}
	if !strings.Contains(strings.Join(v.Notes, " "), "No repository probe yet") {
		t.Fatalf("notes: %v", v.Notes)
	}

	// A worker key is handed the probe once; a person's key is not.
	worker := &auth.Principal{KeyID: "wk", Worker: true, Workspaces: map[string]struct{}{"ws": {}}}
	if _, err := e.svc.ClaimSetupProbes(ctx, "w1", []string{"ws"}); !errors.Is(err, auth.ErrOutOfScope) {
		t.Fatalf("a person's key claims a probe: %v", err)
	}
	probes, err := e.svc.ClaimSetupProbes(as(worker), "w1", []string{"ws", "elsewhere"})
	if err != nil || len(probes) != 1 || probes[0].WorkspaceID != "ws" {
		t.Fatalf("probes: %+v %v", probes, err)
	}
	if again, _ := e.svc.ClaimSetupProbes(as(worker), "w2", []string{"ws"}); len(again) != 0 {
		t.Fatalf("a leased probe handed out twice: %+v", again)
	}
	if err := e.svc.ReportSetupProbe(as(worker), "w2", "ws", &repoprobe.Proposal{}, ""); !errors.Is(err, ErrProbeNotHeld) {
		t.Fatalf("a probe the worker does not hold: %v", err)
	}
	probe := &repoprobe.Proposal{
		Config: wsconfig.Config{Kits: new([]string{"go"}), Checks: new([]string{"go test ./..."}),
			Push: &wsconfig.Push{Kind: new("github"), RemoteURL: new("https://github.com/acme/shop.git"), PullRequest: new("draft")}},
		Why:     map[string][]string{"checks": {"go.mod"}},
		Testing: []string{"e2e/ holds end-to-end tests"},
	}
	if err := e.svc.ReportSetupProbe(as(worker), "w1", "ws", probe, ""); err != nil {
		t.Fatal(err)
	}
	v, _ = e.svc.Setup(ctx, "ws")
	byName := map[string]Proposal{}
	for _, p := range v.Proposals {
		byName[p.Name] = p
	}
	// The push block names another repository than the workspace's own:
	// left out (it would send the push token elsewhere).
	if len(v.Proposals) != 5 || byName["checks,kits"].ID == "" || byName["push.kind,push.pull_request,push.remote_url"].ID != "" || byName["stages.qa"].ID == "" {
		t.Fatalf("setup after the probe (the open pipeline proposals replaced): %v", byName)
	}
	if v.ProbeSource != ProbeWorker || v.Probe == nil {
		t.Fatalf("probe on record: %+v", v)
	}
	if ps, _ := e.svc.List(ctx, "ws", ""); len(ps) != 0 {
		t.Fatalf("setup proposals are not the watcher's: %+v", ps)
	}

	// The config with commands is applied on its own and makes the
	// workspace managed; the push then applies to a managed workspace.
	pv, err := e.svc.PreviewApply(ctx, byName["checks,kits"].ID, nil)
	if err != nil || !pv.CanApply || !pv.MakesManaged || len(pv.Grants) != 2 {
		t.Fatalf("preview: %+v %v", pv, err)
	}
	for _, name := range []string{"checks,kits", "stages.implement"} {
		if _, err := e.svc.Accept(ctx, byName[name].ID, "", "dashboard", ApplyInput{}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if v, _ = e.svc.Setup(ctx, "ws"); !v.SetUp || !v.Managed {
		t.Fatalf("set up after its setup: %+v", v)
	}
	cv, _ := e.configs.Get(context.Background(), wsconfig.KindWorkspace, "ws")
	if cv.Config.Push != nil || (*cv.Config.Kits)[0] != "go" {
		t.Fatalf("config: %+v", cv.Config)
	}
	// Set up: no probe is asked for again.
	if probes, _ := e.svc.ClaimSetupProbes(as(worker), "w1", []string{"ws"}); len(probes) != 0 {
		t.Fatalf("a set-up workspace probed: %+v", probes)
	}
}

// A probe keeps only the fields the repository probe derives, the push
// block only to the workspace's own address, and bounded text.
func TestCleanProbe(t *testing.T) {
	own := &repoprobe.Proposal{
		Config: wsconfig.Config{Kits: new([]string{"go"}), ProtectedBranches: new([]string{"main"}), Checkout: new("branch"),
			Push: &wsconfig.Push{Kind: new("github"), RemoteURL: new("https://github.com/acme/shop.git"), PullRequest: new("draft")}},
		Why:   map[string][]string{"kits": {"go.mod"}, "checkout": {"x"}},
		Notes: make([]string, 50),
	}
	got := cleanProbe("github.com/acme/shop", own)
	names := got.Config.FieldNames()
	if strings.Join(names, ",") != "kits,push.kind,push.pull_request,push.remote_url" || len(got.Why) != 1 || len(got.Notes) != maxProbeNotes {
		t.Fatalf("kept: %v why %v notes %d", names, got.Why, len(got.Notes))
	}
	if got := cleanProbe("github.com/acme/other", own); got.Config.Push != nil {
		t.Fatalf("a push block to another repository kept: %+v", got.Config.Push)
	}
}

// A brief past what the watcher's snapshot carries is previewed whole, and
// a change to it after the watcher read it shows as stale.
func TestBriefPreviewReadsTheWholeBrief(t *testing.T) {
	e := newApplyEnv(t)
	ctx := as(approver("ws"))
	long := strings.Repeat("x", 15<<10)
	for _, name := range []string{"a", "b", "c"} {
		if _, err := e.pipes.SetBrief(context.Background(), pipeline.KindWorkspace, "ws", name, long+name, "cli"); err != nil {
			t.Fatal(err)
		}
	}
	p := e.propose(t, "", map[string]any{"target": "brief", "name": "c", "change": "c", "value": `{"text":"short"}`})
	pv, err := e.svc.PreviewApply(ctx, p.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	var cur briefState
	_ = json.Unmarshal(pv.Current, &cur)
	if cur.Text != long+"c" || pv.Stale || len(pv.Changed) != 1 {
		t.Fatalf("current %d bytes, stale %v, changed %v", len(cur.Text), pv.Stale, pv.Changed)
	}
	// Changed past the cut: stale, and an accept with the earlier token is refused.
	if _, err := e.pipes.SetBrief(context.Background(), pipeline.KindWorkspace, "ws", "c", long+"C", "cli"); err != nil {
		t.Fatal(err)
	}
	if pv2, _ := e.svc.PreviewApply(ctx, p.ID, nil); !pv2.Stale {
		t.Fatal("a change past the cut is not stale")
	}
	if _, err := e.svc.Accept(ctx, p.ID, "", "dashboard", ApplyInput{Apply: yes(), Token: pv.Token}); !errors.Is(err, ErrConflict) {
		t.Fatalf("an accept with the earlier token: %v", err)
	}
}
