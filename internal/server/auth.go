package server

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"hearthos/internal/auth"
	"hearthos/internal/domain"
	"hearthos/internal/files"
	"hearthos/internal/settings"
)

const sessionCookieName = "hearthos_session"

type sessionContextKey struct{}

type SetupCheck struct {
	Name   string
	OK     bool
	Detail string
}

type SetupChecker interface {
	Check(ctx context.Context) []SetupCheck
}

type SetupCheckerFunc func(ctx context.Context) []SetupCheck

func (fn SetupCheckerFunc) Check(ctx context.Context) []SetupCheck {
	return fn(ctx)
}

type authPageData struct {
	Title     string
	CSRFToken string
	Next      string
	Error     string
	Checks    []SetupCheck
	Values    settings.PublicValues
	RootsText string
	Setup     bool
}

func (h *handler) authentication(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.auth == nil || publicPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if !h.auth.Configured() && r.URL.Path != "/setup" {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeError(w, r, apiError{status: http.StatusUnauthorized, code: "setup_required", message: "initial setup required"})
			} else {
				http.Redirect(w, r, "/setup", http.StatusSeeOther)
			}
			return
		}
		switch r.URL.Path {
		case "/setup":
			if h.auth.Configured() {
				http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
				return
			}
		case "/login":
			if !h.auth.Configured() {
				http.Redirect(w, r, "/setup", http.StatusSeeOther)
				return
			}
		default:
			session, ok := h.requestSession(r)
			if !ok || !session.Authenticated {
				h.rejectUnauthenticated(w, r)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionContextKey{}, session)))
			return
		}

		session, ok := h.requestSession(r)
		if ok && session.Authenticated {
			http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
			return
		}
		if !ok && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			created, err := h.auth.Begin()
			if err != nil {
				respondError(w, r, domain.ErrInternal)
				return
			}
			session = created
			h.setSessionCookie(w, session)
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionContextKey{}, session)))
	})
}

func (h *handler) csrfProtection(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.auth == nil || publicPath(r.URL.Path) || safeMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}
		session, _ := r.Context().Value(sessionContextKey{}).(auth.Session)
		token := r.Header.Get("X-CSRF-Token")
		if token == "" && strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			if err := r.ParseForm(); err == nil {
				token = r.FormValue("csrf_token")
			}
		}
		if session.ID == "" || !h.auth.ValidateCSRF(session.ID, token) {
			writeError(w, r, apiError{status: http.StatusForbidden, code: "invalid_csrf", message: "invalid or missing CSRF token"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *handler) handleSetupPage(w http.ResponseWriter, r *http.Request) {
	values := h.settings.Public()
	data := authPageData{
		Title:     "Первичная настройка",
		CSRFToken: currentCSRFToken(r),
		Checks:    h.setupChecker.Check(r.Context()),
		Values:    values,
		RootsText: strings.Join(values.AllowedRoots, "\n"),
		Setup:     true,
	}
	h.renderAuthPage(w, r, http.StatusOK, "setup", data)
}

func (h *handler) handleSetup(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.renderSetupError(w, r, http.StatusBadRequest, "Проверьте поля настройки.")
		return
	}
	password := r.FormValue("password")
	if password != r.FormValue("password_confirmation") {
		h.renderSetupError(w, r, http.StatusBadRequest, "Пароли не совпадают.")
		return
	}
	if err := auth.ValidatePassword(password); err != nil {
		h.renderSetupError(w, r, http.StatusBadRequest, "Пароль должен содержать не менее 3 символов и не более 72 байт.")
		return
	}
	roots := splitRoots(r.FormValue("allowed_roots"))
	normalized, err := files.NormalizeRoots(roots)
	if err != nil {
		h.renderSetupError(w, r, http.StatusBadRequest, publicErrorMessage(err))
		return
	}
	interval := h.settings.Get().RefreshInterval
	rootPaths := make([]string, 0, len(normalized))
	for _, root := range normalized {
		rootPaths = append(rootPaths, root.Path)
	}
	if err := h.settings.UpdateGeneral(rootPaths, interval); err != nil {
		h.renderSetupError(w, r, http.StatusBadRequest, publicErrorMessage(err))
		return
	}
	if err := h.files.UpdateRoots(rootPaths); err != nil {
		h.renderSetupError(w, r, http.StatusBadRequest, publicErrorMessage(err))
		return
	}
	if err := h.auth.Setup(password); err != nil {
		h.renderSetupError(w, r, http.StatusConflict, publicErrorMessage(err))
		return
	}
	session, err := h.auth.Login("", password)
	if err != nil {
		respondError(w, r, domain.ErrInternal)
		return
	}
	h.setSessionCookie(w, session)
	http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
}

func (h *handler) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	data := authPageData{Title: "Вход", CSRFToken: currentCSRFToken(r), Next: safeNext(r.URL.Query().Get("next"))}
	h.renderAuthPage(w, r, http.StatusOK, "login", data)
}

