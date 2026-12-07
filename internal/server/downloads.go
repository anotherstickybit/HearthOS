package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"hearthos/internal/docker"
	"hearthos/internal/domain"
	"hearthos/internal/metrics"
	"hearthos/internal/torrent"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

const maxTorrentFileBytes = 16 << 20

func (h *handler) handleDownloads(w http.ResponseWriter, r *http.Request) {
	snapshot, err := h.media.Snapshot(r.Context())
	if err != nil {
		h.respondDownloadsError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, snapshot)
}

func (h *handler) handleImports(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, map[string]any{"imports": h.media.Imports()})
}

func (h *handler) handleMediaSummary(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, h.media.Summary())
}

func (h *handler) handleAddMagnet(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var magnet, category string
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var input struct {
			Magnet   string `json:"magnet"`
			Category string `json:"category"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			h.respondDownloadsError(w, r, errors.Join(domain.ErrValidation, err))
			return
		}
		magnet, category = input.Magnet, input.Category
	} else {
		if err := r.ParseForm(); err != nil {
			h.respondDownloadsError(w, r, errors.Join(domain.ErrValidation, err))
			return
		}
		magnet, category = r.FormValue("magnet"), r.FormValue("category")
	}
	if err := h.media.AddMagnet(r.Context(), magnet, category); err != nil {
		h.respondDownloadsError(w, r, err)
		return
	}
	h.respondDownloadsSuccess(w, r, "Magnet-ссылка добавлена в qBittorrent")
}

func (h *handler) handleAddTorrentFile(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxTorrentFileBytes+1<<20)
	if err := r.ParseMultipartForm(maxTorrentFileBytes); err != nil {
		h.respondDownloadsError(w, r, userFacingError("Не удалось прочитать .torrent файл; максимальный размер 16 МБ.", errors.Join(domain.ErrValidation, err)))
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}
	file, header, err := r.FormFile("torrent")
	if err != nil {
		h.respondDownloadsError(w, r, userFacingError("Выберите .torrent файл.", errors.Join(domain.ErrValidation, err)))
		return
	}
	defer func() { _ = file.Close() }()
	if header.Size > maxTorrentFileBytes {
		h.respondDownloadsError(w, r, userFacingError("Размер .torrent файла превышает 16 МБ.", domain.ErrValidation))
		return
	}
	if err := h.media.AddFile(r.Context(), header.Filename, file, r.FormValue("category")); err != nil {
		h.respondDownloadsError(w, r, err)
		return
	}
	h.respondDownloadsSuccess(w, r, "Torrent-файл добавлен в qBittorrent")
}

func (h *handler) handleRemoveDownload(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.respondDownloadsError(w, r, errors.Join(domain.ErrValidation, err))
		return
	}
	deleteData := r.FormValue("delete_data") == "true" || r.FormValue("delete_data") == "on"
	if !deleteData {
		deleteData, _ = strconv.ParseBool(r.URL.Query().Get("delete_data"))
	}
	confirmation := r.FormValue("confirmation")
	if confirmation == "" {
		confirmation = r.URL.Query().Get("confirmation")
	}
	if err := h.media.Remove(r.Context(), chi.URLParam(r, "hash"), confirmation, deleteData); err != nil {
		h.respondDownloadsError(w, r, err)
		return
	}
	message := "Загрузка удалена; файлы сохранены"
	if deleteData {
		message = "Загрузка и её файлы удалены"
	}
	h.respondDownloadsSuccess(w, r, message)
}

func (h *handler) handleDownloadAction(w http.ResponseWriter, r *http.Request) {
	hash := chi.URLParam(r, "hash")
	var err error
	var message string
	switch chi.URLParam(r, "action") {
	case "pause":
		err = h.media.Pause(r.Context(), hash)
		message = "Загрузка приостановлена"
	case "resume":
		err = h.media.Resume(r.Context(), hash)
		message = "Загрузка возобновлена"
	default:
		err = domain.ErrNotFound
	}
	if err != nil {
		h.respondDownloadsError(w, r, err)
		return
	}
	h.respondDownloadsSuccess(w, r, message)
}

func (h *handler) handleSpeedLimits(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var download, upload int64
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var input struct {
			Download int64 `json:"download"`
			Upload   int64 `json:"upload"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			h.respondDownloadsError(w, r, errors.Join(domain.ErrValidation, err))
			return
		}
		download, upload = input.Download, input.Upload
	} else {
		if err := r.ParseForm(); err != nil {
			h.respondDownloadsError(w, r, errors.Join(domain.ErrValidation, err))
			return
		}
		var err error
		download, err = parseLimit(r.FormValue("download_limit"))
		if err != nil {
			h.respondDownloadsError(w, r, err)
			return
		}
		upload, err = parseLimit(r.FormValue("upload_limit"))
		if err != nil {
			h.respondDownloadsError(w, r, err)
			return
		}
	}
	if err := h.media.SetSpeedLimits(r.Context(), download, upload); err != nil {
		h.respondDownloadsError(w, r, err)
		return
	}
	h.respondDownloadsSuccess(w, r, "Лимиты скорости применены")
}

