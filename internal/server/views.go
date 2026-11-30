package server

type pageData struct {
	Title           string
	Description     string
	ActivePath      string
	ContentTemplate string
	Metrics         []metricView
	Applications    []applicationView
	Downloads       []downloadView
	Files           []fileView
}

type metricView struct {
	Label   string
	Value   string
	Detail  string
	Icon    string
	Percent int
	Tone    string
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

func newPageData(path string) pageData {
	data := pageData{
		ActivePath: path,
		Metrics: []metricView{
			{Label: "Процессор", Value: "24%", Detail: "4 ядра · 47,8 °C", Icon: "cpu", Percent: 24, Tone: "accent"},
			{Label: "Память", Value: "3,8 / 8 ГБ", Detail: "Свободно 4,2 ГБ", Icon: "memory", Percent: 48, Tone: "purple"},
			{Label: "Хранилище", Value: "1,2 / 2 ТБ", Detail: "Свободно 0,8 ТБ", Icon: "drive", Percent: 60, Tone: "blue"},
			{Label: "Сеть", Value: "12,4 МБ/с", Detail: "↓ 11,8 · ↑ 0,6 МБ/с", Icon: "network", Percent: 38, Tone: "green"},
		},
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
	}
	return data
}
