package server

import (
	"fmt"
	"math"
	"net/url"
	"path"
	"strings"
	"time"

	"hearthos/internal/apps"
	"hearthos/internal/docker"
	"hearthos/internal/files"
	"hearthos/internal/media"
	"hearthos/internal/metrics"
	"hearthos/internal/settings"
	"hearthos/internal/torrent"
)

type pageData struct {
	Title                string
	Version              string
	Uptime               string
	UptimeSeconds        uint64
	Description          string
	ActivePath           string
	ContentTemplate      string
	Metrics              []metricView
	System               systemView
	MetricsError         bool
	MetricsDegraded      bool
	DemoData             bool
	Applications         []applicationView
	ApplicationSummary   applicationSummaryView
	ApplicationsError    bool
	ApplicationLogsError bool
	Installations        []installationView
	SetupSlug            string
	SetupError           string
	Downloads            []downloadView
	DownloadSummary      downloadSummaryView
	DownloadsError       string
	ImportHistory        []importView
	MediaLibraries       []mediaStorageView
	MovieCategory        string
	SeriesCategory       string
	DashboardMediaError  string
	Files                []fileView
	FileRoots            []fileRootView
	Breadcrumbs          []breadcrumbView
	CurrentRoot          string
	CurrentPath          string
	DirectoryURL         string
	UploadURL            string
	Storage              storageView
	UploadLimitText      string
	FilesError           string
	CSRFToken            string
	Settings             settings.PublicValues
	RootsText            string
	SettingsError        string
	Backups              []backupView
	BackupsError         bool
}

type metricView struct {
	Key       string
	Label     string
	Value     string
	Detail    string
	Icon      string
	Percent   int
	Tone      string
	Available bool
	Disks     []metricDiskView
}

type metricDiskView struct {
	Path    string
	Used    string
	Total   string
	Free    string
	Percent int
	Error   string
}

type systemView struct {
	Hostname    string
	Uptime      string
	Temperature string
	OS          string
}

type applicationView struct {
	ID        string
	Name      string
	Slug      string
	Status    string
	State     string
	Tone      string
	Health    string
	Image     string
	Version   string
	Resources string
	Ports     string
	Managed   bool
	Selected  bool
	Project   string
	Logs      []string
}

type installationView struct {
	Slug          string
	Name          string
	Image         string
	State         string
	Status        string
	Tone          string
	Message       string
	Params        apps.InstallParams
	Expanded      bool
	CanInstall    bool
	CanUpdate     bool
	CanUninstall  bool
	CanDeleteData bool
	CurrentImage  string
	TargetImage   string
}

type backupView struct {
	ID          string
	Created     string
	Size        string
	Files       int
	DownloadURL string
	RestoreURL  string
}

type applicationSummaryView struct {
	Total   int
	Running int
	Managed int
	Memory  string
}

type downloadView struct {
	Hash         string
	Name         string
	Category     string
	Status       string
	Tone         string
	Size         string
	Percent      int
	Speed        string
	ETA          string
	Error        string
	CanPause     bool
	ActionURL    string
	DeleteURL    string
	ImportStatus string
}

type downloadSummaryView struct {
	Active        int
	DownloadSpeed string
	UploadSpeed   string
	DownloadLimit int64
	UploadLimit   int64
	Completed     int
}

type importView struct {
	Hash        string
	Name        string
	Kind        string
	Destination string
	Status      string
	Tone        string
	Error       string
	Updated     string
	CanRetry    bool
	RetryURL    string
}

type mediaStorageView struct {
	Root    string
	Total   string
	Free    string
	Percent int
	Error   string
}

type fileView struct {
	Name        string
	Kind        string
	Icon        string
	Size        string
	Modified    string
	Path        string
	Directory   bool
	Symlink     bool
	BrowseURL   string
	DownloadURL string
	MoveURL     string
	DeleteURL   string
}

type fileRootView struct {
	Name      string
	Path      string
	Active    bool
	URL       string
	Directory []fileView
}

type breadcrumbView struct {
	Name string
	URL  string
}

type storageView struct {
	RootPath string
	Used     string
	Total    string
	Free     string
	Percent  int
}

