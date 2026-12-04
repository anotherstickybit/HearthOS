package server

import (
	"fmt"
	"math"
	"strings"
	"time"

	"hearthos/internal/metrics"
)

type pageData struct {
	Title           string
	Description     string
	ActivePath      string
	ContentTemplate string
	Metrics         []metricView
	System          systemView
	MetricsError    bool
	MetricsDegraded bool
	Applications    []applicationView
	Downloads       []downloadView
	Files           []fileView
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
	Name      string
	Slug      string
	Status    string
	Tone      string
	Image     string
	Version   string
	Resources string
	Ports     string
	Managed   bool
	Selected  bool
	Logs      []string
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
		Applications: []applicationView{
			{
				Name: "qBittorrent", Slug: "qbittorrent", Status: "Работает", Tone: "success",
				Image: "linuxserver/qbittorrent", Version: "5.0.4", Resources: "2,1% · 186 МБ",
				Ports: "8081 · 6881", Managed: true, Selected: true,
				Logs: []string{
					"2026-11-30 17:20:01  WebUI: доступен на порту 8081",
					"2026-11-30 17:20:03  Соединение с HearthOS установлено",
					"2026-11-30 17:20:04  Отслеживается 3 раздачи",
				},
			},
			{Name: "Plex", Slug: "plex", Status: "Работает", Tone: "success", Image: "linuxserver/plex", Version: "1.41.5", Resources: "5,4% · 624 МБ", Ports: "32400", Managed: true},
			{Name: "Deluge", Slug: "deluge", Status: "Внешний", Tone: "neutral", Image: "linuxserver/deluge", Version: "2.1.1", Resources: "0,4% · 92 МБ", Ports: "8112", Managed: false},
		},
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
