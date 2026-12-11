package prefs

import (
	"context"
	"errors"
	"net/http"

	"github.com/martinsuchenak/skopos/internal/auth"
	"github.com/martinsuchenak/skopos/internal/captures"
	"github.com/martinsuchenak/skopos/internal/rest"
	"github.com/martinsuchenak/skopos/internal/runs"
)

type Handler struct{ service *Service }

func NewHandler(s *Service) *Handler { return &Handler{service: s} }

func respond(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, runs.ErrNotFound):
		rest.RespondError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrInvalidInput), errors.Is(err, runs.ErrInvalidInput):
		rest.RespondError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrConflict), errors.Is(err, runs.ErrDuplicateActive):
		rest.RespondError(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrForbidden), errors.Is(err, captures.ErrNoPerson), errors.Is(err, auth.ErrApproverRequired),
		errors.Is(err, auth.ErrOutOfScope), errors.Is(err, auth.ErrRootRequired):
		rest.RespondError(w, http.StatusForbidden, err.Error())
	default:
		rest.InternalError(w, err)
	}
}

// List handles GET /api/preferences?workspace_id=&person=&state=.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ps, err := h.service.List(r.Context(), Filter{WorkspaceID: q.Get("workspace_id"), Person: q.Get("person"), State: q.Get("state")})
	if err != nil {
		respond(w, err)
		return
	}
	// The groups holding each listed candidate's workspace: the scopes a
	// confirm may choose besides personal and the workspace.
	groups := map[string][]GroupView{}
	for _, pref := range ps {
		if _, ok := groups[pref.WorkspaceID]; ok || pref.State != StateCandidate {
			continue
		}
		gs, err := h.service.groups.GroupsContaining(r.Context(), pref.WorkspaceID)
		if err != nil {
			respond(w, err)
			return
		}
		groups[pref.WorkspaceID] = []GroupView{}
		for _, g := range gs {
			groups[pref.WorkspaceID] = append(groups[pref.WorkspaceID], GroupView{ID: g.ID, Name: g.Name})
		}
	}
	rest.RespondJSON(w, http.StatusOK, map[string]any{"preferences": ps, "groups": groups})
}

// Applying handles GET /api/preferences/applying?workspace_id=: what
// agents working for the caller there are handed.
func (h *Handler) Applying(w http.ResponseWriter, r *http.Request) {
	p := auth.PrincipalFromContext(r.Context())
	if err := notAgent(p); err != nil {
		respond(w, err)
		return
	}
	person, err := captures.PersonOf(p)
	if err != nil {
		respond(w, err)
		return
	}
	ws := r.URL.Query().Get("workspace_id")
	if ws != "" {
		if err := auth.RequireWorkspace(r.Context(), ws); err != nil {
			respond(w, err)
			return
		}
	}
	ps, err := h.service.Applying(r.Context(), person, ws)
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, map[string]any{"person": person, "preferences": ps})
}

// Trend handles GET /api/preferences/trend?workspace_id=&person=: a
// person's corrections per session over their distils.
func (h *Handler) Trend(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ps, err := h.service.Trend(r.Context(), q.Get("workspace_id"), q.Get("person"))
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, map[string]any{"periods": ps})
}

// Confirm handles POST /api/preferences/{id}/confirm.
func (h *Handler) Confirm(w http.ResponseWriter, r *http.Request) {
	var in ConfirmInput
	if r.ContentLength > 0 {
		if err := rest.DecodeJSON(w, r, &in); err != nil {
			rest.RespondError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	p, err := h.service.Confirm(r.Context(), r.PathValue("id"), in, rest.Via(r))
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, p)
}

type noteRequest struct {
	Note string `json:"note"`
}

// Dismiss handles POST /api/preferences/{id}/dismiss.
func (h *Handler) Dismiss(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, h.service.Dismiss)
}

// Retire handles POST /api/preferences/{id}/retire.
func (h *Handler) Retire(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, h.service.Retire)
}

func (h *Handler) decide(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, id, note, via string) (*Preference, error)) {
	var req noteRequest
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

// Weekly handles GET|PUT /api/preferences/weekly: whether the caller's
// captures in a workspace are distilled weekly ({"workspace_id", "on"}).
func (h *Handler) Weekly(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WorkspaceID string `json:"workspace_id"`
		On          bool   `json:"on"`
	}
	if r.Method == http.MethodGet {
		req.WorkspaceID = r.URL.Query().Get("workspace_id")
	} else {
		if err := rest.DecodeJSONStrict(w, r, &req); err != nil {
			rest.RespondError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if err := h.service.SetWeekly(r.Context(), req.WorkspaceID, req.On, rest.Via(r)); err != nil {
			respond(w, err)
			return
		}
	}
	on, err := h.service.Weekly(r.Context(), req.WorkspaceID)
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, map[string]any{"workspace_id": req.WorkspaceID, "on": on})
}

// Distil handles POST /api/preferences/distil: the caller's own captures
// in a workspace, distilled now.
func (h *Handler) Distil(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WorkspaceID string `json:"workspace_id"`
	}
	if err := rest.DecodeJSON(w, r, &req); err != nil {
		rest.RespondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	run, err := h.service.RunDistil(r.Context(), req.WorkspaceID, rest.Via(r))
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusCreated, map[string]any{"run_id": run.ID, "runner": run.Runner})
}