func newPageData(path string, snapshot metrics.Snapshot, metricsErr error) pageData {
	data := pageData{
		ActivePath: path,
		Downloads:  []downloadView{},
		Files:      []fileView{},
	}

	switch path {
	case "/applications":
		data.Title = "Приложения"
		data.Description = "Управляйте контейнерами и следите за состоянием сервисов."
		data.ContentTemplate = "applications"
	case "/downloads":
		data.Title = "Загрузки"
		data.Description = "Торренты, скорость передачи и импорт в медиатеку."
		data.ContentTemplate = "downloads"
	case "/files":
		data.Title = "Файлы"
		data.Description = "Файлы медиатеки в разрешённых каталогах."
		data.ContentTemplate = "files"
	case "/settings":
		data.Title = "Настройки"
		data.Description = "Параметры HearthOS, интеграции и безопасность."
		data.ContentTemplate = "settings"
	default:
		data.Title = "Панель управления"
		data.Description = "Обзор домашнего сервера и медиатеки."
		data.ActivePath = "/dashboard"
		data.ContentTemplate = "dashboard"
		data.Metrics = newMetricViews(snapshot)
		data.System = newSystemView(snapshot)
		data.MetricsError = metricsErr != nil
		data.MetricsDegraded = snapshot.Degraded
		data.Applications = nil
		data.Downloads = nil
	}
	return data
}

func newDownloadViews(items []torrent.Torrent, imports []media.ImportRecord) []downloadView {
	importStates := make(map[string]string, len(imports))
	for _, record := range imports {
		importStates[record.Hash] = importStatus(record.State)
	}
	views := make([]downloadView, 0, len(items))
	for _, item := range items {
		status, tone := downloadStatus(item.State)
		eta := "—"
		if item.ETA > 0 && item.ETA < 8640000 {
			eta = formatUptime(uint64(item.ETA))
		}
		views = append(views, downloadView{
			Hash: item.Hash, Name: item.Name, Category: item.Category, Status: status, Tone: tone,
			Size: formatBytes(uint64(max(item.TotalSize, 0))), Percent: roundedPercent(item.Progress * 100),
			Speed: formatRate(float64(max(item.DownloadSpeed, 0))), ETA: eta,
			CanPause:  downloadCanPause(item.State),
			ActionURL: "/api/v1/downloads/" + url.PathEscape(item.Hash) + "/actions/",
			DeleteURL: "/api/v1/downloads/" + url.PathEscape(item.Hash), ImportStatus: importStates[item.Hash],
		})
	}
	return views
}

func newDownloadSummary(snapshot media.DownloadsSnapshot) downloadSummaryView {
	summary := downloadSummaryView{
		DownloadSpeed: formatRate(float64(max(snapshot.Transfer.DownloadSpeed, 0))),
		UploadSpeed:   formatRate(float64(max(snapshot.Transfer.UploadSpeed, 0))),
		DownloadLimit: snapshot.Transfer.DownloadRateLimit, UploadLimit: snapshot.Transfer.UploadRateLimit,
	}
	for _, item := range snapshot.Downloads {
		if item.Progress >= 1 {
			summary.Completed++
		} else {
			summary.Active++
		}
	}
	return summary
}

func newImportViews(records []media.ImportRecord) []importView {
	views := make([]importView, 0, len(records))
	for _, record := range records {
		tone := "accent"
		switch record.State {
		case media.ImportImported:
			if record.ScannedAt.IsZero() {
				tone = "warning"
			} else {
				tone = "success"
			}
		case media.ImportFailed, media.ImportScanFailed:
			tone = "danger"
		}
		views = append(views, importView{
			Hash: record.Hash, Name: record.Name, Kind: record.Kind, Destination: record.DestinationPath,
			Status: importStatus(record.State), Tone: tone, Error: record.Error,
			Updated:  record.UpdatedAt.Local().Format("02.01.2006, 15:04"),
			CanRetry: record.State == media.ImportFailed || record.State == media.ImportScanFailed,
			RetryURL: "/api/v1/imports/" + url.PathEscape(record.Hash) + "/retry",
		})
	}
	return views
}

