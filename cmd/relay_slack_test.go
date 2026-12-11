package cmd

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/martinsuchenak/skopos/internal/approvals"
	"github.com/martinsuchenak/skopos/internal/audit"
	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/db"
	"github.com/martinsuchenak/skopos/internal/findings"
	"github.com/martinsuchenak/skopos/internal/inbox"
	"github.com/martinsuchenak/skopos/internal/itemtext"
	"github.com/martinsuchenak/skopos/internal/notify"
	"github.com/martinsuchenak/skopos/internal/plans"
	"github.com/martinsuchenak/skopos/internal/qa"
	"github.com/martinsuchenak/skopos/internal/runs"
	"github.com/martinsuchenak/skopos/internal/watch"
	_ "modernc.org/sqlite"
)

// fakeProvider captures everything the relay would send to Slack.
type fakeProvider struct {
	mu   sync.Mutex
	n    int
	sent []fakeMessage
}

type fakeMessage struct {
	parent, text string
}

func (f *fakeProvider) Name() string                                    { return "fake" }
func (f *fakeProvider) Start(ctx context.Context, r notify.Relay) error { return nil }

func (f *fakeProvider) Send(ctx context.Context, parent, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	f.sent = append(f.sent, fakeMessage{parent: parent, text: text})
	return fmt.Sprintf("ts%d", f.n), nil
}

func (f *fakeProvider) texts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.sent))
	for i, m := range f.sent {
		out[i] = m.text
	}
	return out
}

func (f *fakeProvider) last() fakeMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sent[len(f.sent)-1]
}

// relayQAs: each relayStack's question record, by its inbox service.
var relayQAs = map[*inbox.Service]*qa.Service{}

func relayQA(t *testing.T, svc *inbox.Service) *qa.Service {
	t.Helper()
	q := relayQAs[svc]
	if q == nil {
		t.Fatal("no question record for this stack")
	}
	return q
}

// relayStack wires inbox + plans + runs + the relay exactly like serve.go,
// with the fake provider as the Slack transport.
func relayStack(t *testing.T) (*inbox.Service, *runs.Service, *plans.Service, *fakeProvider, *slackRelay) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "test.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(on)&_txlock=immediate"
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.RunMigrations(sqlDB); err != nil {
		t.Fatal(err)
	}
	auditSvc := audit.NewService(audit.NewStorage(sqlDB))
	approvalsSvc := approvals.NewService(approvals.NewStorage(sqlDB))
	plansSvc := plans.NewService(plans.NewStorage(sqlDB))
	inboxSvc := inbox.NewService(inbox.NewStorage(sqlDB))
	inboxSvc.SetAuditRecorder(auditSvc)
	inboxSvc.SetApprovalLog(approvalsSvc)
	qaSvc := qa.NewService(qa.NewStorage(sqlDB))
	qaSvc.SetAuditRecorder(auditSvc)
	inboxSvc.SetQuestionLog(qaSvc)
	relayQAs[inboxSvc] = qaSvc
	inboxSvc.SetPlanRevisions(plansSvc)
	plansSvc.SetAmendmentGuard(inboxSvc.RequireAmendable)
	plansSvc.SetPlannableGuard(inboxSvc.RequirePlannable)
	plansSvc.SetDeletionGuard(inboxSvc.PlanHasWorkflowItem)

	runsSvc := runs.NewService(runs.NewStorage(sqlDB))
	findingsSvc := findings.NewService(findings.NewStorage(sqlDB))
	runsSvc.SetFindings(findingsSvc)
	inboxSvc.SetFindingLog(findingsSvc)
	runsSvc.SetPlanGate(inboxSvc.PlanGate, inboxSvc.HoldPlanGate)
	runsSvc.SetNothingToDo(inboxSvc.NothingToDo)
	runsSvc.SetItemTransition(func(ctx context.Context, itemID, to, reason, agentID string) error {
		_, err := inboxSvc.SystemTransition(ctx, itemID, inbox.Status(to), reason, agentID, audit.ViaWorker)
		return err
	})
	runsSvc.SetItemAppend(func(ctx context.Context, itemID, heading, body string) error {
		return inboxSvc.AppendSection(ctx, itemID, heading, body, audit.ViaWorker)
	})
	inboxSvc.SetRunQueuer(runsSvc)
	inboxSvc.SetRunLister(runsListerAdapter{runs: runsSvc})

	fake := &fakeProvider{}
	relay := &slackRelay{inbox: inboxSvc, runs: runsSvc, revisions: plansSvc, defaultWS: "ws-a"}
	notifySvc := notify.New(fake, relay)
	relay.SetNotifier(notifySvc)
	inboxSvc.SetItemNotifier(relay)
	return inboxSvc, runsSvc, plansSvc, fake, relay
}

func approverCtx() context.Context {
	return auth.WithPrincipal(context.Background(), &auth.Principal{Root: true, Approver: true})
}

func mustRelayItem(t *testing.T, svc *inbox.Service, title string) *inbox.Item {
	t.Helper()
	item, err := svc.CreateItem(context.Background(), inbox.CreateInput{WorkspaceID: "ws-a", Title: title, AuthorAgentID: "t"})
	if err != nil {
		t.Fatal(err)
	}
	return item
}