func (h *handler) handleRetryImport(w http.ResponseWriter, r *http.Request) {
	if err := h.media.Retry(r.Context(), chi.URLParam(r, "hash")); err != nil {
		h.respondDownloadsError(w, r, err)
		return
	}
	h.respondDownloadsSuccess(w, r, "Импорт и сканирование Plex выполнены")
}

func parseLimit(value string) (int64, error) {
	limit, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, userFacingError("Укажите лимит в байтах в секунду; ноль отключает ограничение.", errors.Join(domain.ErrValidation, err))
	}
	return limit, nil
}

func (h *handler) dashboardPageData(r *http.Request, snapshot metrics.Snapshot, metricsErr error) pageData {
	data := newPageData(r.URL.Path, snapshot, metricsErr)
	items, err := h.applications.List(r.Context())
	if err == nil {
		managed := make([]docker.Container, 0, len(items))
		for _, item := range items {
			if item.Managed {
				managed = append(managed, item)
			}
		}
		data.Applications = newApplicationViews(managed, "")
	}
	if h.media == nil {
		return data
	}
	downloads, err := h.media.Snapshot(r.Context())
	if err != nil {
		data.DashboardMediaError = publicErrorMessage(err)
	} else {
		active := make([]torrent.Torrent, 0, len(downloads.Downloads))
		for _, item := range downloads.Downloads {
			if item.Progress < 1 {
				active = append(active, item)
			}
		}
		data.Downloads = newDownloadViews(active, downloads.Imports)
		data.DownloadSummary = newDownloadSummary(downloads)
	}
	summary := h.media.Summary()
	data.ImportHistory = newImportViews(summary.Recent)
	data.MediaLibraries = newMediaStorageViews(summary)
	return data
}

func (h *handler) downloadsPageData(r *http.Request) pageData {
	data := newPageData("/downloads", metrics.Snapshot{}, nil)
	data.CSRFToken = currentCSRFToken(r)
	if h.media == nil {
		data.DownloadsError = "Интеграция загрузок не настроена."
		return data
	}
	mapping := h.media.CategoryMapping()
	data.MovieCategory = mapping.MoviesCategory
	data.SeriesCategory = mapping.SeriesCategory
	snapshot, err := h.media.Snapshot(r.Context())
	if err != nil {
		h.logger.Warn("render downloads", "request_id", middleware.GetReqID(r.Context()), "error", err)
		data.DownloadsError = publicErrorMessage(err)
		data.ImportHistory = newImportViews(h.media.Imports())
		data.MediaLibraries = newMediaStorageViews(h.media.Summary())
		return data
	}
	data.Downloads = newDownloadViews(snapshot.Downloads, snapshot.Imports)
	data.DownloadSummary = newDownloadSummary(snapshot)
	data.ImportHistory = newImportViews(snapshot.Imports)
	data.MediaLibraries = newMediaStorageViews(h.media.Summary())
	data.MovieCategory = snapshot.Media.MoviesCategory
	data.SeriesCategory = snapshot.Media.SeriesCategory
	return data
}

func (h *handler) respondDownloadsSuccess(w http.ResponseWriter, r *http.Request, message string) {
	if r.Header.Get("HX-Request") == "true" {
		setToastHeader(w, message, "success")
		h.renderDownloadsFragment(w, r)
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *handler) respondDownloadsError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Header.Get("HX-Request") != "true" {
		respondError(w, r, err)
		return
	}
	setToastHeader(w, publicErrorMessage(err), "danger")
	data := h.downloadsPageData(r)
	if data.DownloadsError == "" {
		data.DownloadsError = publicErrorMessage(err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "HX-Request")
	if renderErr := h.templates.ExecuteTemplate(w, "downloads", data); renderErr != nil {
		h.logger.Error("render downloads error", "error", renderErr)
	}
}

func (h *handler) renderDownloadsFragment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "HX-Request")
	if err := h.templates.ExecuteTemplate(w, "downloads", h.downloadsPageData(r)); err != nil {
		h.logger.Error("render downloads", "request_id", middleware.GetReqID(r.Context()), "error", err)
	}
}