func newMediaStorageViews(summary media.MediaSummary) []mediaStorageView {
	views := make([]mediaStorageView, 0, len(summary.Storage))
	for _, storage := range summary.Storage {
		views = append(views, mediaStorageView{Root: storage.Root, Total: formatBytes(storage.Total), Free: formatBytes(storage.Free), Percent: roundedPercent(storage.Percent), Error: storage.Error})
	}
	return views
}

func importStatus(state media.ImportState) string {
	switch state {
	case media.ImportPending:
		return "Ожидает импорта"
	case media.Importing:
		return "Импортируется"
	case media.ImportImported:
		return "Импортировано"
	case media.ImportScanFailed:
		return "Ошибка сканирования Plex"
	case media.ImportFailed:
		return "Ошибка импорта"
	default:
		return string(state)
	}
}

func downloadCanPause(state string) bool {
	switch state {
	case "downloading", "forcedDL", "stalledDL", "metaDL", "forcedMetaDL", "queuedDL",
		"uploading", "stalledUP", "forcedUP", "queuedUP", "checkingDL", "checkingUP", "checkingResumeData", "allocating":
		return true
	default:
		return false
	}
}

func downloadStatus(state string) (string, string) {
	switch state {
	case "downloading", "forcedDL", "stalledDL", "metaDL", "forcedMetaDL":
		return "Загружается", "accent"
	case "pausedDL", "stoppedDL":
		return "Приостановлено", "neutral"
	case "uploading", "stalledUP", "forcedUP", "pausedUP", "stoppedUP":
		return "Завершено", "success"
	case "queuedDL", "queuedUP":
		return "В очереди", "neutral"
	case "checkingDL", "checkingUP", "checkingResumeData", "allocating", "moving":
		return "Проверка", "warning"
	case "error", "missingFiles":
		return "Ошибка", "danger"
	default:
		return state, "neutral"
	}
}

func newFileViews(listing files.Listing) []fileView {
	views := make([]fileView, 0, len(listing.Entries))
	for _, entry := range listing.Entries {
		kind := "Файл"
		icon := "file"
		if entry.Directory {
			kind = "Папка"
			icon = "folder"
		} else if entry.Symlink {
			kind = "Символическая ссылка · доступ запрещён"
		} else {
			switch strings.ToLower(path.Ext(entry.Name)) {
			case ".mkv", ".mp4", ".avi", ".mov", ".webm":
				kind = "Видео"
				icon = "film"
			case ".txt", ".md", ".log":
				kind = "Текст"
			}
		}
		size := "—"
		if !entry.Directory && entry.Size >= 0 {
			size = formatBytes(uint64(entry.Size))
		}
		views = append(views, fileView{
			Name:        entry.Name,
			Kind:        kind,
			Icon:        icon,
			Size:        size,
			Modified:    entry.ModifiedAt.Local().Format("02.01.2006, 15:04"),
			Path:        entry.Path,
			Directory:   entry.Directory,
			Symlink:     entry.Symlink,
			BrowseURL:   filePageURL(listing.Root.Name, entry.Path),
			DownloadURL: fileAPIURL("/api/v1/files/download", listing.Root.Name, entry.Path),
			MoveURL:     fileAPIURL("/api/v1/files/move", listing.Root.Name, entry.Path),
			DeleteURL:   fileAPIURL("/api/v1/files", listing.Root.Name, entry.Path),
		})
	}
	return views
}

func newFileRootViews(service *files.Service, selected string) []fileRootView {
	roots := service.Roots()
	views := make([]fileRootView, 0, len(roots))
	for _, root := range roots {
		view := fileRootView{
			Name:   root.Name,
			Path:   root.Path,
			Active: root.Name == selected,
			URL:    filePageURL(root.Name, ""),
		}
		if listing, err := service.List(root.Name, ""); err == nil {
			for _, entry := range listing.Entries {
				if entry.Directory {
					view.Directory = append(view.Directory, fileView{
						Name:      entry.Name,
						Path:      entry.Path,
						Directory: true,
						Icon:      "folder",
						BrowseURL: filePageURL(root.Name, entry.Path),
					})
				}
			}
		}
		views = append(views, view)
	}
	return views
}

