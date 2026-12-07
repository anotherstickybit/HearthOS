package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"hearthos/internal/auth"
	"hearthos/internal/domain"
	"hearthos/internal/files"
	"hearthos/internal/metrics"
	"hearthos/internal/settings"
)

const maxSettingsBody = 1 << 20

func (h *handler) handleSettingsAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, h.settings.Public())
}

func (h *handler) handleGeneralSettings(w http.ResponseWriter, r *http.Request) {
	roots, interval, err := decodeGeneralSettings(w, r)
	if err != nil {
		h.respondSettingsError(w, r, err)
		return
	}
	normalized, err := files.NormalizeRoots(roots)
	if err != nil {
		h.respondSettingsError(w, r, err)
		return
	}
	rootPaths := make([]string, 0, len(normalized))
	for _, root := range normalized {
		rootPaths = append(rootPaths, root.Path)
	}
	if err := h.settings.UpdateGeneral(rootPaths, interval); err != nil {
		h.respondSettingsError(w, r, err)
		return
	}
	if err := h.files.UpdateRoots(rootPaths); err != nil {
		h.respondSettingsError(w, r, err)
		return
	}
	h.metrics.SetInterval(interval)
	h.respondSettingsSuccess(w, r, "Общие настройки сохранены")
}

func (h *handler) handleIntegrationSettings(w http.ResponseWriter, r *http.Request) {
	qbittorrent, plex, err := decodeIntegrationSettings(w, r)
	if err != nil {
		h.respondSettingsError(w, r, err)
		return
	}
	if err := h.settings.UpdateIntegrations(qbittorrent, plex); err != nil {
		h.respondSettingsError(w, r, err)
		return
	}
	h.respondSettingsSuccess(w, r, "Настройки интеграций сохранены")
}

func (h *handler) handleMediaSettings(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSettingsBody)
	var mapping settings.MediaMapping
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&mapping); err != nil {
			h.respondSettingsError(w, r, errors.Join(domain.ErrValidation, err))
			return
		}
	} else {
		if err := r.ParseForm(); err != nil {
			h.respondSettingsError(w, r, errors.Join(domain.ErrValidation, err))
			return
		}
		mapping = settings.MediaMapping{
			MoviesCategory: r.FormValue("movies_category"), MoviesRoot: r.FormValue("movies_root"),
			SeriesCategory: r.FormValue("series_category"), SeriesRoot: r.FormValue("series_root"),
		}
	}
	if err := h.settings.UpdateMedia(mapping); err != nil {
		h.respondSettingsError(w, r, err)
		return
	}
	h.respondSettingsSuccess(w, r, "Сопоставления категорий и медиатеки сохранены")
}

func (h *handler) handlePasswordChange(w http.ResponseWriter, r *http.Request) {
	currentPassword, newPassword, confirmation, err := decodePasswordChange(w, r)
	if err != nil {
		h.respondSettingsError(w, r, err)
		return
	}
	if newPassword != confirmation {
		h.respondSettingsError(w, r, userFacingError("Новые пароли не совпадают.", domain.ErrValidation))
		return
	}
	if err := h.auth.ChangePassword(currentSessionID(r), currentPassword, newPassword); err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			err = userFacingError("Текущий пароль указан неверно.", domain.ErrValidation)
		} else if errors.Is(err, domain.ErrValidation) {
			err = userFacingError("Новый пароль должен содержать не менее 3 символов, не более 72 байт и отличаться от текущего.", domain.ErrValidation)
		}
		h.respondSettingsError(w, r, err)
		return
	}
	h.respondSettingsSuccess(w, r, "Пароль изменён. Другие сессии завершены")
}

func (h *handler) settingsPageData(r *http.Request) pageData {
	data := newPageData("/settings", metrics.Snapshot{}, nil)
	data.CSRFToken = currentCSRFToken(r)
	if h.settings != nil {
		data.Settings = h.settings.Public()
		data.RootsText = strings.Join(data.Settings.AllowedRoots, "\n")
	}
	if h.backups != nil {
		items, err := h.backups.List()
		if err != nil {
			data.BackupsError = true
			h.logBackupError(r, "render backups", err)
		}
		for _, item := range items {
			data.Backups = append(data.Backups, backupView{
				ID: item.ID, Created: item.CreatedAt.Local().Format("02.01.2006, 15:04"),
				Size: formatBytes(uint64(max(item.Size, 0))), Files: item.Files,
				DownloadURL: "/api/v1/backups/" + item.ID + "/download",
				RestoreURL:  "/api/v1/backups/" + item.ID + "/restore",
			})
		}
	}
	return data
}

