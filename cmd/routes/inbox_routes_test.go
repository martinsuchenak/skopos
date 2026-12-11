package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/martinsuchenak/skopos/internal/inbox"
	"github.com/martinsuchenak/skopos/internal/integrations"
)

type noopInboxStore struct{}

func (s *noopInboxStore) CreateItem(context.Context, inbox.Item) error { return nil }
func (s *noopInboxStore) GetItem(_ context.Context, _ string) (*inbox.Item, error) {
	return nil, inbox.ErrNotFound
}
func (s *noopInboxStore) ListItems(context.Context, string, string, string, string) ([]inbox.Item, error) {
	return nil, nil
}
func (s *noopInboxStore) ItemsByPriority(context.Context, string, int) ([]inbox.Item, error) {
	return nil, nil
}
func (s *noopInboxStore) ItemOwner(_ context.Context, _ string) (string, string, error) {
	return "", "", inbox.ErrNotFound
}
func (s *noopInboxStore) ItemWorkspace(_ context.Context, _ string) (string, error) {
	return "", inbox.ErrNotFound
}
func (s *noopInboxStore) PlanWorkspace(_ context.Context, _ string) (string, error) {
	return "", inbox.ErrNotFound
}
func (s *noopInboxStore) SetSlackThread(context.Context, string, string) error       { return nil }
func (s *noopInboxStore) SetAgents(context.Context, string, string, time.Time) error { return nil }
func (s *noopInboxStore) SetBranchRef(context.Context, string, string, string, time.Time) error {
	return nil
}
func (s *noopInboxStore) SetFlow(context.Context, string, string, time.Time) error { return nil }
func (s *noopInboxStore) PutOutcome(context.Context, string, inbox.Outcome) error  { return nil }
func (s *noopInboxStore) PutBranchTip(context.Context, string, string, *inbox.BranchTip) error {
	return nil
}
func (s *noopInboxStore) GetOutcome(context.Context, string) (*inbox.Outcome, error) {
	return nil, nil
}
func (s *noopInboxStore) ClaimOutcomeChecks(context.Context, []string, string, string, time.Time, int) ([]inbox.OutcomeCheck, error) {
	return nil, nil
}
func (s *noopInboxStore) OutcomeCheckHeld(context.Context, string, string, string) (bool, error) {
	return false, nil
}
func (s *noopInboxStore) RescheduleOutcomeCheck(context.Context, string, time.Time, time.Time) error {
	return nil
}
func (s *noopInboxStore) FailOutcomeCheck(context.Context, string, string, time.Time, int, bool) error {
	return nil
}
func (s *noopInboxStore) DropOutcomeCheck(context.Context, string) error { return nil }
func (s *noopInboxStore) ItemPRURL(context.Context, string) string       { return "" }
func (s *noopInboxStore) SetAutoApprove(context.Context, string, string, time.Time) error {
	return nil
}
func (s *noopInboxStore) SetExternalURL(context.Context, string, string, time.Time) error {
	return nil
}

func (s *noopInboxStore) SetNeeds(context.Context, string, []string, time.Time) error {
	return nil
}
func (s *noopInboxStore) EventDB() integrations.DB { return nil }
func (s *noopInboxStore) ListFiltered(context.Context, inbox.ListFilter) ([]inbox.Item, error) {
	return nil, nil
}
func (s *noopInboxStore) ItemForSlackThread(_ context.Context, _ string) (*inbox.Item, error) {
	return nil, inbox.ErrNotFound
}
func (s *noopInboxStore) UpdateItem(context.Context, string, string, string, string, string, *int, time.Time) error {
	return nil
}
func (s *noopInboxStore) ReorderItems(context.Context, []string, time.Time) error { return nil }
func (s *noopInboxStore) RestoreItem(context.Context, string, time.Time) error    { return nil }
func (s *noopInboxStore) ReopenItem(context.Context, string, time.Time) error     { return nil }
func (s *noopInboxStore) ClaimedByKey(context.Context, string) (string, bool, error) {
	return "", false, nil
}
func (s *noopInboxStore) ClaimItem(context.Context, string, string, string, time.Time) error {
	return nil
}
func (s *noopInboxStore) ReleaseItem(context.Context, string, time.Time) error { return nil }
func (s *noopInboxStore) ConvertItem(context.Context, string, string, time.Time) error {
	return nil
}
func (s *noopInboxStore) SetStatus(context.Context, string, inbox.Status, time.Time) error {
	return nil
}
func (s *noopInboxStore) CompleteForPlan(_ context.Context, _ string, _ time.Time) (int64, error) {
	return 0, nil
}
func (s *noopInboxStore) DeleteItem(context.Context, string) error { return nil }
func (s *noopInboxStore) DeleteByFilter(_ context.Context, _ string, _ inbox.Status) (int64, error) {
	return 0, nil
}
func (s *noopInboxStore) RunInTx(ctx context.Context, fn func(inbox.Store) error) error {
	return fn(s)
}

// The two new inbox routes must coexist with the by-id/POST routes in the
// Go 1.22 mux — dispatch proves the patterns stay distinct.
func TestInboxCompleteAndPurgeRouteDispatch(t *testing.T) {
	mux := http.NewServeMux()
	registerInboxRoutes(mux, inbox.NewHandler(inbox.NewService(&noopInboxStore{}), testAuth("k")))

	r := httptest.NewRequest(http.MethodPost, "/api/inbox/item-1/complete", nil)
	r.Header.Set("Authorization", "Bearer k")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	// 404 is the noop store's domain response (unknown item) — it proves
	// the route dispatched; only 405 would mean a routing miss.
	if w.Code == http.StatusMethodNotAllowed {
		t.Fatalf("complete route did not dispatch: %d", w.Code)
	}

	r = httptest.NewRequest(http.MethodDelete, "/api/inbox?workspace_id=ws-a&status=done", nil)
	r.Header.Set("Authorization", "Bearer k")
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 from purge route, got %d: %s", w.Code, w.Body.String())
	}
}

func (s *noopInboxStore) SetItemPlan(_ context.Context, _, _ string, _ time.Time) error { return nil }

func (s *noopInboxStore) ItemsByPlan(_ context.Context, _ string) ([]inbox.Item, error) {
	return nil, nil
}
