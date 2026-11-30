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
        open(detail = {}) {
            this.title = detail.title || 'Подтвердите действие';
            this.message = detail.message || 'Это действие нельзя отменить.';
            this.confirmLabel = detail.confirmLabel || 'Подтвердить';
            this.successMessage = detail.successMessage || 'Действие выполнено';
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
            this.close();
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
