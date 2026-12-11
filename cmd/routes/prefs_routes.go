package routes

import (
	"net/http"

	"github.com/martinsuchenak/skopos/internal/prefs"
)

// RegisterPrefsRoutes mounts the preferences' endpoints (registered from
// serve.go).
func RegisterPrefsRoutes(mux *http.ServeMux, h *prefs.Handler) {
	mux.HandleFunc("GET /api/preferences", h.List)
	mux.HandleFunc("GET /api/preferences/applying", h.Applying)
	mux.HandleFunc("GET /api/preferences/trend", h.Trend)
	mux.HandleFunc("GET /api/preferences/weekly", h.Weekly)
	mux.HandleFunc("PUT /api/preferences/weekly", h.Weekly)
	mux.HandleFunc("POST /api/preferences/distil", h.Distil)
	mux.HandleFunc("POST /api/preferences/{id}/confirm", h.Confirm)
	mux.HandleFunc("POST /api/preferences/{id}/dismiss", h.Dismiss)
	mux.HandleFunc("POST /api/preferences/{id}/retire", h.Retire)
}