func (h *handler) respondSettingsSuccess(w http.ResponseWriter, r *http.Request, message string) {
	if r.Header.Get("HX-Request") == "true" {
		setToastHeader(w, message, "success")
		h.renderSettingsFragment(w, r)
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *handler) respondSettingsError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Header.Get("HX-Request") != "true" {
		respondError(w, r, err)
		return
	}
	data := h.settingsPageData(r)
	data.SettingsError = publicErrorMessage(err)
	data.RootsText = r.FormValue("allowed_roots")
	if data.RootsText == "" {
		data.RootsText = strings.Join(data.Settings.AllowedRoots, "\n")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "HX-Request")
	if renderErr := h.templates.ExecuteTemplate(w, "settings", data); renderErr != nil {
		h.logger.Error("render settings error", "error", renderErr)
	}
}

func (h *handler) renderSettingsFragment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "HX-Request")
	if err := h.templates.ExecuteTemplate(w, "settings", h.settingsPageData(r)); err != nil {
		h.logger.Error("render settings", "error", err)
	}
}

func decodeGeneralSettings(w http.ResponseWriter, r *http.Request) ([]string, time.Duration, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSettingsBody)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var input struct {
			AllowedRoots   []string `json:"allowed_roots"`
			RefreshSeconds int64    `json:"refresh_interval_seconds"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			return nil, 0, errors.Join(domain.ErrValidation, err)
		}
		return input.AllowedRoots, time.Duration(input.RefreshSeconds) * time.Second, nil
	}
	if err := r.ParseForm(); err != nil {
		return nil, 0, errors.Join(domain.ErrValidation, err)
	}
	seconds, err := time.ParseDuration(r.FormValue("refresh_interval"))
	if err != nil {
		return nil, 0, userFacingError("Выберите корректный интервал обновления.", domain.ErrValidation)
	}
	return splitRoots(r.FormValue("allowed_roots")), seconds, nil
}

func decodeIntegrationSettings(w http.ResponseWriter, r *http.Request) (settings.Integration, settings.Integration, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSettingsBody)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var input struct {
			QBittorrent settings.Integration `json:"qbittorrent"`
			Plex        settings.Integration `json:"plex"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			return settings.Integration{}, settings.Integration{}, errors.Join(domain.ErrValidation, err)
		}
		return input.QBittorrent, input.Plex, nil
	}
	if err := r.ParseForm(); err != nil {
		return settings.Integration{}, settings.Integration{}, errors.Join(domain.ErrValidation, err)
	}
	return settings.Integration{
		URL:      r.FormValue("qbittorrent_url"),
		Username: r.FormValue("qbittorrent_username"),
		Password: r.FormValue("qbittorrent_password"),
	}, settings.Integration{
		URL:   r.FormValue("plex_url"),
		Token: r.FormValue("plex_token"),
	}, nil
}

func decodePasswordChange(w http.ResponseWriter, r *http.Request) (string, string, string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSettingsBody)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var input struct {
			CurrentPassword string `json:"current_password"`
			NewPassword     string `json:"new_password"`
			Confirmation    string `json:"password_confirmation"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			return "", "", "", errors.Join(domain.ErrValidation, err)
		}
		return input.CurrentPassword, input.NewPassword, input.Confirmation, nil
	}
	if err := r.ParseForm(); err != nil {
		return "", "", "", errors.Join(domain.ErrValidation, err)
	}
	return r.FormValue("current_password"), r.FormValue("new_password"), r.FormValue("password_confirmation"), nil
}

type userError struct {
	message string
	err     error
}

func (err userError) Error() string         { return err.err.Error() }
func (err userError) Unwrap() error         { return err.err }
func (err userError) PublicMessage() string { return err.message }

func userFacingError(message string, err error) error {
	return userError{message: message, err: err}
}
