package watch

import (
	"context"
	"testing"

	"github.com/martinsuchenak/skopos/internal/auth"

	"github.com/martinsuchenak/skopos/internal/runs"
)

func TestRefreshGivesOldProposalsAValue(t *testing.T) {
	e := newApplyEnv(t)
	bg := context.Background()
	old := e.propose(t, "", map[string]any{"target": "pipeline", "name": "review", "change": "codex reviews"})
	e.propose(t, "", map[string]any{"target": "repository", "name": "AGENTS.md", "change": "a line"})
	e.propose(t, "period", map[string]any{"target": "config", "name": "checks", "change": "task check"})

	items, err := e.svc.RefreshList(as(approver("ws")), "ws")
	if err != nil || len(items) != 1 || items[0].ItemID != old.ItemID || items[0].Proposals != 1 || items[0].Watching {
		t.Fatalf("only a work item's brief/config/pipeline proposal without a value: %+v %v", items, err)
	}
	if _, err := e.svc.Refresh(as(reader()), "ws", "", "dashboard"); err == nil {
		t.Fatal("a refresh needs the approver permission")
	}
	res, err := e.svc.Refresh(as(approver("ws")), "ws", "", "dashboard")
	if err != nil || len(res.Queued) != 1 || res.Queued[0].ItemID != old.ItemID {
		t.Fatalf("refresh: %+v %v", res, err)
	}
	items, _ = e.svc.RefreshList(as(approver("ws")), "ws")
	if len(items) != 1 || !items[0].Watching {
		t.Fatalf("the item is being watched: %+v", items)
	}
	again, err := e.svc.Refresh(as(approver("ws")), "ws", "", "dashboard")
	if err != nil || len(again.Queued) != 0 || len(again.Skipped) != 1 {
		t.Fatalf("a second refresh leaves the watch alone: %+v %v", again, err)
	}

	// The watch reads the old proposal and proposes it again with a value.
	tv, err := e.svc.toValue(bg, old.ItemID)
	if err != nil || len(tv) != 1 || tv[0].ID != old.ID {
		t.Fatalf("to_value: %+v %v", tv, err)
	}
	record(t, e.conn, &runs.Run{ID: res.Queued[0].RunID, WorkspaceID: "ws", ItemID: old.ItemID, Stage: runs.StageWatch}, map[string]any{"summary": "s",
		"proposals": []map[string]any{{"target": "pipeline", "name": "review", "change": "codex reviews", "same_as": old.ID,
			"value": `{"stages":{"review":{"members":[{"runner":"codex"}]}}}`}}})
	if _, err := e.conn.Exec(`UPDATE runs SET status = 'succeeded' WHERE id = ?`, res.Queued[0].RunID); err != nil {
		t.Fatal(err)
	}
	if items, _ = e.svc.RefreshList(as(approver("ws")), "ws"); len(items) != 0 {
		t.Fatalf("a proposal with a value repeats it now: %+v", items)
	}
	if tv, _ = e.svc.toValue(bg, old.ItemID); len(tv) != 0 {
		t.Fatalf("nothing left to value: %+v", tv)
	}
	all, _ := e.svc.ForItem(bg, old.ItemID)
	var fresh *Proposal
	for i := range all.Proposals {
		if all.Proposals[i].SameAs == old.ID {
			fresh = &all.Proposals[i]
		}
	}
	if fresh == nil || len(fresh.Value) == 0 {
		t.Fatalf("the new proposal: %+v", all.Proposals)
	}
	if _, err := e.svc.Accept(as(approver("ws")), fresh.ID, "", "dashboard", ApplyInput{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.proposal(bg, old.ID); got.State != StateAccepted {
		t.Fatalf("accepting the new one settles the old: %s", got.State)
	}
}

// reader has the workspace in scope without the approver permission.
func reader() *auth.Principal {
	p := approver("ws")
	p.Approver = false
	return p
}
