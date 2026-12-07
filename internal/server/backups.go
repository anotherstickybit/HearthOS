package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"hearthos/internal/domain"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

const backupOperationTimeout = 30 * time.Minute

func (h *handler) handleBackups(w http.ResponseWriter, r *http.Request) {
	items, err := h.backups.List()
	if err != nil {
		h.logBackupError(r, "list backups", err)
		respondError(w, r, domain.ErrInternal)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, map[string]any{"backups": items})
}

func (h *handler) handleCreateBackup(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), backupOperationTimeout)
	defer cancel()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(backupOperationTimeout))
	item, err := h.backups.Create(ctx)
	if err != nil {
		h.logBackupError(r, "create backup", err)
		h.respondSettingsError(w, r, userFacingError("Не удалось создать резервную копию. Проверьте журнал HearthOS.", domain.ErrInternal))
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		h.respondSettingsSuccess(w, r, "Резервная копия создана и проверена")
		return
	}
	respondJSON(w, http.StatusCreated, item)
}

func (h *handler) handleDownloadBackup(w http.ResponseWriter, r *http.Request) {
	file, info, err := h.backups.Open(chi.URLParam(r, "id"))
	if err != nil {
		respondError(w, r, err)
		return
	}
	defer func() { _ = file.Close() }()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size, 10))
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", info.Name))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.Copy(w, file)
}

func (h *handler) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	confirmation, err := decodeRestoreConfirmation(w, r)
	if err != nil {
		h.respondSettingsError(w, r, err)
		return
	}
	if confirmation != id {
		h.respondSettingsError(w, r, userFacingError("Подтверждение восстановления не совпадает с идентификатором копии.", domain.ErrValidation))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), backupOperationTimeout)
	defer cancel()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(backupOperationTimeout))
	if err := h.backups.Restore(ctx, id); err != nil {
		h.logBackupError(r, "restore backup", err)
		message := "Восстановление не выполнено. Архив или его контрольные суммы повреждены; прежние файлы сохранены."
		if errors.Is(err, domain.ErrConflict) {
			message = "Перед восстановлением остановите qBittorrent и Plex."
		} else if errors.Is(err, domain.ErrUnavailable) {
			message = "Не удалось проверить состояние приложений. Восстановление отменено."
		}
		h.respondSettingsError(w, r, userFacingError(message, err))
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		h.respondSettingsSuccess(w, r, "Файлы восстановлены. Перезапустите HearthOS, чтобы применить состояние и настройки")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "restart_required": true})
}

func decodeRestoreConfirmation(w http.ResponseWriter, r *http.Request) (string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSettingsBody)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var request struct {
			Confirmation string `json:"confirmation"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			return "", errors.Join(domain.ErrValidation, err)
		}
		return request.Confirmation, nil
	}
	if err := r.ParseForm(); err != nil {
		return "", errors.Join(domain.ErrValidation, err)
	}
	return r.FormValue("confirmation"), nil
}

func (h *handler) logBackupError(r *http.Request, message string, err error) {
	h.logger.Error(message, "request_id", middleware.GetReqID(r.Context()), "error", err)
}