// Queue -> planning -> gate, with a linked plan and a snapshot revision
// (the Approve preconditions).
func mustReachGate(t *testing.T, svc *inbox.Service, plansSvc *plans.Service, title string) *inbox.Item {
	t.Helper()
	root := context.Background()
	item := mustRelayItem(t, svc, title)
	for _, fn := range []func() error{
		func() error { _, err := svc.Queue(approverCtx(), item.ID, ""); return err },
		func() error {
			_, err := svc.SystemTransition(root, item.ID, inbox.StatusPlanning, "", "", "")
			return err
		},
	} {
		if err := fn(); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := plansSvc.CreatePlan(root, plans.CreatePlanInput{WorkspaceID: "ws-a", Name: "p", AuthorAgentID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plansSvc.AddItem(root, plan.ID, plans.CreateItemInput{Title: "step 1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.LinkPlan(root, item.ID, plan.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := plansSvc.CreateRevision(root, plan.ID, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SystemTransition(root, item.ID, inbox.StatusAwaitingApproval, "", "", ""); err != nil {
		t.Fatal(err)
	}
	return item
}

// approve at the gate: with notes (appended as an Approval notes section the
// implementer prompt reads), action audited via=slack, implement run queued.
func TestRelayApprove(t *testing.T) {
	svc, runsSvc, plansSvc, fake, relay := relayStack(t)
	item := mustReachGate(t, svc, plansSvc, "relay approve")
	if !relay.Apply(context.Background(), item.ID, "approve: focus on the flaky tests") {
		t.Fatal("approve must be handled")
	}
	got, _ := svc.GetItem(context.Background(), item.ID)
	if got.Status != inbox.StatusApproved {
		t.Fatalf("status after approve: %s", got.Status)
	}
	if !strings.Contains(got.Content, "## Approval notes") || !strings.Contains(got.Content, "focus on the flaky tests") {
		t.Fatalf("approval notes must land on the item: %q", got.Content)
	}
	runsList, _ := runsSvc.List(context.Background(), "", item.ID)
	hasImplement := false
	for _, r := range runsList {
		if r.Stage == runs.StageImplement {
			hasImplement = true
		}
	}
	if !hasImplement {
		t.Fatal("approve must queue the implement run")
	}
	// The gate notification started the thread before the command could
	// reply (NotifyItem fired on reaching awaiting_approval).
	if !strings.Contains(strings.Join(fake.texts(), "\n"), "Plan ready") {
		t.Fatalf("gate notification missing: %v", fake.texts())
	}
}

// A reply mid-run is buffered, then applied when the item reaches a gate —
// the mid-run guard, socket-safe.
func TestRelayMidRunBuffer(t *testing.T) {
	svc, _, plansSvc, fake, relay := relayStack(t)
	root := context.Background()
	item := mustReachGate(t, svc, plansSvc, "buffered reject")
	if _, err := svc.Approve(approverCtx(), item.ID, inbox.ApproveInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SystemTransition(root, item.ID, inbox.StatusImplementing, "", "", ""); err != nil {
		t.Fatal(err)
	}
	fake.sent = nil
	if !relay.Apply(root, item.ID, "reject") {
		t.Fatal("mid-run reject must be accepted (buffered)")
	}
	if !strings.Contains(fake.last().text, "mid-run") {
		t.Fatalf("buffering must tell the operator: %q", fake.last().text)
	}
	got, _ := svc.GetItem(root, item.ID)
	if got.Status != inbox.StatusImplementing {
		t.Fatalf("mid-run command must not apply immediately: %s", got.Status)
	}
	// The run finishes -> in_review -> the buffered reject applies via drain.
	if _, err := svc.SystemTransition(root, item.ID, inbox.StatusInReview, "", "", ""); err != nil {
		t.Fatal(err)
	}
	got, _ = svc.GetItem(root, item.ID)
	if got.Status != inbox.StatusDiscarded {
		t.Fatalf("buffered reject must apply at the gate: %s", got.Status)
	}
	if !strings.Contains(strings.Join(fake.texts(), "\n"), "Rejected") {
		t.Fatalf("outcome must be posted: %v", fake.texts())
	}
}

// done pulls the review head from the item's latest successful implement
// run — the approval names exactly that commit.
func TestRelayDoneUsesRunHead(t *testing.T) {
	svc, runsSvc, plansSvc, _, relay := relayStack(t)
	root := context.Background()
	item := mustReachGate(t, svc, plansSvc, "done head")
	if _, err := svc.Approve(approverCtx(), item.ID, inbox.ApproveInput{}); err != nil {
		t.Fatal(err)
	}
	// Claim + report the queued runs the way the worker does: the claim
	// moves the item to implementing, the implement report's chain moves
	// it to in_review with the head recorded.
	if err := recordRunWithHead(t, runsSvc, item.ID, "abc123def456"); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.GetItem(root, item.ID)
	if got.Status != inbox.StatusInReview {
		t.Fatalf("chain must walk the item to in_review: %s", got.Status)
	}
	if !relay.Apply(root, item.ID, "done") {
		t.Fatal("done must be handled")
	}
	after, _ := svc.GetItem(root, item.ID)
	if after.Status != inbox.StatusDone {
		t.Fatalf("status after done: %s", got.Status)
	}
}

// changes past the plan gate: the notes land on the item (appended by the
// service, atomically with the move back to implementing), audited
// via=slack.
func TestRelayChangesAfterApproval(t *testing.T) {
	svc, runsSvc, plansSvc, _, relay := relayStack(t)
	root := context.Background()
	item := mustReachGate(t, svc, plansSvc, "changes after approval")
	if _, err := svc.Approve(approverCtx(), item.ID, inbox.ApproveInput{}); err != nil {
		t.Fatal(err)
	}
	if err := recordRunWithHead(t, runsSvc, item.ID, "abc123def456"); err != nil {
		t.Fatal(err)
	}
	if !relay.Apply(root, item.ID, "changes: handle the empty-list case") {
		t.Fatal("changes must be handled")
	}
	got, _ := svc.GetItem(root, item.ID)
	if got.Status != inbox.StatusImplementing {
		t.Fatalf("status after changes: %s", got.Status)
	}
	if !strings.Contains(got.Content, "## Change requests") || !strings.Contains(got.Content, "handle the empty-list case") {
		t.Fatalf("change request must land on the item: %q", got.Content)
	}
	entries, err := svc.Timeline(root, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The notes ride on the transition itself (appended server-side in the
	// same transaction), audited via=slack with the notes.
	audited := false
	for _, e := range entries {
		if e.Action == "inbox.request_changes" && e.Via == audit.ViaSlack && strings.Contains(e.Notes, "empty-list") {
			audited = true
		}
	}
	if !audited {
		t.Fatalf("the change request must be audited via=slack with its notes: %+v", entries)
	}
	if strings.Count(got.Content, "## Change requests") != 1 {
		t.Fatalf("the change request must be appended exactly once: %q", got.Content)
	}
}

// new: capture — creates + queues the item and binds the thread to the approver's
// own message; help and non-command text behave.
func TestRelayCapture(t *testing.T) {
	svc, _, _, fake, relay := relayStack(t)
	if !relay.TopLevel(context.Background(), "new: fix the flaky scheduler test", "777.1") {
		t.Fatal("new: must be handled")
	}
	items, err := svc.ListItems(context.Background(), "ws-a", "", "slack-new", "")
	if err != nil || len(items) != 1 {
		t.Fatalf("captured item: %v err %v", items, err)
	}
	if items[0].Status != inbox.StatusQueued {
		t.Fatalf("captured item must be queued: %s", items[0].Status)
	}
	if items[0].SlackThreadTS != "777.1" {
		t.Fatalf("thread must bind to the approver's message: %q", items[0].SlackThreadTS)
	}
	if !strings.Contains(fake.last().text, "Queued") {
		t.Fatalf("capture confirmation: %v", fake.texts())
	}
	// Restart recovery: the provider's in-memory map is empty, but the
	// binding persists on the item.
	if got := relay.ItemForThread("777.1"); got != items[0].ID {
		t.Fatalf("ItemForThread: %q", got)
	}
	// help answers; a non-command reply is left un-acked.
	if !relay.TopLevel(context.Background(), "help", "778") {
		t.Fatal("help must be handled")
	}
	if relay.Apply(context.Background(), items[0].ID, "what is the status?") {
		t.Fatal("non-command text must not be acked")
	}
}

// recordRunWithHead simulates the worker without a live one: claim the
// item's already-queued runs (the plan run Approve's flow left, then the
// implement run) and report them, stamping the head on the implement one.
func recordRunWithHead(t *testing.T, runsSvc *runs.Service, itemID, head string) error {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		claimed, err := runsSvc.ClaimNext(ctx, runs.ClaimInput{WorkerID: "w1", Workspaces: []string{"ws-a"}})
		if err != nil {
			return err
		}
		if claimed == nil {
			return fmt.Errorf("no implement run to claim")
		}
		if claimed.ItemID != itemID {
			continue
		}
		in := runs.ReportInput{WorkerID: "w1", Status: runs.StatusSucceeded, Branch: "agent/x"}
		if claimed.Stage == runs.StageImplement {
			in.HeadSHA = head
		}
		if _, err := runsSvc.Report(ctx, claimed.ID, in, claimed.LeaseToken); err != nil {
			return err
		}
		if claimed.Stage == runs.StageImplement {
			return nil
		}
	}
	return fmt.Errorf("implement run never claimed")
}

// `new <workspace>: <what>` files into the selected workspace (unique
// suffix match); an unknown prefix stays part of the title.
func TestRelayCaptureWorkspaceSelector(t *testing.T) {
	svc, _, _, fake, relay := relayStack(t)
	relay.resolveWS = func(sel string) (string, bool) {
		if sel == "mailer" {
			return "github.com/globex/mailer", true
		}
		return "", false
	}
	if !relay.TopLevel(context.Background(), "new mailer: fix the attachment parser", "800.1") {
		t.Fatal("selector capture must be handled")
	}
	items, err := svc.ListItems(context.Background(), "github.com/globex/mailer", "", "slack-new", "")
	if err != nil || len(items) != 1 {
		t.Fatalf("item in the selected workspace: %v err %v", items, err)
	}
	if items[0].Title != "fix the attachment parser" {
		t.Fatalf("selector must not leak into the title: %q", items[0].Title)
	}
	if items[0].SlackThreadTS != "800.1" {
		t.Fatalf("thread binding: %q", items[0].SlackThreadTS)
	}
	// Unknown prefix falls through as content (default workspace).
	if !relay.TopLevel(context.Background(), "new fix: the login bug", "801.1") {
		t.Fatal("plain capture must still work")
	}
	def, err := svc.ListItems(context.Background(), "ws-a", "", "slack-new", "")
	if err != nil || len(def) != 1 {
		t.Fatalf("fallback capture: %v err %v", def, err)
	}
	if def[0].Title != "fix: the login bug" {
		t.Fatalf("unknown prefix must stay in the title: %q", def[0].Title)
	}
	_ = fake
}

// An approval sent mid-run is refused, never buffered: buffered, it would
// apply the instant the gate is reached — approving a plan the approver has not
// seen (review H2). Non-advancing replies (reject) still buffer.
func TestRelayMidRunApprovalNotBuffered(t *testing.T) {
	svc, _, _, fake, relay := relayStack(t)
	root := context.Background()
	item := mustRelayItem(t, svc, "early approve")
	if _, err := svc.Queue(approverCtx(), item.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SystemTransition(root, item.ID, inbox.StatusPlanning, "", "", ""); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"approve", "lgtm: ship it", "done"} {
		if !relay.Apply(root, item.ID, cmd) {
			t.Fatalf("%q must be answered", cmd)
		}
		if !strings.Contains(fake.last().text, "applies at the gate") {
			t.Fatalf("%q mid-run must be refused with a hint: %q", cmd, fake.last().text)
		}
	}
	relay.mu.Lock()
	n := len(relay.pending[item.ID])
	relay.mu.Unlock()
	if n != 0 {
		t.Fatalf("approvals must not be buffered: %d pending", n)
	}
}

// Commands are the bare word or `word: args`; casual sentences that merely
// start with a command word are not applied (review M1).
func TestRelayCommandParsing(t *testing.T) {
	cases := map[string]string{ // text -> parsed command ("" = not a command)
		"approve":                        "approve",
		"  LGTM!  ":                      "lgtm",
		"done.":                          "done",
		"approve: focus on tests":        "approve",
		"retry:\nuse the v2 endpoint":    "retry",
		"reject : dup of #12":            "reject",
		"Done with lunch":                "",
		"done?":                          "",
		"approve? not sure about step 3": "",
		"reject, wait no":                "",
		"Approve-ish":                    "",
		"what is the status?":            "",
	}
	for text, want := range cases {
		got := ""
		if m := reCmd.FindStringSubmatch(text); m != nil && isCommand(strings.ToLower(m[1])) {
			got = strings.ToLower(m[1])
		}
		if got != want {
			t.Errorf("%q parsed as %q, want %q", text, got, want)
		}
	}
	// Capture needs `new:` or `new ` — "news: ..." is not a capture.
	for text, want := range map[string]bool{
		"new: fix it": true, "new fix it": true, "New skopos: x": true,
		"news: CI is green": false, "newer build?": false,
	} {
		if got := reNew.MatchString(text); got != want {
			t.Errorf("reNew(%q) = %v, want %v", text, got, want)
		}
	}
}

// A leading command word that does not parse gets a syntax hint, not an
// action; a multi-line capture still honors the workspace selector.
func TestRelayHintAndMultilineSelector(t *testing.T) {
	svc, _, plansSvc, fake, relay := relayStack(t)
	item := mustReachGate(t, svc, plansSvc, "hint")
	if relay.Apply(context.Background(), item.ID, "approve? not sure about step 3") {
		t.Fatal("a non-command must not be acked")
	}
	if got, _ := svc.GetItem(context.Background(), item.ID); got.Status != inbox.StatusAwaitingApproval {
		t.Fatalf("a non-command must not approve: %s", got.Status)
	}
	if !strings.Contains(fake.last().text, "Not applied") {
		t.Fatalf("expected a syntax hint: %q", fake.last().text)
	}
	relay.resolveWS = func(sel string) (string, bool) { return "github.com/x/skopos", sel == "skopos" }
	if !relay.TopLevel(context.Background(), "new skopos: fix the parser\nmore detail here", "900.1") {
		t.Fatal("capture must be handled")
	}
	items, err := svc.ListItems(context.Background(), "github.com/x/skopos", "", "slack-new", "")
	if err != nil || len(items) != 1 {
		t.Fatalf("multi-line capture must land in the selected workspace: %v err %v", items, err)
	}
	if !strings.Contains(fake.last().text, "github.com/x/skopos") {
		t.Fatalf("confirmation must name the workspace: %q", fake.last().text)
	}
}

// Hashtags in a capture become tags (skill hints); the text is unchanged.
func TestCaptureTags(t *testing.T) {
	got := captureTags("refactor the importer #php-dto-migration #PHP-DTO-migration and #qa.e2e, not a#tag")
	want := []string{"slack-new", "php-dto-migration", "qa.e2e"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("captureTags = %v, want %v", got, want)
	}
}

// #panel / #solo in a capture set the item's agents switch (last wins)
// instead of becoming tags; thread replies panel / solo / default change it
// at once, even mid-run (a setting, never buffered).
func TestRelayAgentsSwitch(t *testing.T) {
	if got := captureAgents("fix it #panel then #Solo"); got != inbox.AgentsSolo {
		t.Fatalf("captureAgents = %q", got)
	}
	if tags := captureTags("fix it #panel #solo #php"); strings.Join(tags, ",") != "slack-new,php" {
		t.Fatalf("switch hashtags are not tags: %v", tags)
	}
	svc, _, _, fake, relay := relayStack(t)
	root := context.Background()
	if !relay.TopLevel(root, "new: tidy the importer #solo", "880.1") {
		t.Fatal("capture must be handled")
	}
	items, err := svc.ListItems(root, "ws-a", "", "slack-new", "")
	if err != nil || len(items) != 1 || items[0].Agents != inbox.AgentsSolo {
		t.Fatalf("captured with solo: %+v err %v", items, err)
	}
	if !strings.Contains(fake.last().text, "one agent") {
		t.Fatalf("confirmation names the switch: %q", fake.last().text)
	}
	id := items[0].ID
	if _, err := svc.SystemTransition(root, id, inbox.StatusPlanning, "", "", ""); err != nil {
		t.Fatal(err)
	}
	if !relay.Apply(root, id, "panel") {
		t.Fatal("panel reply must be handled")
	}
	if got, _ := svc.GetItem(root, id); got.Agents != inbox.AgentsPanel {
		t.Fatalf("panel applies at once, mid-run too: %q", got.Agents)
	}
	if !strings.Contains(fake.last().text, "agent panel") || !strings.Contains(fake.last().text, "already running") {
		t.Fatalf("panel confirmation: %q", fake.last().text)
	}
	if !relay.Apply(root, id, "default") {
		t.Fatal("default reply must be handled")
	}
	if got, _ := svc.GetItem(root, id); got.Agents != "" {
		t.Fatalf("default clears the switch: %q", got.Agents)
	}
	if relay.Apply(root, id, "solo please") {
		t.Fatal("a switch word with prose after it is conversation")
	}
}

// M2: a Slack approve binds to the revision the plan-ready message showed.
// The message lists that revision's steps; after a restart (nothing
// recorded) or a newer revision, the relay re-posts the current plan
// instead of approving something the approver did not read.
func TestRelayApproveBindsShownRevision(t *testing.T) {
	svc, _, plansSvc, fake, relay := relayStack(t)
	root := context.Background()
	item := mustReachGate(t, svc, plansSvc, "bound approve")
	item, _ = svc.GetItem(root, item.ID) // with its plan link
	ready := ""
	for _, m := range fake.texts() {
		if strings.Contains(m, "Plan ready") {
			ready = m
		}
	}
	if !strings.Contains(ready, "revision #1") || !strings.Contains(ready, "1. step 1") {
		t.Fatalf("plan-ready must name the revision and list its steps: %q", ready)
	}

	// Restart: a fresh relay has no record of what was shown.
	fresh := &slackRelay{inbox: svc, runs: relay.runs, revisions: plansSvc, defaultWS: "ws-a", notifier: relay.notifier}
	if !fresh.Apply(root, item.ID, "approve") {
		t.Fatal("approve must be answered")
	}
	if got, _ := svc.GetItem(root, item.ID); got.Status != inbox.StatusAwaitingApproval {
		t.Fatalf("an approve with no shown revision must not approve: %s", got.Status)
	}
	texts := strings.Join(fake.texts(), "\n")
	if !strings.Contains(texts, "can't tell which plan revision") {
		t.Fatalf("restart case must explain and re-post: %v", fake.texts())
	}

	// A newer revision lands after the re-post (an unlocked plan re-snapshot).
	if _, err := plansSvc.CreateRevision(root, item.PlanID, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"); err != nil {
		t.Fatal(err)
	}
	if !fresh.Apply(root, item.ID, "approve") {
		t.Fatal("approve must be answered")
	}
	if got, _ := svc.GetItem(root, item.ID); got.Status != inbox.StatusAwaitingApproval {
		t.Fatalf("a stale approve must not approve: %s", got.Status)
	}
	if last := fake.last().text; !strings.Contains(last, "revision #2") {
		t.Fatalf("the current plan (revision #2) must be re-posted: %q", last)
	}
	// Now it approves exactly revision #2.
	if !fresh.Apply(root, item.ID, "approve") {
		t.Fatal("approve must be handled")
	}
	got, _ := svc.GetItem(root, item.ID)
	if got.Status != inbox.StatusApproved {
		t.Fatalf("approve of the shown revision: %s", got.Status)
	}
	rev, _ := plansSvc.LatestRevision(root, item.PlanID)
	if rev.RevisionNo != 2 || rev.LockedAt == nil {
		t.Fatalf("revision #2 must be the locked one: %+v", rev)
	}
}

// After a revise the item carries several Enrichment sections; the
// plan-ready message quotes the newest.
func TestPlanReadyUsesNewestEnrichment(t *testing.T) {
	content := "idea\n\n## Enrichment — worker\n\nOLD plan summary\n\n### Steps\n\n1. old\n\n## Review notes\n\nsplit it\n\n## Enrichment — worker\n\nNEW plan summary\n\n### Steps\n\n1. new\n"
	got := lastSectionOf(content, "## Enrichment")
	if !strings.Contains(got, "NEW plan summary") || strings.Contains(got, "OLD") {
		t.Fatalf("newest enrichment: %q", got)
	}
}

// A failed multi-agent review blocks with its group summary in Slack (the
// decision and who found what), not one reviewer's free text.
func TestRelayBlockedShowsGroupSummary(t *testing.T) {
	inboxSvc, runsSvc, _, _, relay := relayStack(t)
	ctx := context.Background()
	item, err := inboxSvc.CreateItem(ctx, inbox.CreateInput{WorkspaceID: "ws-a", Title: "grouped", AuthorAgentID: "alex"})
	if err != nil {
		t.Fatal(err)
	}
	runsSvc.SetPrefs(map[string]*runs.WorkspacePrefs{"ws-a": {
		Stages: map[string]string{},
		Groups: map[string][]runs.Member{"review": {{Runner: "claude", Focus: "security"}, {Runner: "glm", Focus: "tests"}}},
	}})
	if _, err := runsSvc.Queue(ctx, runs.QueueInput{WorkspaceID: "ws-a", ItemID: item.ID, Stage: runs.StageReview}); err != nil {
		t.Fatal(err)
	}
	for _, w := range []struct{ worker, runner string }{{"w1", "claude"}, {"w2", "glm"}} {
		r, err := runsSvc.ClaimNext(ctx, runs.ClaimInput{WorkerID: w.worker, Runners: []string{w.runner}, Workspaces: []string{"ws-a"}})
		if err != nil || r == nil {
			t.Fatalf("claim %s: %v", w.runner, err)
		}
		in := runs.ReportInput{WorkerID: w.worker, Status: runs.StatusSucceeded, Summary: "fine"}
		if w.runner == "claude" {
			in = runs.ReportInput{WorkerID: w.worker, Status: runs.StatusFailed, Summary: "one member's own words", Reason: "review failed",
				Findings: []runs.Finding{{Severity: "blocking", Text: "token logged in plain text", File: "auth.go:7"}}}
		}
		if _, err := runsSvc.Report(ctx, r.ID, in, r.LeaseToken); err != nil {
			t.Fatal(err)
		}
	}
	msg := relay.formatGate(item.ID, inbox.StatusImplementing, inbox.StatusBlocked)
	for _, want := range []string{"*Blocked*", "*Review summary — round 1*", "token logged in plain text", "security · claude"} {
		if !strings.Contains(msg, want) {
			t.Errorf("blocked message missing %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "one member's own words") {
		t.Errorf("must quote the group summary, not a member:\n%s", msg)
	}
}

// An implementation blocked by its checks: the Blocked notice quotes why it
// failed ("checks failed: …"), not the implementer's own summary.
func TestRelayBlockedQuotesFailReason(t *testing.T) {
	inboxSvc, runsSvc, _, _, relay := relayStack(t)
	ctx := context.Background()
	item, err := inboxSvc.CreateItem(ctx, inbox.CreateInput{WorkspaceID: "ws-a", Title: "slugify", AuthorAgentID: "alex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runsSvc.Queue(ctx, runs.QueueInput{WorkspaceID: "ws-a", ItemID: item.ID, Stage: runs.StageImplement}); err != nil {
		t.Fatal(err)
	}
	r, err := runsSvc.ClaimNext(ctx, runs.ClaimInput{WorkerID: "w1", Workspaces: []string{"ws-a"}})
	if err != nil || r == nil {
		t.Fatalf("claim: %v", err)
	}
	if _, err := runsSvc.Report(ctx, r.ID, runs.ReportInput{WorkerID: "w1", Status: runs.StatusFailed,
		Summary: "Added Slugify with table tests.", Reason: "checks failed: go test ./... (after 2 fix rounds)"}, r.LeaseToken); err != nil {
		t.Fatal(err)
	}
	msg := relay.formatGate(item.ID, inbox.StatusImplementing, inbox.StatusBlocked)
	if !strings.Contains(msg, "checks failed: go test ./... (after 2 fix rounds)") || strings.Contains(msg, "Added Slugify") {
		t.Fatalf("blocked message must quote the failure reason:\n%s", msg)
	}
}

// A multi-agent plan gate in Slack: the candidates are listed and numbered;
// a bare approve can't pick one; `approve glm: notes` approves exactly that
// candidate, which becomes the plan.
func TestRelayCandidatesGate(t *testing.T) {
	svc, runsSvc, plansSvc, fake, relay := relayStack(t)
	root := context.Background()
	runsSvc.SetPrefs(map[string]*runs.WorkspacePrefs{"ws-a": {
		Stages: map[string]string{},
		Groups: map[string][]runs.Member{"plan": {{Runner: "claude"}, {Runner: "glm"}}},
	}})
	runsSvc.SetPlanHooks(planRoundStartHook(svc, plansSvc), ensurePlanHook(svc, plansSvc))
	item := mustRelayItem(t, svc, "three ways")
	if _, err := svc.Queue(approverCtx(), item.ID, ""); err != nil {
		t.Fatal(err)
	}
	var members []*runs.Run
	for _, w := range []struct{ worker, runner string }{{"w1", "claude"}, {"w2", "glm"}} {
		r, err := runsSvc.ClaimNext(root, runs.ClaimInput{WorkerID: w.worker, Runners: []string{w.runner}, Workspaces: []string{"ws-a"}})
		if err != nil || r == nil || r.GroupID == "" {
			t.Fatalf("claim %s: %+v %v", w.runner, r, err)
		}
		members = append(members, r)
	}
	item, _ = svc.GetItem(root, item.ID)
	if item.PlanID == "" {
		t.Fatal("claiming a plan member must link the plan")
	}
	for i, steps := range [][]plans.RevisionStep{{{Title: "patch it"}}, {{Title: "rewrite module"}, {Title: "add tests"}}} {
		if _, err := plansSvc.CreateCandidate(root, item.PlanID, steps, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", nil, members[i].GroupID, members[i].Runner); err != nil {
			t.Fatal(err)
		}
	}
	for i, m := range members {
		if _, err := runsSvc.Report(root, m.ID, runs.ReportInput{WorkerID: []string{"w1", "w2"}[i], Status: runs.StatusSucceeded, Summary: "ok"}, m.LeaseToken); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := svc.GetItem(root, item.ID); got.Status != inbox.StatusAwaitingApproval {
		t.Fatalf("gate: %s", got.Status)
	}
	gate := ""
	for _, m := range fake.texts() {
		if strings.Contains(m, "plan candidates") {
			gate = m
		}
	}
	for _, want := range []string{"*2 plan candidates*", "*1 · claude*", "1. patch it", "*2 · glm*", "2. add tests", "`approve <n>`", "`revise <n>: <notes>`"} {
		if !strings.Contains(gate, want) {
			t.Errorf("candidates message missing %q:\n%s", want, gate)
		}
	}
	if !relay.Apply(root, item.ID, "approve") {
		t.Fatal("approve must be answered")
	}
	if got, _ := svc.GetItem(root, item.ID); got.Status != inbox.StatusAwaitingApproval || !strings.Contains(fake.last().text, "There are 2 candidates") {
		t.Fatalf("a bare approve must ask which: %s / %q", got.Status, fake.last().text)
	}
	if !relay.Apply(root, item.ID, "approve 3") || !strings.Contains(fake.last().text, "No candidate 3") {
		t.Fatalf("unknown number: %q", fake.last().text)
	}
	if !relay.Apply(root, item.ID, "approve glm: go with the rewrite\nwhy: it removes the global state") {
		t.Fatal("approve glm must be handled")
	}
	got, _ := svc.GetItem(root, item.ID)
	if got.Status != inbox.StatusApproved {
		t.Fatalf("approve glm: %s (%q)", got.Status, fake.last().text)
	}
	// The `why:` line is the reason, kept with the approval; the notes go
	// to the implementer without it.
	if !strings.Contains(got.Content, "go with the rewrite") || strings.Contains(got.Content, "global state") {
		t.Fatalf("the reason is not for the implementer:\n%s", got.Content)
	}
	if es, _ := svc.Approvals(approverCtx(), item.ID); len(es) == 0 || es[0].Reason != "it removes the global state" || es[0].Notes != "go with the rewrite" {
		t.Fatalf("the approval keeps the reason apart from the notes: %+v", es)
	}
	if n, r := splitWhy("why: a\nkeep it\n  Why:  b "); n != "keep it" || r != "a b" {
		t.Fatalf("splitWhy: %q %q", n, r)
	}
	plan, _ := plansSvc.GetPlan(root, item.PlanID)
	if len(plan.Items) != 3 || plan.Items[0].Title != "rewrite module" {
		t.Fatalf("glm's candidate must be the plan: %+v", plan.Items)
	}
}

// `second codex` in an item's thread queues a second opinion on the head
// waiting for approval; when it finishes, the verdict is posted back to the
// thread and the item stays in_review. Prose after the word isn't a command.
func TestRelaySecondOpinion(t *testing.T) {
	svc, runsSvc, plansSvc, fake, relay := relayStack(t)
	runsSvc.SetSecondOpinionNotifier(func(ctx context.Context, r runs.SecondOpinionResult) { relay.PostSecondOpinion(ctx, r) })
	root := context.Background()
	item := mustReachGate(t, svc, plansSvc, "second opinion")
	if _, err := svc.Approve(approverCtx(), item.ID, inbox.ApproveInput{}); err != nil {
		t.Fatal(err)
	}
	if err := recordRunWithHead(t, runsSvc, item.ID, "abc123def456"); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetSlackThread(root, item.ID, "900.1"); err != nil {
		t.Fatal(err)
	}
	if relay.Apply(root, item.ID, "second thoughts on this one") {
		t.Fatal("prose is not a command")
	}
	if !relay.Apply(root, item.ID, "second codex") {
		t.Fatal("second codex must be handled")
	}
	if last := fake.last().text; !strings.Contains(last, "Second opinion queued: `codex` reviews `abc123d`") {
		t.Fatalf("queued message: %q", last)
	}
	run, err := runsSvc.ClaimNext(root, runs.ClaimInput{WorkerID: "w-codex", Runners: []string{"codex"}, Workspaces: []string{"ws-a"}})
	if err != nil || run == nil || run.Stage != runs.StageSecondOpinion {
		t.Fatalf("claim: %+v %v", run, err)
	}
	if _, err := runsSvc.Report(root, run.ID, runs.ReportInput{WorkerID: "w-codex", Status: runs.StatusSucceeded, Verdict: "fail", Summary: "missing auth check",
		Findings: []runs.Finding{{Severity: "blocking", Text: "no checkAccess on the new action"}}}, run.LeaseToken); err != nil {
		t.Fatal(err)
	}
	last := fake.last().text
	if !strings.Contains(last, "⚠️ *Second opinion — codex @ abc123d*") || !strings.Contains(last, "no checkAccess on the new action") {
		t.Fatalf("result posted to the thread: %q", last)
	}
	if got, _ := svc.GetItem(root, item.ID); got.Status != inbox.StatusInReview {
		t.Fatalf("advisory: item must stay in_review, is %s", got.Status)
	}
	// Again with the same runner on the same head: refused without force.
	if !relay.Apply(root, item.ID, "second codex") || !strings.Contains(fake.last().text, "already reviewed head") {
		t.Fatalf("same runner, same head: %q", fake.last().text)
	}
	if !relay.Apply(root, item.ID, "second: codex force") || !strings.Contains(fake.last().text, "Second opinion queued") {
		t.Fatalf("force: %q", fake.last().text)
	}
}

// A `needs:` line in a capture names the labels the item needs of a worker;
// a `needs:` reply in the item's thread sets or clears them.
func TestRelayNeeds(t *testing.T) {
	rest, needs, found, err := captureNeeds("recount the bins\nafter the import\n  Needs: Stock , plant-2\nneeds: stock\nit needs: care")
	if err != nil || !found || strings.Join(needs, ",") != "plant-2,stock" || rest != "recount the bins\nafter the import\n\n\nit needs: care" {
		t.Fatalf("captureNeeds: %q %v %v %v", rest, needs, found, err)
	}
	// The first line is the title, whatever it says.
	if rest, needs, found, _ := captureNeeds("needs: a new index"); found || needs != nil || rest != "needs: a new index" {
		t.Fatalf("a first line is never a needs line: %q %v %v", rest, needs, found)
	}
	for _, bad := range []string{"x\nneeds:", "x\nneeds: -", "x\nneeds: two words", "x\nneeds: a,b,c,d,e,f,g,h,i"} {
		if _, _, found, err := captureNeeds(bad); !found || err == nil {
			t.Fatalf("%q must be refused: found %v err %v", bad, found, err)
		}
	}

	svc, runsSvc, _, fake, relay := relayStack(t)
	root := context.Background()
	captured := func() []inbox.Item {
		t.Helper()
		items, err := svc.ListItems(root, "ws-a", "", "slack-new", "")
		if err != nil {
			t.Fatal(err)
		}
		return items
	}

	// A list that does not pass creates nothing, and says why.
	if !relay.TopLevel(root, "new: recount the bins\nneeds: two words", "900.1") {
		t.Fatal("capture must be handled")
	}
	if n := len(captured()); n != 0 || !strings.Contains(fake.last().text, "Nothing created") {
		t.Fatalf("an invalid needs line: %d items, %q", n, fake.last().text)
	}

	// No worker holds the label: the item is created, with a warning.
	if !relay.TopLevel(root, "new: recount the bins\nneeds: Stock\nafter the import #solo", "900.2") {
		t.Fatal("capture must be handled")
	}
	items := captured()
	if len(items) != 1 || strings.Join(items[0].Needs, ",") != "stock" || items[0].Title != "recount the bins" || items[0].Agents != inbox.AgentsSolo {
		t.Fatalf("captured: %+v", items)
	}
	if full, _ := svc.GetItem(root, items[0].ID); strings.Contains(strings.ToLower(full.Content), "needs:") || !strings.Contains(full.Content, "recount the bins\n\nafter the import #solo") {
		t.Fatalf("the needs line is taken out of the content: %q", full.Content)
	}
	msg := fake.last().text
	if !strings.Contains(msg, "Queued in `ws-a` · needs `stock` · one agent") || !strings.Contains(msg, "No worker serving `ws-a` has `stock`") {
		t.Fatalf("confirmation: %q", msg)
	}
	id := items[0].ID

	// A worker that serves the workspace gets the label: no warning.
	if _, err := runsSvc.ClaimNext(root, runs.ClaimInput{WorkerID: "w-plain", Workspaces: []string{"ws-a"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := runsSvc.ClaimNext(root, runs.ClaimInput{WorkerID: "w-stock", Workspaces: []string{"ws-a"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := runsSvc.SetWorkerLabels(approverCtx(), "w-stock", runs.LabelsInput{Labels: []string{"stock"}}); err != nil {
		t.Fatal(err)
	}
	if !relay.TopLevel(root, "new: count again\nneeds: stock", "900.3") {
		t.Fatal("capture must be handled")
	}
	if msg := fake.last().text; !strings.Contains(msg, "needs `stock`") || strings.Contains(msg, "No worker") {
		t.Fatalf("a labelled worker serves the workspace: %q", msg)
	}

	// In the thread: show, set (at once, mid-run too), refuse, clear.
	if !relay.Apply(root, id, "needs") || !strings.Contains(fake.last().text, "needs a worker with `stock`") {
		t.Fatalf("needs shows the labels: %q", fake.last().text)
	}
	if !relay.Apply(root, id, "needs: plant-2, Stock") {
		t.Fatal("a needs reply must be handled")
	}
	if got, _ := svc.GetItem(root, id); strings.Join(got.Needs, ",") != "plant-2,stock" {
		t.Fatalf("needs applies at once: %v", got.Needs)
	}
	if msg := fake.last().text; !strings.Contains(msg, "now needs a worker with `plant-2`, `stock`") || !strings.Contains(msg, "No worker serving `ws-a` has `plant-2`, `stock`") {
		t.Fatalf("set: %q", msg)
	}
	if !relay.Apply(root, id, "needs: two words") || !strings.Contains(fake.last().text, "Not applied") {
		t.Fatalf("an invalid list: %q", fake.last().text)
	}
	if got, _ := svc.GetItem(root, id); strings.Join(got.Needs, ",") != "plant-2,stock" {
		t.Fatalf("a refused list changes nothing: %v", got.Needs)
	}
	if !relay.Apply(root, id, "needs: -") || !strings.Contains(fake.last().text, "needs no label now") {
		t.Fatalf("clear: %q", fake.last().text)
	}
	if got, _ := svc.GetItem(root, id); len(got.Needs) != 0 {
		t.Fatalf("needs: - clears: %v", got.Needs)
	}
	if !relay.Apply(root, id, "needs") || !strings.Contains(fake.last().text, "needs no label:") {
		t.Fatalf("needs shows none: %q", fake.last().text)
	}

	// The change is the approver's, audited as an edit from Slack.
	entries, err := svc.Timeline(approverCtx(), id)
	if err != nil {
		t.Fatal(err)
	}
	edits := 0
	for _, e := range entries {
		if e.Action == "inbox.edit" && e.Via == audit.ViaSlack && strings.Contains(e.Notes, "needs") {
			edits++
		}
	}
	if edits != 2 {
		t.Fatalf("two audited needs edits from Slack, got %d: %+v", edits, entries)
	}

	// "needs" at the start of a sentence is conversation: no change, no hint.
	sent := len(fake.texts())
	for _, prose := range []string{"needs a rebase first", "needs review", "needs more thought: the import is slow"} {
		if relay.Apply(root, id, prose) {
			t.Fatalf("%q is conversation", prose)
		}
	}
	if got := len(fake.texts()); got != sent {
		t.Fatalf("conversation gets no reply: %v", fake.texts()[sent:])
	}
	if !strings.Contains(slackHelp, "`needs: <label>") {
		t.Fatal("help names the needs reply")
	}
}

// `#auto` in a capture and `auto: on|off` in the thread switch the item's
// automatic plan approval; a plan approved automatically is announced as
// such (never as a gate waiting for the approver), and a held one says why.
func TestRelayAutoApprove(t *testing.T) {
	if !captureAuto("bump the deps #Auto") || captureAuto("auto mode") {
		t.Fatal("captureAuto reads the hashtag only")
	}
	if tags := captureTags("bump #auto #php"); strings.Join(tags, ",") != "slack-new,php" {
		t.Fatalf("#auto is not a tag: %v", tags)
	}
	svc, runsSvc, plansSvc, fake, relay := relayStack(t)
	root := context.Background()
	if !relay.TopLevel(root, "new: bump the dependencies #auto", "950.1") {
		t.Fatal("capture must be handled")
	}
	items, err := svc.ListItems(root, "ws-a", "", "slack-new", "")
	if err != nil || len(items) != 1 || !items[0].AutoApprovePlan {
		t.Fatalf("captured with #auto: %+v %v", items, err)
	}
	if !strings.Contains(fake.last().text, "plan approved automatically when it has no questions") {
		t.Fatalf("the confirmation says it: %q", fake.last().text)
	}
	id := items[0].ID

	// The planner writes a plan without a question: approved, announced as
	// approved, and the gate's "Plan ready" never posted.
	sent := len(fake.texts())
	workers := 0
	planRun := func(itemID string, ask bool) {
		t.Helper()
		// A worker of its own per claim: another item's implementation may
		// be queued first, and stays with the worker that took it.
		var claimed *runs.Run
		for range 4 {
			workers++
			c, err := runsSvc.ClaimNext(root, runs.ClaimInput{WorkerID: fmt.Sprintf("w%d", workers), Workspaces: []string{"ws-a"}})
			if err != nil || c == nil {
				t.Fatalf("plan run: %+v %v", c, err)
			}
			if c.ItemID == itemID && c.Stage == runs.StagePlan {
				claimed = c
				break
			}
		}
		if claimed == nil {
			t.Fatal("no plan run for the item")
		}
		cur, _ := svc.GetItem(root, itemID)
		planID := cur.PlanID
		if planID == "" {
			plan, err := plansSvc.CreatePlan(root, plans.CreatePlanInput{WorkspaceID: "ws-a", Name: "p", AuthorAgentID: "w"})
			if err != nil {
				t.Fatal(err)
			}
			planID = plan.ID
			if _, err := plansSvc.AddItem(root, planID, plans.CreateItemInput{Title: "bump the router"}); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.LinkPlan(root, itemID, planID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := plansSvc.CreateRevision(root, planID, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); err != nil {
			t.Fatal(err)
		}
		if ask {
			if _, err := relayQAs[svc].Ask(root, qa.AskInput{WorkspaceID: "ws-a", ItemID: itemID, RunID: claimed.ID, Asker: qa.AskerPlanner,
				SubjectKind: "base", Subject: "base1", Questions: []itemtext.Question{{Text: "Take the new major?", Options: []string{"yes", "no"}}}}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := runsSvc.Report(root, claimed.ID, runs.ReportInput{WorkerID: claimed.WorkerID, Status: runs.StatusSucceeded, Branch: "agent/deps"}, claimed.LeaseToken); err != nil {
			t.Fatal(err)
		}
	}
	planRun(id, false)
	if got, _ := svc.GetItem(root, id); got.Status != inbox.StatusApproved {
		t.Fatalf("approved automatically: %s", got.Status)
	}
	posted := strings.Join(fake.texts()[sent:], "\n---\n")
	if !strings.Contains(posted, "✅ *Plan approved automatically*") || !strings.Contains(posted, "bump the router") ||
		!strings.Contains(posted, "the implementation starts now") || strings.Contains(posted, "Plan ready") || strings.Contains(posted, "`approve`") {
		t.Fatalf("announced as approved, never as a waiting gate:\n%s", posted)
	}

	// The thread switch: shown, off, refused word, on, and prose left alone.
	other := mustRelayItem(t, svc, "another")
	if err := svc.UpdateItem(approverCtx(), other.ID, inbox.UpdateInput{}); err != nil {
		t.Fatal(err)
	}
	if !relay.Apply(root, other.ID, "auto") || !strings.Contains(fake.last().text, "waits for you") {
		t.Fatalf("auto shows it: %q", fake.last().text)
	}
	if !relay.Apply(root, other.ID, "auto: on") {
		t.Fatal("auto: on must be handled")
	}
	if got, _ := svc.GetItem(root, other.ID); !got.AutoApprovePlan {
		t.Fatal("auto: on switches it on")
	}
	if !relay.Apply(root, other.ID, "auto: maybe") || !strings.Contains(fake.last().text, "Not applied") {
		t.Fatalf("a word that is not on or off: %q", fake.last().text)
	}
	if !relay.Apply(root, other.ID, "auto: off") || !strings.Contains(fake.last().text, "waits for you now") {
		t.Fatalf("auto: off: %q", fake.last().text)
	}
	if got, _ := svc.GetItem(root, other.ID); got.AutoApprovePlan {
		t.Fatal("auto: off switches it off")
	}
	before := len(fake.texts())
	if relay.Apply(root, other.ID, "auto deploy is down") || len(fake.texts()) != before {
		t.Fatal("a sentence that starts with auto is conversation")
	}

	// The planner asks: the gate is posted, and says why it was not
	// approved automatically.
	if !relay.TopLevel(root, "new: bump again #auto", "950.2") {
		t.Fatal("capture must be handled")
	}
	all, _ := svc.ListItems(root, "ws-a", "", "slack-new", "")
	asked := ""
	for _, it := range all {
		if it.Title == "bump again #auto" {
			asked = it.ID
		}
	}
	sent = len(fake.texts())
	planRun(asked, true)
	posted = strings.Join(fake.texts()[sent:], "\n---\n")
	if !strings.Contains(posted, "🧭 *Plan ready*") || !strings.Contains(posted, "_Not approved automatically: the planner asked 1 question._") {
		t.Fatalf("the gate says why it waits:\n%s", posted)
	}
	if !strings.Contains(slackHelp, "`auto: on`") || !strings.Contains(slackHelp, "`#auto`") {
		t.Fatal("help names the switch")
	}
}

// `new: template <name>` starts the item from a template; what follows the
// name is added to its text.
func TestRelayTemplateCapture(t *testing.T) {
	svc, _, _, fake, relay := relayStack(t)
	svc.SetTemplates(func(_ context.Context, ws, name string) (*inbox.ItemTemplate, error) {
		if name != "deps" {
			return nil, fmt.Errorf("%w: %s", inbox.ErrTemplateNotFound, name)
		}
		return &inbox.ItemTemplate{Name: "deps", Rev: "r1", Title: "Update the dependencies ({year})", Brief: "Bump them.", Needs: []string{"stock"}, AutoApprovePlan: true}, nil
	})
	root := context.Background()
	if !relay.TopLevel(root, "new: template deps the router stays on 4\nneeds: plant-2", "960.1") {
		t.Fatal("capture must be handled")
	}
	items, _ := svc.ListItems(root, "ws-a", "", "", "")
	if len(items) != 1 {
		t.Fatalf("one item: %+v", items)
	}
	it, _ := svc.GetItem(root, items[0].ID)
	if it.Template != "deps" || !strings.HasPrefix(it.Title, "Update the dependencies (") || !it.AutoApprovePlan ||
		strings.Join(it.Needs, ",") != "plant-2" || !strings.HasPrefix(it.Content, "Bump them.\n\nthe router stays on 4") {
		t.Fatalf("from the template, the needs line the capture's own: %+v\n%s", it, it.Content)
	}
	if !strings.Contains(fake.last().text, "from template `deps`") {
		t.Fatalf("the confirmation names the template: %q", fake.last().text)
	}
	// A template the workspace does not hold: an ordinary capture.
	if !relay.TopLevel(root, "new: template literals break the build", "960.2") || !strings.Contains(fake.last().text, "Queued") || strings.Contains(fake.last().text, "from template") {
		t.Fatalf("an ordinary capture that starts with the word: %q", fake.last().text)
	}
	if items, _ := svc.ListItems(root, "ws-a", "", "", ""); len(items) != 2 {
		t.Fatalf("both captures are items: %d", len(items))
	}
	if !strings.Contains(slackHelp, "template <name>") {
		t.Fatal("help names it")
	}
}

// The watcher's weekly digest: one line per open proposal, agent text made
// safe, the rest counted.
func TestRelayWatchDigest(t *testing.T) {
	_, _, _, fake, relay := relayStack(t)
	entries := []watch.DigestEntry{{Target: "config", Name: "check_timeout", Change: "20m <!channel>", Count: 3, Items: 2}}
	for i := 0; i < watch.MaxDigestEntries+1; i++ {
		entries = append(entries, watch.DigestEntry{Target: "brief", Name: fmt.Sprintf("b%d", i), Change: "x"})
	}
	relay.WatchDigest(context.Background(), watch.Digest{WorkspaceID: "acme/demo", Entries: entries})
	got := fake.last().text
	for _, want := range []string{"`acme/demo`: 12 open proposals", "config `check_timeout`: 20m &lt;!channel&gt;", "_(proposed 3× on 2 items)_", "…and 2 more", "Watcher view"} {
		if !strings.Contains(got, want) {
			t.Fatalf("digest lacks %q:\n%s", want, got)
		}
	}
}
