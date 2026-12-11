package watch

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/inbox"
	"github.com/martinsuchenak/skopos/internal/rest"
	"github.com/martinsuchenak/skopos/internal/runs"
)

// Handler serves the watcher's endpoints.
type Handler struct{ service *Service }

func NewHandler(s *Service) *Handler { return &Handler{service: s} }

func respond(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, inbox.ErrNotFound), errors.Is(err, runs.ErrNotFound):
		rest.RespondError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrInvalidInput), errors.Is(err, runs.ErrInvalidInput), errors.Is(err, inbox.ErrInvalidInput):
		rest.RespondError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrConflict):
		rest.RespondError(w, http.StatusConflict, err.Error())
	case errors.Is(err, auth.ErrApproverRequired), errors.Is(err, auth.ErrOutOfScope), errors.Is(err, auth.ErrRootRequired):
		rest.RespondError(w, http.StatusForbidden, err.Error())
	default:
		rest.InternalError(w, err)
	}
}

type runRequest struct {
	Runner string `json:"runner"`
}

// Run handles POST /api/inbox/{id}/watch: a watch of a closed item now.
func (h *Handler) Run(w http.ResponseWriter, r *http.Request) {
	var req runRequest
	if r.ContentLength > 0 {
		if err := rest.DecodeJSON(w, r, &req); err != nil {
			rest.RespondError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	run, err := h.service.RunNow(r.Context(), r.PathValue("id"), req.Runner, rest.Via(r))
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusCreated, map[string]any{"run_id": run.ID, "runner": run.Runner})
}

// Period handles POST /api/watch/period: a watch over the items a
// workspace closed in the last seven days, now.
func (h *Handler) Period(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WorkspaceID string `json:"workspace_id"`
		Runner      string `json:"runner"`
	}
	if err := rest.DecodeJSON(w, r, &req); err != nil {
		rest.RespondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	run, err := h.service.RunPeriod(r.Context(), req.WorkspaceID, req.Runner, rest.Via(r))
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusCreated, map[string]any{"run_id": run.ID, "runner": run.Runner, "item_id": run.ItemID})
}

// Item handles GET /api/inbox/{id}/watch: the watcher's runs,
// observations and proposals for an item.
func (h *Handler) Item(w http.ResponseWriter, r *http.Request) {
	v, err := h.service.ForItem(r.Context(), r.PathValue("id"))
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, v)
}

// List handles GET /api/watch/proposals?workspace_id=&state=.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	ps, err := h.service.List(r.Context(), r.URL.Query().Get("workspace_id"), r.URL.Query().Get("state"))
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, map[string]any{"proposals": ps})
}

// Stats handles GET /api/watch/stats?workspace_id=.
func (h *Handler) Stats(w http.ResponseWriter, r *http.Request) {
	st, err := h.service.Stats(r.Context(), r.URL.Query().Get("workspace_id"))
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, st)
}

// Baseline handles GET /api/watch/baseline?workspace_id=&months=.
func (h *Handler) Baseline(w http.ResponseWriter, r *http.Request) {
	months := 0
	if v := r.URL.Query().Get("months"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			rest.RespondError(w, http.StatusBadRequest, "months must be a positive number")
			return
		}
		months = n
	}
	ms, err := h.service.Baseline(r.Context(), r.URL.Query().Get("workspace_id"), months)
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, map[string]any{"months": ms})
}

type decideRequest struct {
	Note string `json:"note"`
}

// Accept handles POST /api/watch/proposals/{id}/accept.
func (h *Handler) Accept(w http.ResponseWriter, r *http.Request) { h.decide(w, r, h.service.Accept) }

// Dismiss handles POST /api/watch/proposals/{id}/dismiss.
func (h *Handler) Dismiss(w http.ResponseWriter, r *http.Request) { h.decide(w, r, h.service.Dismiss) }

func (h *Handler) decide(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, id, note, via string) (*Proposal, error)) {
	var req decideRequest
	if r.ContentLength > 0 {
		if err := rest.DecodeJSON(w, r, &req); err != nil {
			rest.RespondError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	p, err := fn(r.Context(), r.PathValue("id"), req.Note, rest.Via(r))
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, p)
}
