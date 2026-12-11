package routes

import (
	"net/http"

	"github.com/martinsuchenak/skopos/internal/watch"
)

// RegisterWatchRoutes mounts the watcher's endpoints (registered from
// serve.go).
func RegisterWatchRoutes(mux *http.ServeMux, h *watch.Handler) {
	mux.HandleFunc("POST /api/inbox/{id}/watch", h.Run)
	mux.HandleFunc("GET /api/inbox/{id}/watch", h.Item)
	mux.HandleFunc("POST /api/watch/period", h.Period)
	mux.HandleFunc("GET /api/watch/proposals", h.List)
	mux.HandleFunc("GET /api/watch/stats", h.Stats)
	mux.HandleFunc("GET /api/watch/baseline", h.Baseline)
	mux.HandleFunc("POST /api/watch/proposals/{id}/accept", h.Accept)
	mux.HandleFunc("POST /api/watch/proposals/{id}/dismiss", h.Dismiss)
}
