package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"hearthos/internal/domain"
	"hearthos/internal/metrics"

	"github.com/go-chi/chi/v5/middleware"
)

const (
	sseKeepaliveInterval = 15 * time.Second
	sseWriteTimeout      = 15 * time.Second
)

func (h *handler) handleMetrics(w http.ResponseWriter, r *http.Request) {
	snapshot, err := h.metrics.Current(r.Context())
	if err != nil {
		h.logger.Warn("collect metrics", "request_id", middleware.GetReqID(r.Context()), "error", err)
		respondError(w, r, domain.ErrUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, snapshot)
}

func (h *handler) handleMetricsStream(w http.ResponseWriter, r *http.Request) {
	snapshot, err := h.metrics.Current(r.Context())
	if err != nil {
		h.logger.Warn("collect initial metrics", "request_id", middleware.GetReqID(r.Context()), "error", err)
		respondError(w, r, domain.ErrUnavailable)
		return
	}
	updates, unsubscribe := h.metrics.Subscribe()
	defer unsubscribe()

	flusher, ok := w.(http.Flusher)
	if !ok {
		respondError(w, r, domain.ErrInternal)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	controller := http.NewResponseController(w)
	if err := writeMetricsEvent(w, controller, flusher, snapshot); err != nil {
		return
	}

	keepalive := time.NewTicker(sseKeepaliveInterval)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case update, open := <-updates:
			if !open {
				return
			}
			if err := writeMetricsEvent(w, controller, flusher, update); err != nil {
				return
			}
		case <-keepalive.C:
			_ = controller.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeMetricsEvent(w http.ResponseWriter, controller *http.ResponseController, flusher http.Flusher, snapshot metrics.Snapshot) error {
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	_ = controller.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
	if _, err := fmt.Fprintf(w, "retry: 1000\nid: %d\nevent: metrics\ndata: %s\n\n", snapshot.CollectedAt.UnixMilli(), payload); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}
