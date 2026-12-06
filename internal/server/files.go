package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"hearthos/internal/domain"
	"hearthos/internal/metrics"
)

const (
	maxFileMutationBody = 1 << 20
	fileStreamTimeout   = 6 * time.Hour
)

func (h *handler) handleFilesAPI(w http.ResponseWriter, r *http.Request) {
	listing, err := h.files.List(r.URL.Query().Get("root"), r.URL.Query().Get("path"))
	if err != nil {
		respondError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, listing)
}

func (h *handler) handleCreateDirectory(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFileMutationBody)
	if err := r.ParseForm(); err != nil {
		h.respondFilesError(w, r, errors.Join(domain.ErrValidation, err))
		return
	}
	if err := h.files.Mkdir(fileRoot(r), filePath(r), r.FormValue("name")); err != nil {
		h.respondFilesError(w, r, err)
		return
	}
	h.respondFilesSuccess(w, r, "Каталог создан")
}

func (h *handler) handleMoveFile(w http.ResponseWriter, r *http.Request) {
	rootName := fileRoot(r)
	virtualPath := filePath(r)
	destinationRoot := ""
	destinationPath := ""
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		r.Body = http.MaxBytesReader(w, r.Body, maxFileMutationBody)
		var input struct {
			Root            string `json:"root"`
			Path            string `json:"path"`
			DestinationRoot string `json:"destination_root"`
			DestinationPath string `json:"destination_path"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			h.respondFilesError(w, r, errors.Join(domain.ErrValidation, err))
			return
		}
		rootName = input.Root
		virtualPath = input.Path
		destinationRoot = input.DestinationRoot
		destinationPath = input.DestinationPath
	} else if err := r.ParseForm(); err != nil {
		h.respondFilesError(w, r, errors.Join(domain.ErrValidation, err))
		return
	} else {
		destinationRoot = r.FormValue("destination_root")
		destinationPath = r.FormValue("destination_path")
	}
	if destinationRoot == "" {
		destinationRoot = fileRoot(r)
	}
	if err := h.files.Move(rootName, virtualPath, destinationRoot, destinationPath); err != nil {
		h.respondFilesError(w, r, err)
		return
	}
	h.respondFilesSuccess(w, r, "Объект перемещён")
}

func (h *handler) handleDeleteFile(w http.ResponseWriter, r *http.Request) {
	if err := h.files.Delete(fileRoot(r), filePath(r)); err != nil {
		h.respondFilesError(w, r, err)
		return
	}
	h.respondFilesSuccess(w, r, "Объект удалён")
}

func (h *handler) handleUploadFile(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(fileStreamTimeout))
	r.Body = http.MaxBytesReader(w, r.Body, h.files.MaxUploadBytes()+maxFileMutationBody)
	reader, err := r.MultipartReader()
	if err != nil {
		h.respondFilesError(w, r, userFacingError("Ожидалась multipart/form-data форма с файлом.", domain.ErrValidation))
		return
	}
	var uploaded bool
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			h.respondFilesError(w, r, userFacingError("Не удалось прочитать загружаемую форму.", domain.ErrValidation))
			return
		}
		if part.FormName() != "file" {
			_, _ = io.Copy(io.Discard, io.LimitReader(part, maxFileMutationBody))
			continue
		}
		if uploaded {
			_ = part.Close()
			h.respondFilesError(w, r, userFacingError("За один запрос можно загрузить один файл.", domain.ErrValidation))
			return
		}
		uploaded = true
		if _, err := h.files.Upload(fileRoot(r), filePath(r), part.FileName(), part); err != nil {
			_ = part.Close()
			h.respondFilesError(w, r, err)
			return
		}
		if err := part.Close(); err != nil {
			h.respondFilesError(w, r, osIndependentUploadError(err))
			return
		}
	}
	if !uploaded {
		h.respondFilesError(w, r, userFacingError("Выберите файл для загрузки.", domain.ErrValidation))
		return
	}
	h.respondFilesSuccess(w, r, "Файл загружен")
}

func (h *handler) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(fileStreamTimeout))
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(fileStreamTimeout))
	file, err := h.files.Open(fileRoot(r), filePath(r))
	if err != nil {
		respondError(w, r, err)
		return
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		respondError(w, r, domain.ErrInternal)
		return
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": info.Name()})
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}

func (h *handler) filesPageData(r *http.Request) pageData {
	data := newPageData("/files", metrics.Snapshot{}, nil)
	data.CSRFToken = currentCSRFToken(r)
	data.DemoData = false
	if h.files == nil {
		data.FilesError = "Файловый менеджер не настроен."
		return data
	}
	data.FileRoots = newFileRootViews(h.files, fileRoot(r))
	data.UploadLimitText = formatBytes(uint64(h.files.MaxUploadBytes()))
	listing, err := h.files.List(fileRoot(r), filePath(r))
	if err != nil {
		data.FilesError = publicErrorMessage(err)
		data.Files = []fileView{}
		return data
	}
	data.CurrentRoot = listing.Root.Name
	data.CurrentPath = listing.Path
	data.DirectoryURL = fileAPIURL("/api/v1/files/directories", listing.Root.Name, listing.Path)
	data.UploadURL = fileAPIURL("/api/v1/files/upload", listing.Root.Name, listing.Path)
	data.Files = newFileViews(listing)
	data.Breadcrumbs = newBreadcrumbs(listing.Root.Name, listing.Path)
	data.FileRoots = newFileRootViews(h.files, listing.Root.Name)
	if listing.Storage != nil {
		data.Storage = storageView{
			RootPath: listing.Root.Path,
			Used:     formatBytes(listing.Storage.UsedBytes),
			Total:    formatBytes(listing.Storage.TotalBytes),
			Free:     formatBytes(listing.Storage.FreeBytes),
			Percent:  roundedPercent(listing.Storage.Percent),
		}
	}
	return data
}

func (h *handler) respondFilesSuccess(w http.ResponseWriter, r *http.Request, message string) {
	if r.Header.Get("HX-Request") == "true" {
		setToastHeader(w, message, "success")
		h.renderFilesFragment(w, fileParentRequest(r))
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func fileParentRequest(r *http.Request) *http.Request {
	if r.Method != http.MethodDelete && r.URL.Path != "/api/v1/files/move" {
		return r
	}
	clone := r.Clone(r.Context())
	urlCopy := *r.URL
	query := r.URL.Query()
	parent := path.Dir(query.Get("path"))
	if parent == "." || parent == "/" {
		parent = ""
	}
	if parent == "" {
		query.Del("path")
	} else {
		query.Set("path", parent)
	}
	urlCopy.RawQuery = query.Encode()
	clone.URL = &urlCopy
	return clone
}

func (h *handler) respondFilesError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Header.Get("HX-Request") != "true" {
		respondError(w, r, err)
		return
	}
	data := h.filesPageData(r)
	data.FilesError = publicErrorMessage(err)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "HX-Request")
	if renderErr := h.templates.ExecuteTemplate(w, "files", data); renderErr != nil {
		h.logger.Error("render files error", "error", renderErr)
	}
}

func (h *handler) renderFilesFragment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "HX-Request")
	if err := h.templates.ExecuteTemplate(w, "files", h.filesPageData(r)); err != nil {
		h.logger.Error("render files", "error", err)
	}
}

func fileRoot(r *http.Request) string {
	if root := r.URL.Query().Get("root"); root != "" {
		return root
	}
	return r.FormValue("root")
}

func filePath(r *http.Request) string {
	if value := r.URL.Query().Get("path"); value != "" {
		return value
	}
	return r.FormValue("path")
}

func osIndependentUploadError(err error) error {
	return fmt.Errorf("close uploaded part: %w", errors.Join(domain.ErrInternal, err))
}