func (h *handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.renderLoginError(w, r, http.StatusBadRequest, "Проверьте поля входа.", "")
		return
	}
	next := safeNext(r.FormValue("next"))
	key := loginRateLimitKey(r)
	if !h.auth.LoginAllowed(key) {
		h.renderLoginError(w, r, http.StatusTooManyRequests, "Слишком много попыток. Повторите через минуту.", next)
		return
	}
	session, err := h.auth.Login(currentSessionID(r), r.FormValue("password"))
	if err != nil {
		h.auth.RecordLoginFailure(key)
		h.renderLoginError(w, r, http.StatusUnauthorized, "Неверный пароль.", next)
		return
	}
	h.auth.RecordLoginSuccess(key)
	h.setSessionCookie(w, session)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (h *handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	h.auth.Logout(currentSessionID(r))
	h.clearSessionCookie(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (h *handler) renderSetupError(w http.ResponseWriter, r *http.Request, status int, message string) {
	values := h.settings.Public()
	if roots := r.FormValue("allowed_roots"); roots != "" {
		values.AllowedRoots = splitRoots(roots)
	}
	data := authPageData{
		Title:     "Первичная настройка",
		CSRFToken: currentCSRFToken(r),
		Error:     message,
		Checks:    h.setupChecker.Check(r.Context()),
		Values:    values,
		RootsText: strings.Join(values.AllowedRoots, "\n"),
		Setup:     true,
	}
	h.renderAuthPage(w, r, status, "setup", data)
}

func (h *handler) renderLoginError(w http.ResponseWriter, r *http.Request, status int, message, next string) {
	data := authPageData{Title: "Вход", CSRFToken: currentCSRFToken(r), Next: next, Error: message}
	h.renderAuthPage(w, r, status, "login", data)
}

func (h *handler) renderAuthPage(w http.ResponseWriter, r *http.Request, status int, templateName string, data authPageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := h.templates.ExecuteTemplate(w, templateName, data); err != nil {
		h.logger.Error("render authentication page", "error", err)
	}
}

func (h *handler) requestSession(r *http.Request) (auth.Session, bool) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return auth.Session{}, false
	}
	return h.auth.Session(cookie.Value)
}

func (h *handler) setSessionCookie(w http.ResponseWriter, session auth.Session) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    session.ID,
		Path:     "/",
		Expires:  session.ExpiresAt,
		MaxAge:   max(0, int(time.Until(session.ExpiresAt).Seconds())),
		HttpOnly: true,
		Secure:   h.auth.SecureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *handler) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(1, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.auth.SecureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *handler) rejectUnauthenticated(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeError(w, r, apiError{status: http.StatusUnauthorized, code: "unauthorized", message: "authentication required"})
		return
	}
	location := "/login?next=" + url.QueryEscape(r.URL.RequestURI())
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", location)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	http.Redirect(w, r, location, http.StatusSeeOther)
}

func publicPath(path string) bool {
	return path == "/api/health" || path == "/api/v1/health" || strings.HasPrefix(path, "/static/")
}

func safeMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

func safeNext(value string) string {
	if value == "" || !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || strings.Contains(value, "\\") {
		return "/dashboard"
	}
	return value
}

func currentCSRFToken(r *http.Request) string {
	session, _ := r.Context().Value(sessionContextKey{}).(auth.Session)
	return session.CSRFToken
}

func currentSessionID(r *http.Request) string {
	session, _ := r.Context().Value(sessionContextKey{}).(auth.Session)
	return session.ID
}

func loginRateLimitKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func splitRoots(value string) []string {
	var roots []string
	for line := range strings.SplitSeq(value, "\n") {
		for root := range strings.SplitSeq(line, ",") {
			if root = strings.TrimSpace(root); root != "" {
				roots = append(roots, root)
			}
		}
	}
	return roots
}
