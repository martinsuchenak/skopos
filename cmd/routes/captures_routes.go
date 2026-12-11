package routes

import (
	"net/http"

	"github.com/martinsuchenak/skopos/internal/captures"
)

// RegisterCaptureRoutes mounts the captures of the operator's words in
// hands-on sessions (registered from serve.go).
func RegisterCaptureRoutes(mux *http.ServeMux, h *captures.Handler) {
	mux.HandleFunc("POST /api/captures", h.Create)
	mux.HandleFunc("GET /api/captures", h.List)
	mux.HandleFunc("DELETE /api/captures", h.Forget)
	mux.HandleFunc("DELETE /api/captures/{id}", h.Delete)
}