func newBreadcrumbs(root, currentPath string) []breadcrumbView {
	items := []breadcrumbView{{Name: root, URL: filePageURL(root, "")}}
	var current string
	for component := range strings.SplitSeq(currentPath, "/") {
		if component == "" {
			continue
		}
		if current == "" {
			current = component
		} else {
			current = path.Join(current, component)
		}
		items = append(items, breadcrumbView{Name: component, URL: filePageURL(root, current)})
	}
	return items
}

func filePageURL(root, currentPath string) string {
	return fileAPIURL("/files", root, currentPath)
}

func fileAPIURL(endpoint, root, currentPath string) string {
	query := url.Values{}
	query.Set("root", root)
	if currentPath != "" {
		query.Set("path", currentPath)
	}
	return endpoint + "?" + query.Encode()
}

func newInstallationViews(service *apps.Service, setupSlug string) []installationView {
	states := make(map[string]apps.Installation)
	for _, item := range service.Installations() {
		states[item.Slug] = item
	}
	views := make([]installationView, 0, 2)
	for _, slug := range []string{apps.QBittorrentSlug, apps.PlexSlug} {
		definition, _ := apps.DefinitionFor(slug)
		item, exists := states[slug]
		if !exists {
			item = apps.Installation{Slug: slug, State: apps.StateNotInstalled}
		}
		params := item.Params
		if params.WebPort == 0 {
			params, _ = service.Defaults(slug)
		}
		params.ClaimToken = ""
		params.WebUIPassword = ""
		status, tone := installationStatus(item.State)
		views = append(views, installationView{
			Slug:          slug,
			Name:          definition.Name,
			Image:         definition.Image,
			State:         string(item.State),
			Status:        status,
			Tone:          tone,
			Message:       item.Message,
			Params:        params,
			Expanded:      setupSlug == slug || item.State == apps.StateFailed || item.State == apps.StateInstalling || item.State == apps.StateUpdating,
			CanInstall:    item.State == apps.StateNotInstalled || item.State == apps.StateFailed,
			CanUpdate:     item.State == apps.StateInstalled,
			CanUninstall:  item.State == apps.StateInstalled || item.State == apps.StateFailed,
			CanDeleteData: item.State == apps.StateNotInstalled && item.Project != "",
			CurrentImage:  item.Image,
			TargetImage:   definition.Image,
		})
	}
	return views
}

func installationStatus(state apps.InstallationState) (string, string) {
	switch state {
	case apps.StateInstalling:
		return "Установка", "accent"
	case apps.StateUpdating:
		return "Обновление", "accent"
	case apps.StateInstalled:
		return "Установлено", "success"
	case apps.StateFailed:
		return "Ошибка установки или отката", "danger"
	default:
		return "Не установлено", "neutral"
	}
}

func newApplicationViews(items []docker.Container, selectedID string) []applicationView {
	views := make([]applicationView, 0, len(items))
	selectedIndex := -1
	for index, item := range items {
		name := item.Name
		if name == "" {
			name = item.ID
			if len(name) > 12 {
				name = name[:12]
			}
		}
		slug := item.Slug
		if slug == "" {
			slug = "external"
		}
		status, tone := applicationStatus(item)
		resources := "Нет данных"
		if item.Resources.Available {
			cpu := "—"
			if item.Resources.CPUAvailable {
				cpu = formatDecimal(item.Resources.CPUPercent) + "%"
			}
			resources = cpu + " · " + formatBytes(item.Resources.MemoryBytes)
		}
		project := "Внешний контейнер"
		if item.Project != "" {
			project = item.Project
		} else if item.Managed {
			project = "hearthos-" + item.Slug
		}
		views = append(views, applicationView{
			ID:        item.ID,
			Name:      name,
			Slug:      slug,
			Status:    status,
			State:     item.State,
			Tone:      tone,
			Health:    item.Health,
			Image:     item.Image,
			Version:   item.Version,
			Resources: resources,
			Ports:     formatApplicationPorts(item.Ports),
			Managed:   item.Managed,
			Project:   project,
		})
		if selectedID != "" && (item.ID == selectedID || item.Name == selectedID) {
			selectedIndex = index
		}
	}
	if len(views) > 0 {
		if selectedIndex < 0 {
			selectedIndex = 0
		}
		views[selectedIndex].Selected = true
	}
	return views
}

