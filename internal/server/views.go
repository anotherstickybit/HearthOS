package server

import (
	"fmt"
	"math"
	"strings"
	"time"

	"hearthos/internal/apps"
	"hearthos/internal/docker"
	"hearthos/internal/metrics"
)

type pageData struct {
	Title                string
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
	Files                []fileView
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
	CanUninstall  bool
	CanDeleteData bool
}

type applicationSummaryView struct {
	Total   int
	Running int
	Managed int
	Memory  string
}

type downloadView struct {
	Name     string
	Status   string
	Tone     string
	Size     string
	Percent  int
	Speed    string
	ETA      string
	Error    string
	Selected bool
}

type fileView struct {
	Name     string
	Kind     string
	Icon     string
	Size     string
	Modified string
}

func newPageData(path string, snapshot metrics.Snapshot, metricsErr error) pageData {
	data := pageData{
		ActivePath: path,
		Downloads: []downloadView{
			{Name: "The.Sentinel.2026.2160p.WEB-DL", Status: "Загружается", Tone: "accent", Size: "18,4 ГБ", Percent: 68, Speed: "8,6 МБ/с", ETA: "11 мин", Selected: true},
			{Name: "Nature.Archive.S01.1080p", Status: "Загружается", Tone: "accent", Size: "6,2 ГБ", Percent: 34, Speed: "3,2 МБ/с", ETA: "32 мин"},
			{Name: "Documentary.2025.1080p", Status: "Ошибка", Tone: "danger", Size: "3,1 ГБ", Percent: 12, Speed: "—", ETA: "—", Error: "Недостаточно места на диске. Освободите 2,8 ГБ и возобновите загрузку."},
		},
		Files: []fileView{
			{Name: "Фильмы", Kind: "Папка", Icon: "folder", Size: "842 ГБ", Modified: "Сегодня, 16:42"},
			{Name: "Сериалы", Kind: "Папка", Icon: "folder", Size: "318 ГБ", Modified: "Вчера, 21:08"},
			{Name: "Документальные", Kind: "Папка", Icon: "folder", Size: "46 ГБ", Modified: "28 нояб., 12:30"},
			{Name: "The.Sentinel.2026.2160p.mkv", Kind: "Видео", Icon: "film", Size: "18,4 ГБ", Modified: "Сегодня, 17:04"},
			{Name: "readme.txt", Kind: "Текст", Icon: "file", Size: "2 КБ", Modified: "27 нояб., 09:15"},
		},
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
		data.DemoData = true
	case "/files":
		data.Title = "Файлы"
		data.Description = "Файлы медиатеки в разрешённых каталогах."
		data.ContentTemplate = "files"
		data.DemoData = true
	case "/settings":
		data.Title = "Настройки"
		data.Description = "Параметры HearthOS, интеграции и безопасность."
		data.ContentTemplate = "settings"
		data.DemoData = true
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
			Expanded:      setupSlug == slug || item.State == apps.StateFailed || item.State == apps.StateInstalling,
			CanInstall:    item.State == apps.StateNotInstalled || item.State == apps.StateFailed,
			CanUninstall:  item.State == apps.StateInstalled || item.State == apps.StateFailed,
			CanDeleteData: item.State == apps.StateNotInstalled && item.Project != "",
		})
	}
	return views
}

func installationStatus(state apps.InstallationState) (string, string) {
	switch state {
	case apps.StateInstalling:
		return "Установка", "accent"
	case apps.StateInstalled:
		return "Установлено", "success"
	case apps.StateFailed:
		return "Ошибка установки", "danger"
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
	for _, candidate := range snapshot.Disks {
		if candidate.Available {
			disk = candidate
			break
		}
	}
	diskValue := "Нет данных"
	diskDetail := "Диски недоступны"
	if disk.Available {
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
		{Key: "disk", Label: "Хранилище", Value: diskValue, Detail: diskDetail, Icon: "drive", Percent: roundedPercent(disk.UsagePercent), Tone: "blue", Available: disk.Available},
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
		return fmt.Sprintf("%d дн. %d ч.", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%d ч. %d мин.", hours, minutes)
	}
	return fmt.Sprintf("%d мин.", minutes)
}
