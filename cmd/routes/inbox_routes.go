package routes

import (
	"net/http"

	"github.com/martinsuchenak/skopos/internal/inbox"
)

func init() {
	RegisterInbox(registerInboxRoutes)
}

func registerInboxRoutes(mux *http.ServeMux, h *inbox.Handler) {
	mux.HandleFunc("POST /api/inbox", h.CreateItem)
	mux.HandleFunc("GET /api/inbox", h.ListItems)
	mux.HandleFunc("POST /api/inbox/reorder", h.Reorder)
	mux.HandleFunc("GET /api/inbox/{id}", h.GetItem)
	mux.HandleFunc("PATCH /api/inbox/{id}", h.UpdateItem)
	mux.HandleFunc("POST /api/inbox/{id}/claim", h.Claim)
	mux.HandleFunc("POST /api/inbox/{id}/convert", h.Convert)
	mux.HandleFunc("POST /api/inbox/{id}/discard", h.Discard)
	mux.HandleFunc("POST /api/inbox/{id}/restore", h.Restore)
	mux.HandleFunc("POST /api/inbox/{id}/complete", h.Complete)
	mux.HandleFunc("POST /api/inbox/{id}/reopen", h.Reopen)
	// Agent-pipeline workflow (docs/design/agent-pipeline.md §1). Human
	// actions are approver-gated in the service; transition is the
	// executor's system path.
	mux.HandleFunc("POST /api/inbox/{id}/queue", h.Queue)
	mux.HandleFunc("POST /api/inbox/{id}/review", h.ReviewBranch)
	mux.HandleFunc("POST /api/inbox/{id}/approve", h.Approve)
	mux.HandleFunc("POST /api/inbox/{id}/request-changes", h.RequestChanges)
	mux.HandleFunc("POST /api/inbox/{id}/retry", h.Retry)
	mux.HandleFunc("POST /api/inbox/{id}/second-opinion", h.SecondOpinion)
	mux.HandleFunc("POST /api/inbox/{id}/reject", h.Reject)
	mux.HandleFunc("POST /api/inbox/{id}/mark-done", h.MarkDone)
	mux.HandleFunc("POST /api/inbox/{id}/transition", h.Transition)
	mux.HandleFunc("PUT /api/inbox/{id}/outcome", h.PutOutcome)
	mux.HandleFunc("GET /api/inbox/{id}/outcome", h.GetOutcome)
	// Outcome checks: workers look up signed-off items' pull requests.
	// Under /api/workers (the runs area) like the rest of a worker's calls.
	mux.HandleFunc("POST /api/workers/{id}/outcome-checks", h.ClaimOutcomeChecks)
	mux.HandleFunc("POST /api/workers/{id}/outcome-checks/{item}", h.ReportOutcomeCheck)
	mux.HandleFunc("PUT /api/inbox/{id}/branch-tip", h.PutBranchTip)
	mux.HandleFunc("POST /api/inbox/{id}/check-commits", h.CheckCommits)
	mux.HandleFunc("POST /api/inbox/{id}/amend-plan", h.AmendPlan)
	mux.HandleFunc("POST /api/inbox/{id}/link-plan", h.LinkPlan)
	mux.HandleFunc("GET /api/inbox/{id}/timeline", h.Timeline)
	mux.HandleFunc("GET /api/inbox/{id}/state", h.State)
	mux.HandleFunc("GET /api/inbox/{id}/report", h.Report)
	mux.HandleFunc("GET /api/inbox/summary", h.Summary)
	mux.HandleFunc("POST /api/inbox/card", h.Card)
	mux.HandleFunc("GET /api/inbox/questions", h.SearchQuestions)
	mux.HandleFunc("GET /api/inbox/questions/summary", h.QuestionSummary)
	mux.HandleFunc("GET /api/inbox/{id}/questions", h.Questions)
	mux.HandleFunc("GET /api/inbox/{id}/findings", h.ItemFindings)
	mux.HandleFunc("GET /api/inbox/{id}/plans", h.ItemPlans)
	mux.HandleFunc("POST /api/inbox/{id}/findings/{finding}/waive", h.WaiveFinding)
	mux.HandleFunc("POST /api/inbox/{id}/answers", h.Answer)
	mux.HandleFunc("GET /api/inbox/{id}/approvals", h.Approvals)
	mux.HandleFunc("DELETE /api/inbox/{id}", h.DeleteItem)
	mux.HandleFunc("DELETE /api/inbox", h.Purge)
}