func newApplicationSummary(items []docker.Container) applicationSummaryView {
	summary := applicationSummaryView{Total: len(items), Memory: formatBytes(0)}
	var memory uint64
	for _, item := range items {
		if item.State == "running" {
			summary.Running++
		}
		if item.Managed {
			summary.Managed++
		}
		memory += item.Resources.MemoryBytes
	}
	summary.Memory = formatBytes(memory)
	return summary
}

func applicationStatus(item docker.Container) (string, string) {
	if item.State == "running" && item.Health == "unhealthy" {
		return "Неисправно", "danger"
	}
	if item.State == "running" && item.Health == "starting" {
		return "Проверка состояния", "warning"
	}
	switch item.State {
	case "running":
		return "Работает", "success"
	case "restarting":
		return "Перезапуск", "accent"
	case "paused":
		return "Приостановлено", "warning"
	case "exited":
		return "Остановлено", "neutral"
	case "created":
		return "Создано", "neutral"
	case "dead":
		return "Ошибка", "danger"
	default:
		return item.State, "neutral"
	}
}

func formatApplicationPorts(ports []docker.Port) string {
	if len(ports) == 0 {
		return "—"
	}
	values := make([]string, 0, len(ports))
	seen := make(map[string]bool, len(ports))
	for _, port := range ports {
		value := fmt.Sprintf("%d/%s", port.Private, port.Protocol)
		if port.Public > 0 {
			value = fmt.Sprintf("%d→%s", port.Public, value)
		}
		if !seen[value] {
			values = append(values, value)
			seen[value] = true
		}
	}
	return strings.Join(values, ", ")
}

// isStorageWidgetDisk reports whether a disk belongs in the dashboard storage
// widget: the root filesystem and externally mounted disks under /mnt. Other
// paths (e.g. the data directory /var/lib/hearthos) live on a filesystem that
// is already reported and would only duplicate it.
func isStorageWidgetDisk(path string) bool {
	return path == "/" || path == "/mnt" || strings.HasPrefix(path, "/mnt/")
}

func newMetricViews(snapshot metrics.Snapshot) []metricView {
	temperature := "Температура недоступна"
	if len(snapshot.Temperatures) > 0 {
		temperature = fmt.Sprintf("%s °C", formatDecimal(snapshot.Temperatures[0].Celsius))
	}
	cpuDetail := temperature
	if snapshot.CPU.LogicalCores > 0 {
		cpuDetail = fmt.Sprintf("Логических ядер: %d · %s", snapshot.CPU.LogicalCores, temperature)
	}

	memoryValue := "Нет данных"
	memoryDetail := "Показатели памяти недоступны"
	if snapshot.Memory.Available {
		memoryValue = formatBytes(snapshot.Memory.UsedBytes) + " / " + formatBytes(snapshot.Memory.TotalBytes)
		memoryDetail = "Свободно " + formatBytes(snapshot.Memory.FreeBytes)
	}

	var disk metrics.DiskStat
	diskValue := "Нет данных"
	diskDetail := "Диски недоступны"
	diskViews := []metricDiskView{}
	primaryFound := false
	for _, candidate := range snapshot.Disks {
		if !isStorageWidgetDisk(candidate.Path) {
			continue
		}
		if candidate.Available && !primaryFound {
			primaryFound = true
			disk = candidate
			continue
		}
		row := metricDiskView{Path: candidate.Path, Error: candidate.Error}
		if candidate.Available {
			row.Used = formatBytes(candidate.UsedBytes)
			row.Total = formatBytes(candidate.TotalBytes)
			row.Free = formatBytes(candidate.FreeBytes)
			row.Percent = roundedPercent(candidate.UsagePercent)
		}
		diskViews = append(diskViews, row)
	}
	if primaryFound {
		diskValue = formatBytes(disk.UsedBytes) + " / " + formatBytes(disk.TotalBytes)
		diskDetail = "Свободно " + formatBytes(disk.FreeBytes) + " · " + disk.Path
	}

	networkValue := "Нет данных"
	networkDetail := "Сетевые счётчики недоступны"
	networkPercent := 0.0
	if snapshot.Network.Available {
		totalRate := snapshot.Network.ReceiveBytesPerSecond + snapshot.Network.TransmitBytesPerSecond
		networkValue = formatRate(totalRate)
		networkDetail = "↓ " + formatRate(snapshot.Network.ReceiveBytesPerSecond) + " · ↑ " + formatRate(snapshot.Network.TransmitBytesPerSecond)
		networkPercent = min(totalRate/(100*1024*1024)*100, 100)
	}

	return []metricView{
		{Key: "cpu", Label: "Процессор", Value: percentValue(snapshot.CPU.Available, snapshot.CPU.UsagePercent), Detail: cpuDetail, Icon: "cpu", Percent: roundedPercent(snapshot.CPU.UsagePercent), Tone: "accent", Available: snapshot.CPU.Available},
		{Key: "memory", Label: "Память", Value: memoryValue, Detail: memoryDetail, Icon: "memory", Percent: roundedPercent(snapshot.Memory.UsagePercent), Tone: "purple", Available: snapshot.Memory.Available},
		{Key: "disk", Label: "Хранилище", Value: diskValue, Detail: diskDetail, Icon: "drive", Percent: roundedPercent(disk.UsagePercent), Tone: "blue", Available: disk.Available, Disks: diskViews},
		{Key: "network", Label: "Сеть", Value: networkValue, Detail: networkDetail, Icon: "network", Percent: roundedPercent(networkPercent), Tone: "green", Available: snapshot.Network.Available},
	}
}

