package watch

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/inbox"
	"github.com/martinsuchenak/skopos/internal/pipeline"
	"github.com/martinsuchenak/skopos/internal/repoprobe"
	"github.com/martinsuchenak/skopos/internal/rest"
	"github.com/martinsuchenak/skopos/internal/runs"
	"github.com/martinsuchenak/skopos/internal/wsconfig"
)

// Handler serves the watcher's endpoints.
type Handler struct{ service *Service }

func NewHandler(s *Service) *Handler { return &Handler{service: s} }

func respond(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, inbox.ErrNotFound), errors.Is(err, runs.ErrNotFound):
		rest.RespondError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrInvalidInput), errors.Is(err, runs.ErrInvalidInput), errors.Is(err, inbox.ErrInvalidInput),
		errors.Is(err, wsconfig.ErrInvalid), errors.Is(err, pipeline.ErrInvalidInput):
		rest.RespondError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrConflict), errors.Is(err, wsconfig.ErrConflict), errors.Is(err, pipeline.ErrConflict):
		rest.RespondError(w, http.StatusConflict, err.Error())
	case errors.Is(err, auth.ErrApproverRequired), errors.Is(err, auth.ErrOutOfScope), errors.Is(err, auth.ErrRootRequired),
		errors.Is(err, auth.ErrAdminRequired), errors.Is(err, ErrCannotApply):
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

// RefreshList handles GET /api/watch/refresh?workspace_id=: the items
// whose open proposals have no value yet.
func (h *Handler) RefreshList(w http.ResponseWriter, r *http.Request) {
	items, err := h.service.RefreshList(r.Context(), r.URL.Query().Get("workspace_id"))
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, map[string]any{"items": items})
}

// Refresh handles POST /api/watch/refresh: a watch of each of those items,
// asked to propose them again with their value.
func (h *Handler) Refresh(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WorkspaceID string `json:"workspace_id"`
		Runner      string `json:"runner"`
	}
	if err := rest.DecodeJSON(w, r, &req); err != nil {
		rest.RespondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := h.service.Refresh(r.Context(), req.WorkspaceID, req.Runner, rest.Via(r))
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, res)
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
	// Accept only: whether to apply the proposal's value (nil = when it
	// has one), the person's edit of it, and the preview's token.
	Apply *bool           `json:"apply"`
	Value json.RawMessage `json:"value"`
	Token string          `json:"token"`
}

// Accept handles POST /api/watch/proposals/{id}/accept.
func (h *Handler) Accept(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, func(ctx context.Context, id, via string, req decideRequest) (*Proposal, error) {
		return h.service.Accept(ctx, id, req.Note, via, ApplyInput{Apply: req.Apply, Value: req.Value, Token: req.Token})
	})
}

// Dismiss handles POST /api/watch/proposals/{id}/dismiss.
func (h *Handler) Dismiss(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, func(ctx context.Context, id, via string, req decideRequest) (*Proposal, error) {
		return h.service.Dismiss(ctx, id, req.Note, via)
	})
}

func (h *Handler) decide(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, id, via string, req decideRequest) (*Proposal, error)) {
	var req decideRequest
	if r.ContentLength > 0 {
		if err := rest.DecodeJSON(w, r, &req); err != nil {
			rest.RespondError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	p, err := fn(r.Context(), r.PathValue("id"), rest.Via(r), req)
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, p)
}

// Preview handles POST /api/watch/proposals/{id}/preview: what accepting
// the proposal would apply, with the person's edit of the value when the
// body carries one.
func (h *Handler) Preview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Value json.RawMessage `json:"value"`
	}
	if r.ContentLength > 0 {
		if err := rest.DecodeJSON(w, r, &req); err != nil {
			rest.RespondError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	pv, err := h.service.PreviewApply(r.Context(), r.PathValue("id"), req.Value)
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, pv)
}

// Setup handles GET /api/workspaces/{id}/setup: whether the workspace is
// set up, and its setup proposals.
func (h *Handler) Setup(w http.ResponseWriter, r *http.Request) {
	v, err := h.service.Setup(r.Context(), r.PathValue("id"))
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, v)
}

// ProposeSetup handles POST /api/workspaces/{id}/setup: propose the
// workspace's setup now, from a repository probe the body carries (or the
// one on record).
func (h *Handler) ProposeSetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Probe *repoprobe.Proposal `json:"probe"`
	}
	if r.ContentLength > 0 {
		if err := rest.DecodeJSON(w, r, &req); err != nil {
			rest.RespondError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	v, err := h.service.ProposeSetup(r.Context(), r.PathValue("id"), req.Probe, rest.Via(r))
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, v)
}

// ClaimSetupProbes handles POST /api/workers/{id}/setup-probes: the
// workspaces the worker names that wait for a repository probe.
func (h *Handler) ClaimSetupProbes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Workspaces []string `json:"workspaces"`
	}
	if err := rest.DecodeJSON(w, r, &req); err != nil {
		rest.RespondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	probes, err := h.service.ClaimSetupProbes(r.Context(), r.PathValue("id"), req.Workspaces)
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, map[string]any{"probes": probes})
}

// ReportSetupProbe handles POST /api/workers/{id}/setup-probes/{workspace}:
// the probe of a workspace the worker holds, or why it failed.
func (h *Handler) ReportSetupProbe(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Probe *repoprobe.Proposal `json:"probe"`
		Error string              `json:"error"`
	}
	if err := rest.DecodeJSON(w, r, &req); err != nil {
		rest.RespondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := h.service.ReportSetupProbe(r.Context(), r.PathValue("id"), r.PathValue("workspace"), req.Probe, req.Error); err != nil {
		if errors.Is(err, ErrProbeNotHeld) {
			rest.RespondError(w, http.StatusConflict, err.Error())
			return
		}
		respond(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
