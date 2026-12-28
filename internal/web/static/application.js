const checkIcon = '<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="m5 12 4 4L19 6"/></svg>';
const alertIcon = '<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="M12 3 2 21h20L12 3Z"/><path d="M12 9v5m0 3h.01"/></svg>';

document.addEventListener('alpine:init', () => {
    Alpine.data('themeToggle', () => ({
        theme: document.documentElement.dataset.theme || 'dark',
        toggle() {
            this.theme = this.theme === 'dark' ? 'light' : 'dark';
            document.documentElement.dataset.theme = this.theme;
            try {
                localStorage.setItem('hearthos-theme', this.theme);
            } catch (_) {
                return;
            }
        },
    }));

    Alpine.data('confirmDialog', () => ({
        isOpen: false,
        title: '',
        message: '',
        confirmLabel: 'Подтвердить',
        successMessage: '',
        request: null,
        open(detail = {}) {
            this.title = detail.title || 'Подтвердите действие';
            this.message = detail.message || 'Это действие нельзя отменить.';
            this.confirmLabel = detail.confirmLabel || 'Подтвердить';
            this.successMessage = detail.successMessage || 'Действие выполнено';
            this.request = detail.request || null;
            this.isOpen = true;
            this.$nextTick(() => this.$refs.dialog.showModal());
        },
        close() {
            if (this.$refs.dialog.open) {
                this.$refs.dialog.close();
            }
            this.isOpen = false;
        },
        accept() {
            const message = this.successMessage;
            const request = this.request;
            this.close();
            if (request?.url) {
                htmx.ajax('POST', request.url, { target: '#page-content', swap: 'innerHTML', values: request.body || {} });
                return;
            }
            window.dispatchEvent(new CustomEvent('toast', { detail: { message, tone: 'success' } }));
        },
    }));

    Alpine.data('toastStack', () => ({
        toasts: [],
        nextId: 1,
        checkIcon,
        alertIcon,
        add(detail = {}) {
            const id = this.nextId++;
            this.toasts.push({ id, message: detail.message || 'Готово', tone: detail.tone || 'success' });
            setTimeout(() => this.remove(id), 5000);
        },
        remove(id) {
            this.toasts = this.toasts.filter((toast) => toast.id !== id);
        },
    }));

    Alpine.data('tabs', (initialTabs) => ({
        tabs: initialTabs,
        active: initialTabs[0],
        move(event, direction) {
            const current = this.tabs.indexOf(this.active);
            const next = (current + direction + this.tabs.length) % this.tabs.length;
            this.active = this.tabs[next];
            document.getElementById(`tab-${this.active}`).focus();
        },
    }));

    Alpine.data('metricsDashboard', () => ({
        source: null,
        reconnectTimer: null,
        reconnectAttempt: 0,
        stopped: false,
        refreshing: false,
        connectionState: 'connecting',
        connectionLabel: 'Подключаемся…',
        snapshot: null,
        onPageHide: null,
        onPageShow: null,
        init() {
            this.onPageHide = () => this.stop();
            this.onPageShow = (event) => {
                if (event.persisted) {
                    this.stopped = false;
                    this.connect();
                }
            };
            window.addEventListener('pagehide', this.onPageHide);
            window.addEventListener('pageshow', this.onPageShow);
            this.connect();
        },
        destroy() {
            this.stop();
            window.removeEventListener('pagehide', this.onPageHide);
            window.removeEventListener('pageshow', this.onPageShow);
        },
        connect() {
            if (this.stopped || this.source) {
                return;
            }
            clearTimeout(this.reconnectTimer);
            this.connectionState = 'connecting';
            this.connectionLabel = 'Подключаемся…';
            const source = new EventSource('/api/metrics/stream');
            this.source = source;
            source.onopen = () => {
                if (this.source !== source) return;
                this.reconnectAttempt = 0;
                this.connectionState = 'connected';
                this.connectionLabel = 'Данные обновляются';
            };
            source.addEventListener('metrics', (event) => {
                if (this.source !== source) return;
                try {
                    this.apply(JSON.parse(event.data));
                } catch (_) {
                    this.connectionLabel = 'Получены некорректные данные';
                }
            });
            source.onerror = () => {
                if (this.source !== source) return;
                source.close();
                this.source = null;
                if (this.stopped) return;
                this.connectionState = 'reconnecting';
                this.connectionLabel = 'Повторное подключение…';
                this.scheduleReconnect();
            };
        },
        scheduleReconnect() {
            clearTimeout(this.reconnectTimer);
            const delay = Math.min(30000, 1000 * (2 ** this.reconnectAttempt));
            this.reconnectAttempt++;
            this.reconnectTimer = setTimeout(() => this.connect(), delay);
        },
        stop() {
            this.stopped = true;
            clearTimeout(this.reconnectTimer);
            if (this.source) {
                this.source.close();
                this.source = null;
            }
            this.connectionState = 'offline';
            this.connectionLabel = 'Обновление остановлено';
        },
        async refresh() {
            if (this.refreshing) return;
            this.refreshing = true;
            try {
                const response = await fetch('/api/metrics', { cache: 'no-store' });
                if (!response.ok) throw new Error('metrics unavailable');
                this.apply(await response.json());
                window.dispatchEvent(new CustomEvent('toast', { detail: { message: 'Данные обновлены', tone: 'success' } }));
            } catch (_) {
                window.dispatchEvent(new CustomEvent('toast', { detail: { message: 'Не удалось обновить метрики', tone: 'danger' } }));
            } finally {
                this.refreshing = false;
            }
        },
        apply(snapshot) {
            this.snapshot = snapshot;
            const temperature = snapshot.temperatures?.length
                ? `${this.decimal(snapshot.temperatures[0].celsius)} °C`
                : 'Температура недоступна';
            const cpuDetail = snapshot.cpu.logical_cores > 0
                ? `Логических ядер: ${snapshot.cpu.logical_cores} · ${temperature}`
                : temperature;
            this.setMetric('cpu', snapshot.cpu.available, snapshot.cpu.available ? `${Math.round(snapshot.cpu.usage_percent)}%` : 'Нет данных', cpuDetail, snapshot.cpu.usage_percent);

            const memory = snapshot.memory;
            this.setMetric(
                'memory',
                memory.available,
                memory.available ? `${this.bytes(memory.used_bytes)} / ${this.bytes(memory.total_bytes)}` : 'Нет данных',
                memory.available ? `Свободно ${this.bytes(memory.free_bytes)}` : 'Показатели памяти недоступны',
                memory.usage_percent,
            );

            const disks = this.storageWidgetDisks(snapshot.disks);
            const disk = disks.find((item) => item.available);
            this.setMetric(
                'disk',
                Boolean(disk),
                disk ? `${this.bytes(disk.used_bytes)} / ${this.bytes(disk.total_bytes)}` : 'Нет данных',
                disk ? `Свободно ${this.bytes(disk.free_bytes)} · ${disk.path}` : 'Диски недоступны',
                disk?.usage_percent || 0,
            );
            this.setMetricDisks(disks);

            const network = snapshot.network;
            const totalRate = network.receive_bytes_per_second + network.transmit_bytes_per_second;
            this.setMetric(
                'network',
                network.available,
                network.available ? this.rate(totalRate) : 'Нет данных',
                network.available ? `↓ ${this.rate(network.receive_bytes_per_second)} · ↑ ${this.rate(network.transmit_bytes_per_second)}` : 'Сетевые счётчики недоступны',
                network.available ? Math.min(totalRate / (100 * 1024 * 1024) * 100, 100) : 0,
            );

            this.setSystem('uptime', snapshot.system.uptime_seconds > 0 ? this.uptime(snapshot.system.uptime_seconds) : 'Нет данных');
            this.setSystem('temperature', snapshot.temperatures?.length ? `${this.decimal(snapshot.temperatures[0].celsius)} °C` : 'Недоступна');
            const platform = `${snapshot.system.platform || snapshot.system.os || ''} ${snapshot.system.platform_version || ''}`.trim();
            this.setSystem('os', platform ? `${platform} · ${snapshot.system.architecture || ''}`.trim() : 'Нет данных');
        },
        setMetric(key, available, value, detail, percent) {
            const card = this.$root.querySelector(`[data-metric-card="${key}"]`);
            if (!card) return;
            card.querySelector('.metric-card__value').textContent = value;
            const detailElement = card.querySelector('.metric-card__detail');
            detailElement.textContent = detail;
            detailElement.title = detail;
            card.querySelector('.status-dot').classList.toggle('status-dot--warning', !available);
            const normalized = Math.max(0, Math.min(100, Number.isFinite(percent) ? percent : 0));
            const progress = card.querySelector('.progress');
            progress.setAttribute('aria-valuenow', String(Math.round(normalized)));
            card.querySelector('.progress__value').style.width = `${normalized}%`;
        },
        // The storage widget shows the root filesystem and disks mounted under
        // /mnt; other paths (e.g. the data directory) duplicate an already
        // reported filesystem and are omitted. Mirrors isStorageWidgetDisk in
        // internal/server/views.go.
        storageWidgetDisks(disks) {
            return (disks || []).filter((disk) => {
                const path = disk?.path || '';
                return path === '/' || path === '/mnt' || path.startsWith('/mnt/');
            });
        },
        setMetricDisks(disks) {
            const card = this.$root.querySelector('[data-metric-card="disk"]');
            if (!card) return;
            let primarySeen = false;
            const rows = [];
            for (const disk of disks || []) {
                if (disk && disk.available && !primarySeen) {
                    primarySeen = true;
                    continue;
                }
                rows.push(disk);
            }
            let container = card.querySelector('[data-metric-disks]');
            if (rows.length === 0) {
                if (container) container.remove();
                return;
            }
            if (!container) {
                container = document.createElement('div');
                container.className = 'metric-card__disks';
                container.setAttribute('data-metric-disks', '');
                card.querySelector('.progress').insertAdjacentElement('afterend', container);
            }
            container.replaceChildren(...rows.map((disk) => this.buildDiskRow(disk)));
        },
        buildDiskRow(disk) {
            const row = document.createElement('div');
            row.className = 'metric-card__disk';
            const heading = document.createElement('div');
            heading.className = 'metric-card__disk-heading';
            const path = document.createElement('span');
            path.className = 'metric-card__disk-path';
            path.textContent = disk.path || '';
            heading.append(path);
            const normalized = Math.max(0, Math.min(100, Number.isFinite(disk.usage_percent) ? disk.usage_percent : 0));
            if (!disk.available) {
                const badge = document.createElement('span');
                badge.className = 'badge badge--danger';
                badge.textContent = 'Недоступен';
                heading.append(badge);
                const error = document.createElement('small');
                error.className = 'metric-card__disk-error';
                error.textContent = disk.error || '';
                row.append(heading, error);
                return row;
            }
            const percent = document.createElement('span');
            percent.textContent = `${Math.round(normalized)}%`;
            heading.append(percent);
            const meta = document.createElement('div');
            meta.className = 'metric-card__disk-meta';
            const used = document.createElement('span');
            used.textContent = `${this.bytes(disk.used_bytes)} из ${this.bytes(disk.total_bytes)}`;
            const free = document.createElement('span');
            free.textContent = `Свободно ${this.bytes(disk.free_bytes)}`;
            meta.append(used, free);
            const progress = document.createElement('div');
            progress.className = 'progress';
            progress.setAttribute('role', 'progressbar');
            progress.setAttribute('aria-label', disk.path || '');
            progress.setAttribute('aria-valuemin', '0');
            progress.setAttribute('aria-valuemax', '100');
            progress.setAttribute('aria-valuenow', String(Math.round(normalized)));
            const value = document.createElement('span');
            value.className = 'progress__value progress__value--blue';
            value.style.width = `${Math.round(normalized)}%`;
            progress.append(value);
            row.append(heading, meta, progress);
            return row;
        },
        setSystem(key, value) {
            const element = this.$root.querySelector(`[data-system="${key}"]`);
            if (element) element.textContent = value;
        },
        decimal(value) {
            return (Number.isFinite(value) ? value : 0).toLocaleString('ru-RU', { minimumFractionDigits: 1, maximumFractionDigits: 1 });
        },
        bytes(value) {
            if (value < 1024) return `${value} Б`;
            const units = ['КБ', 'МБ', 'ГБ', 'ТБ', 'ПБ', 'ЭБ'];
            let scaled = value;
            let unit = -1;
            do {
                scaled /= 1024;
                unit++;
            } while (scaled >= 1024 && unit < units.length - 1);
            return `${this.decimal(scaled)} ${units[unit]}`;
        },
        rate(value) {
            return `${this.decimal(value / (1024 * 1024))} МБ/с`;
        },
        uptime(seconds) {
            return formatUptimeText(seconds);
        },
    }));

    Alpine.data('downloadsAutoRefresh', () => ({
        timer: null,
        refreshing: false,
        init() {
            this.timer = setInterval(() => this.refresh(), 5000);
        },
        destroy() {
            clearInterval(this.timer);
        },
        hasPendingInput() {
            const fileInput = this.$root.querySelector('input[type="file"]');
            if (fileInput && fileInput.files.length > 0) return true;
            for (const input of this.$root.querySelectorAll('input:not([type="file"])')) {
                if (input.value !== input.defaultValue) return true;
            }
            for (const select of this.$root.querySelectorAll('select')) {
                const defaultOption = Array.from(select.options).find((option) => option.defaultSelected) || select.options[0];
                if (select.value !== (defaultOption ? defaultOption.value : '')) return true;
            }
            return false;
        },
        async refresh() {
            if (this.refreshing || document.hidden || !document.hasFocus()) return;
            if (this.hasPendingInput() || this.$root.querySelector(':focus, details[open]')) return;
            this.refreshing = true;
            try {
                await htmx.ajax('GET', '/downloads', { target: '#page-content', swap: 'innerHTML' });
            } finally {
                this.refreshing = false;
            }
        },
    }));

    Alpine.data('applicationLogStream', (containerID) => ({
        source: null,
        reconnectTimer: null,
        reconnectAttempt: 0,
        stopped: false,
        connectionLabel: 'Подключаемся…',
        onPageHide: null,
        onPageShow: null,
        init() {
            this.onPageHide = () => this.stop();
            this.onPageShow = (event) => {
                if (event.persisted) {
                    this.stopped = false;
                    this.connect();
                }
            };
            window.addEventListener('pagehide', this.onPageHide);
            window.addEventListener('pageshow', this.onPageShow);
            this.connect();
        },
        destroy() {
            this.stop();
            window.removeEventListener('pagehide', this.onPageHide);
            window.removeEventListener('pageshow', this.onPageShow);
        },
        connect() {
            if (this.stopped || this.source) return;
            clearTimeout(this.reconnectTimer);
            this.connectionLabel = 'Подключаемся…';
            const source = new EventSource(`/api/v1/applications/${encodeURIComponent(containerID)}/logs/stream?tail=100`);
            this.source = source;
            source.addEventListener('ready', () => {
                if (this.source !== source) return;
                this.reconnectAttempt = 0;
                this.connectionLabel = 'Журнал обновляется';
                this.$refs.output.replaceChildren();
            });
            source.addEventListener('log', (event) => {
                if (this.source !== source) return;
                try {
                    this.append(JSON.parse(event.data));
                } catch (_) {
                    this.connectionLabel = 'Получены некорректные данные';
                }
            });
            source.addEventListener('end', () => {
                if (this.source !== source) return;
                source.close();
                this.source = null;
                this.connectionLabel = 'Поток журнала завершён';
            });
            source.onerror = () => {
                if (this.source !== source) return;
                source.close();
                this.source = null;
                if (this.stopped) return;
                this.connectionLabel = 'Повторное подключение…';
                this.scheduleReconnect();
            };
        },
        scheduleReconnect() {
            clearTimeout(this.reconnectTimer);
            const delay = Math.min(30000, 1000 * (2 ** this.reconnectAttempt));
            this.reconnectAttempt++;
            this.reconnectTimer = setTimeout(() => this.connect(), delay);
        },
        stop() {
            this.stopped = true;
            clearTimeout(this.reconnectTimer);
            if (this.source) {
                this.source.close();
                this.source = null;
            }
            this.connectionLabel = 'Обновление остановлено';
        },
        append(line) {
            const output = this.$refs.output;
            output.querySelector('[data-log-empty]')?.remove();
            const entry = document.createElement('span');
            entry.textContent = line;
            output.append(entry);
            while (output.childElementCount > 500) output.firstElementChild.remove();
            output.scrollTop = output.scrollHeight;
        },
    }));
});

