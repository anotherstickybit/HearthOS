package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"hearthos/internal/apps"
	"hearthos/internal/domain"
	"hearthos/internal/metrics"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

const (
	defaultLogTail   = 100
	maxLogTail       = 500
	maxLogBytes      = 1 << 20
	maxLogLineBytes  = 256 << 10
	logStreamChannel = 16
)

type applicationLogsResponse struct {
	Entries []string `json:"entries"`
}

func (h *handler) handleApplications(w http.ResponseWriter, r *http.Request) {
	items, err := h.applications.List(r.Context())
	if err != nil {
		h.logApplicationError(r, "list applications", err)
		respondError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, map[string]any{"applications": items})
}

func (h *handler) handleApplicationDetails(w http.ResponseWriter, r *http.Request) {
	item, err := h.applications.Details(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		h.logApplicationError(r, "inspect application", err)
		respondError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, item)
}

func (h *handler) handleApplicationLogs(w http.ResponseWriter, r *http.Request) {
	tail, err := logTail(r)
	if err != nil {
		respondError(w, r, err)
		return
	}
	stream, err := h.applications.Logs(r.Context(), chi.URLParam(r, "id"), tail)
	if err != nil {
		h.logApplicationError(r, "read application logs", err)
		respondError(w, r, err)
		return
	}
	defer func() { _ = stream.Close() }()
	entries, err := readLogEntries(stream)
	if err != nil {
		h.logApplicationError(r, "decode application logs", err)
		respondError(w, r, domain.ErrUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, applicationLogsResponse{Entries: entries})
}

func (h *handler) handleApplicationLogStream(w http.ResponseWriter, r *http.Request) {
	tail, err := logTail(r)
	if err != nil {
		respondError(w, r, err)
		return
	}
	stream, err := h.applications.StreamLogs(r.Context(), chi.URLParam(r, "id"), tail)
	if err != nil {
		h.logApplicationError(r, "stream application logs", err)
		respondError(w, r, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		_ = stream.Close()
		respondError(w, r, domain.ErrInternal)
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	lines := make(chan logLine, logStreamChannel)
	done := make(chan struct{})
	go scanLogLines(ctx, stream, lines, done)
	defer func() {
		cancel()
		_ = stream.Close()
		<-done
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	controller := http.NewResponseController(w)
	if err := writeLogEvent(w, controller, flusher, "ready", "connected"); err != nil {
		return
	}

	keepalive := time.NewTicker(sseKeepaliveInterval)
	defer keepalive.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case line, open := <-lines:
			if !open {
				_ = writeLogEvent(w, controller, flusher, "end", "Поток журнала завершён")
				return
			}
			if line.err != nil {
				_ = writeLogEvent(w, controller, flusher, "error", "Поток журнала прерван")
				return
			}
			if err := writeLogEvent(w, controller, flusher, "log", line.text); err != nil {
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

func (h *handler) handleApplicationAction(w http.ResponseWriter, r *http.Request) {
	action := apps.Action(chi.URLParam(r, "action"))
	if err := h.applications.Action(r.Context(), chi.URLParam(r, "id"), action); err != nil {
		h.logApplicationError(r, "change application state", err)
		respondError(w, r, err)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		message := actionSuccessMessage(action)
		payload := fmt.Sprintf(`{"toast":{"message":%s,"tone":"success"}}`, strconv.QuoteToASCII(message))
		w.Header().Set("HX-Trigger", payload)
		h.renderApplicationsFragment(w, r)
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *handler) applicationsPageData(r *http.Request) pageData {
	data := newPageData("/applications", metrics.Snapshot{}, nil)
	data.Installations = newInstallationViews(h.applications, r.URL.Query().Get("setup"))
	items, err := h.applications.List(r.Context())
	if err != nil {
		h.logApplicationError(r, "render applications", err)
		data.ApplicationsError = true
		data.ApplicationSummary = newApplicationSummary(nil)
		return data
	}
	data.Applications = newApplicationViews(items, r.URL.Query().Get("selected"))
	data.ApplicationSummary = newApplicationSummary(items)
	for index := range data.Applications {
		if !data.Applications[index].Selected {
			continue
		}
		stream, logsErr := h.applications.Logs(r.Context(), data.Applications[index].ID, defaultLogTail)
		if logsErr != nil {
			h.logApplicationError(r, "load application details", logsErr)
			data.ApplicationLogsError = true
			break
		}
		entries, readErr := readLogEntries(stream)
		_ = stream.Close()
		if readErr != nil {
			h.logApplicationError(r, "decode application details", readErr)
			data.ApplicationLogsError = true
			break
		}
		data.Applications[index].Logs = entries
		break
	}
	return data
}

func (h *handler) renderApplicationsFragment(w http.ResponseWriter, r *http.Request) {
	data := h.applicationsPageData(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "HX-Request")
	if err := h.templates.ExecuteTemplate(w, "applications", data); err != nil {
		h.logger.Error("render applications fragment", "request_id", middleware.GetReqID(r.Context()), "error", err)
	}
}

func (h *handler) logApplicationError(r *http.Request, message string, err error) {
	h.logger.Warn(message, "request_id", middleware.GetReqID(r.Context()), "error", err)
}

type logLine struct {
	text string
	err  error
}

func logTail(r *http.Request) (int, error) {
	value := r.URL.Query().Get("tail")
	if value == "" {
		return defaultLogTail, nil
	}
	tail, err := strconv.Atoi(value)
	if err != nil || tail < 1 || tail > maxLogTail {
		return 0, fmt.Errorf("tail must be between 1 and %d: %w", maxLogTail, domain.ErrValidation)
	}
	return tail, nil
}

func readLogEntries(reader io.Reader) ([]string, error) {
	entries := []string{}
	scanner := bufio.NewScanner(io.LimitReader(reader, maxLogBytes))
	scanner.Buffer(make([]byte, 32*1024), maxLogLineBytes)
	for scanner.Scan() {
		entries = append(entries, scanner.Text())
	}
	return entries, scanner.Err()
}

func scanLogLines(ctx context.Context, stream io.Reader, lines chan<- logLine, done chan<- struct{}) {
	defer close(done)
	defer close(lines)
	scanner := bufio.NewScanner(io.LimitReader(stream, maxLogBytes))
	scanner.Buffer(make([]byte, 32*1024), maxLogLineBytes)
	for scanner.Scan() {
		select {
		case lines <- logLine{text: scanner.Text()}:
		case <-ctx.Done():
			return
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		select {
		case lines <- logLine{err: err}:
		case <-ctx.Done():
		}
	}
}

func writeLogEvent(w io.Writer, controller *http.ResponseController, flusher http.Flusher, event, value string) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_ = controller.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
	if _, err := fmt.Fprintf(w, "retry: 1000\nevent: %s\ndata: %s\n\n", event, payload); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func actionSuccessMessage(action apps.Action) string {
	switch action {
	case apps.ActionStart:
		return "Контейнер запущен"
	case apps.ActionStop:
		return "Контейнер остановлен"
	case apps.ActionRestart:
		return "Контейнер перезапущен"
	case apps.ActionRemove:
		return "Контейнер удалён"
	default:
		return "Действие выполнено"
	}
}
