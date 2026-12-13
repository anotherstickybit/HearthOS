package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"hearthos/internal/apps"
	"hearthos/internal/domain"

	"github.com/go-chi/chi/v5"
)

const (
	maxInstallationBody = 1 << 20
	installationTimeout = 20 * time.Minute
)

func (h *handler) handleInstallation(w http.ResponseWriter, r *http.Request) {
	item, err := h.applications.Installation(chi.URLParam(r, "slug"))
	if err != nil {
		respondError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, item)
}

func (h *handler) handleInstall(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	if _, ok := apps.DefinitionFor(slug); !ok {
		h.respondInstallationError(w, r, slug, fmt.Errorf("application %q: %w", slug, domain.ErrNotFound))
		return
	}
	params, err := decodeInstallParams(w, r, slug)
	if err != nil {
		h.respondInstallationError(w, r, slug, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), installationTimeout)
	defer cancel()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(installationTimeout))
	item, err := h.applications.Install(ctx, slug, params)
	if err != nil {
		h.logApplicationError(r, "install application", err)
		h.respondInstallationError(w, r, slug, err)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		setToastHeader(w, item.Message, "success")
		h.renderApplicationsFragment(w, r)
		return
	}
	respondJSON(w, http.StatusCreated, item)
}

func (h *handler) handleUpdateInstallation(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	r.Body = http.MaxBytesReader(w, r.Body, maxInstallationBody)
	var image string
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var request struct {
			Image string `json:"image"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			h.respondInstallationError(w, r, slug, errors.Join(domain.ErrValidation, err))
			return
		}
		image = request.Image
	} else {
		if err := r.ParseForm(); err != nil {
			h.respondInstallationError(w, r, slug, fmt.Errorf("parse update form: %w", domain.ErrValidation))
			return
		}
		image = r.FormValue("image")
	}
	ctx, cancel := context.WithTimeout(r.Context(), installationTimeout)
	defer cancel()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(installationTimeout))
	item, err := h.applications.Update(ctx, slug, image)
	if err != nil {
		h.logApplicationError(r, "update application", err)
		h.respondInstallationError(w, r, slug, err)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		setToastHeader(w, item.Message, "success")
		h.renderApplicationsFragment(w, r)
		return
	}
	respondJSON(w, http.StatusOK, item)
}

func (h *handler) handleUninstall(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	if err := h.applications.Uninstall(r.Context(), slug); err != nil {
		h.logApplicationError(r, "uninstall application", err)
		h.respondInstallationError(w, r, slug, err)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		setToastHeader(w, "Приложение удалено. Конфигурация и данные сохранены.", "success")
		h.renderApplicationsFragment(w, r)
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *handler) handleDeleteApplicationData(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	options, err := decodeDeleteDataOptions(w, r)
	if err != nil {
		h.respondInstallationError(w, r, slug, err)
		return
	}
	if err := h.applications.DeleteData(r.Context(), slug, options); err != nil {
		h.logApplicationError(r, "delete application data", err)
		h.respondInstallationError(w, r, slug, err)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		setToastHeader(w, "Выбранные данные удалены", "success")
		h.renderApplicationsFragment(w, r)
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *handler) respondInstallationError(w http.ResponseWriter, r *http.Request, slug string, err error) {
	if r.Header.Get("HX-Request") != "true" {
		respondError(w, r, err)
		return
	}
	data := h.applicationsPageData(r)
	data.SetupSlug = slug
	data.SetupError = publicErrorMessage(err)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "HX-Request")
	if renderErr := h.templates.ExecuteTemplate(w, "applications", data); renderErr != nil {
		h.logger.Error("render installation error", "error", renderErr)
	}
}

func decodeInstallParams(w http.ResponseWriter, r *http.Request, slug string) (apps.InstallParams, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxInstallationBody)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var params apps.InstallParams
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&params); err != nil {
			return params, errors.Join(domain.ErrValidation, err)
		}
		return params, nil
	}
	if err := r.ParseForm(); err != nil {
		return apps.InstallParams{}, fmt.Errorf("parse installation form: %w", domain.ErrValidation)
	}
	params := apps.InstallParams{
		DownloadPath:  r.FormValue("download_path"),
		ConfigPath:    r.FormValue("config_path"),
		TranscodePath: r.FormValue("transcode_path"),
		MediaPath:     r.FormValue("media_path"),
		ClaimToken:    r.FormValue("claim_token"),
		WebUIPassword: r.FormValue("webui_password"),
	}
	fields := []struct {
		name   string
		target *int
	}{
		{name: "web_port", target: &params.WebPort},
		{name: "puid", target: &params.PUID},
		{name: "pgid", target: &params.PGID},
	}
	switch slug {
	case apps.QBittorrentSlug:
		fields = append(fields, struct {
			name   string
			target *int
		}{name: "torrent_port", target: &params.TorrentPort})
	case apps.PlexSlug:
		fields = append(fields,
			struct {
				name   string
				target *int
			}{name: "discovery_port", target: &params.DiscoveryPort},
			struct {
				name   string
				target *int
			}{name: "dlna_port", target: &params.DLNAPort},
		)
	}
	for _, field := range fields {
		value, err := strconv.Atoi(r.FormValue(field.name))
		if err != nil {
			return params, apps.NewPublicError("Поле "+field.name+" должно быть целым числом", domain.ErrValidation)
		}
		*field.target = value
	}
	return params, nil
}

func decodeDeleteDataOptions(w http.ResponseWriter, r *http.Request) (apps.DeleteDataOptions, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxInstallationBody)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var options apps.DeleteDataOptions
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&options); err != nil {
			return options, errors.Join(domain.ErrValidation, err)
		}
		return options, nil
	}
	if err := r.ParseForm(); err != nil {
		return apps.DeleteDataOptions{}, fmt.Errorf("parse data deletion form: %w", domain.ErrValidation)
	}
	return apps.DeleteDataOptions{
		Confirmation: strings.TrimSpace(r.FormValue("confirmation")),
		Config:       r.FormValue("config") == "true",
		AppData:      r.FormValue("app_data") == "true",
	}, nil
}

func publicErrorMessage(err error) string {
	var public interface{ PublicMessage() string }
	if errors.As(err, &public) {
		return public.PublicMessage()
	}
	switch {
	case errors.Is(err, domain.ErrValidation):
		return "Проверьте значения полей установки."
	case errors.Is(err, domain.ErrConflict):
		return "Операция конфликтует с текущим состоянием приложения."
	case errors.Is(err, domain.ErrForbidden):
		return "Внешние контейнеры доступны только для просмотра."
	case errors.Is(err, domain.ErrNotFound):
		return "Приложение не найдено."
	default:
		return "Операция не выполнена. Подробности записаны в журнал HearthOS."
	}
}

func setToastHeader(w http.ResponseWriter, message, tone string) {
	payload := fmt.Sprintf(`{"toast":{"message":%s,"tone":%s}}`, strconv.QuoteToASCII(message), strconv.QuoteToASCII(tone))
	w.Header().Set("HX-Trigger", payload)
}