func newSystemView(snapshot metrics.Snapshot) systemView {
	view := systemView{Hostname: snapshot.System.Hostname, Uptime: "Нет данных", Temperature: "Недоступна", OS: "Нет данных"}
	if view.Hostname == "" {
		view.Hostname = "Этот сервер"
	}
	if snapshot.System.UptimeSeconds > 0 {
		view.Uptime = formatUptime(snapshot.System.UptimeSeconds)
	}
	if len(snapshot.Temperatures) > 0 {
		view.Temperature = formatDecimal(snapshot.Temperatures[0].Celsius) + " °C"
	}
	platform := strings.TrimSpace(snapshot.System.Platform + " " + snapshot.System.PlatformVersion)
	if platform == "" {
		platform = snapshot.System.OS
	}
	if platform != "" {
		view.OS = strings.TrimSpace(platform + " · " + snapshot.System.Architecture)
	}
	return view
}

func percentValue(available bool, value float64) string {
	if !available {
		return "Нет данных"
	}
	return fmt.Sprintf("%d%%", roundedPercent(value))
}

func roundedPercent(value float64) int {
	return int(math.Round(min(max(value, 0), 100)))
}

func formatBytes(value uint64) string {
	const unit = 1024
	if value < unit {
		return fmt.Sprintf("%d Б", value)
	}
	divisor, exponent := uint64(unit), 0
	for quotient := value / unit; quotient >= unit && exponent < 5; quotient /= unit {
		divisor *= unit
		exponent++
	}
	units := []string{"КБ", "МБ", "ГБ", "ТБ", "ПБ", "ЭБ"}
	return formatDecimal(float64(value)/float64(divisor)) + " " + units[exponent]
}

func formatRate(value float64) string {
	return formatDecimal(value/(1024*1024)) + " МБ/с"
}

func formatDecimal(value float64) string {
	return strings.ReplaceAll(fmt.Sprintf("%.1f", value), ".", ",")
}

func formatUptime(seconds uint64) string {
	duration := time.Duration(seconds) * time.Second
	days := duration / (24 * time.Hour)
	hours := duration % (24 * time.Hour) / time.Hour
	minutes := duration % time.Hour / time.Minute
	if days > 0 {
		return fmt.Sprintf("%d дн. %d ч. %d мин.", days, hours, minutes)
	}
	if hours > 0 {
		return fmt.Sprintf("%d ч. %d мин.", hours, minutes)
	}
	return fmt.Sprintf("%d мин.", minutes)
}
