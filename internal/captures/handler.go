package captures

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/martinsuchenak/skopos/internal/rest"
)

// Handler serves /api/captures.
type Handler struct{ service *Service }

func NewHandler(s *Service) *Handler { return &Handler{service: s} }

func respond(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrDuplicate):
		rest.RespondError(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrInvalidInput):
		rest.RespondError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrNoPerson), errors.Is(err, ErrForbidden):
		rest.RespondError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrNotFound):
		rest.RespondError(w, http.StatusNotFound, err.Error())
	default:
		rest.InternalError(w, err)
	}
}

// Create handles POST /api/captures.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	var in Input
	if err := rest.DecodeJSON(w, r, &in); err != nil {
		rest.RespondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	c, err := h.service.Capture(r.Context(), in)
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusCreated, map[string]any{"id": c.ID, "person": c.Person, "captured_at": c.CapturedAt})
}

// List handles GET /api/captures?person=&workspace_id=&since=&limit=.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := Filter{Person: q.Get("person"), WorkspaceID: q.Get("workspace_id")}
	if v := q.Get("since"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			rest.RespondError(w, http.StatusBadRequest, "since must be an RFC 3339 time")
			return
		}
		f.Since = t
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			rest.RespondError(w, http.StatusBadRequest, "limit must be a positive number")
			return
		}
		f.Limit = n
	}
	out, err := h.service.List(r.Context(), f)
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, map[string]any{"captures": out})
}

// Delete handles DELETE /api/captures/{id}.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	if err := h.service.Delete(r.Context(), r.PathValue("id")); err != nil {
		respond(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Forget handles DELETE /api/captures?person=: every capture of a person.
func (h *Handler) Forget(w http.ResponseWriter, r *http.Request) {
	n, err := h.service.Forget(r.Context(), r.URL.Query().Get("person"))
	if err != nil {
		respond(w, err)
		return
	}
	rest.RespondJSON(w, http.StatusOK, map[string]any{"deleted": n})
}