document.body.addEventListener('htmx:configRequest', (event) => {
    if (['GET', 'HEAD', 'OPTIONS'].includes(event.detail.verb.toUpperCase())) return;
    const token = document.querySelector('meta[name="csrf-token"]')?.content;
    if (token) event.detail.headers['X-CSRF-Token'] = token;
});

document.body.addEventListener('htmx:afterSwap', (event) => {
    if (event.detail.target?.id === 'page-content') {
        event.detail.target.focus({ preventScroll: true });
        window.scrollTo({ top: 0, behavior: 'instant' });
    }
});

document.body.addEventListener('htmx:responseError', () => {
    window.dispatchEvent(new CustomEvent('toast', {
        detail: { message: 'Не удалось загрузить раздел. Попробуйте ещё раз.', tone: 'danger' },
    }));
});

function formatUptimeText(seconds) {
    const days = Math.floor(seconds / 86400);
    const hours = Math.floor((seconds % 86400) / 3600);
    const minutes = Math.floor((seconds % 3600) / 60);
    if (days > 0) return `${days} дн. ${hours} ч. ${minutes} мин.`;
    if (hours > 0) return `${hours} ч. ${minutes} мин.`;
    return `${minutes} мин.`;
}

function initSidebarUptime() {
    const element = document.querySelector('[data-server-uptime]');
    if (!element) return;
    let seconds = Number.parseInt(element.dataset.uptimeSeconds || '0', 10);
    if (!Number.isFinite(seconds) || seconds <= 0) return;
    const render = () => {
        element.textContent = `В сети · ${formatUptimeText(seconds)}`;
    };
    const sync = async () => {
        try {
            const response = await fetch('/api/metrics', { cache: 'no-store' });
            if (!response.ok) return;
            const snapshot = await response.json();
            const uptime = snapshot?.system?.uptime_seconds;
            if (Number.isFinite(uptime) && uptime > 0) {
                seconds = Math.floor(uptime);
                render();
            }
        } catch (_) {
            // Keep the last known value when metrics are temporarily unavailable.
        }
    };
    render();
    setInterval(sync, 60000);
}

document.addEventListener('DOMContentLoaded', initSidebarUptime);
