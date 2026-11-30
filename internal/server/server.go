package server

import (
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
)

func NewHandler() http.Handler {
	router := chi.NewRouter()
	router.Get("/", handleIndex)
	router.Get("/api/health", handleHealth)
	return router
}

func handleIndex(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, "<!doctype html><html lang=\"ru\"><head><meta charset=\"utf-8\"><title>HearthOS</title></head><body><h1>HearthOS</h1><p>Сервер запущен.</p></body></html>\n")
}

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = io.WriteString(w, "{\"status\":\"ok\"}\n")
}
