package server

import (
	"net/http"
	"strings"
)

const (
	maxRequestTarget = 8 << 10
	maxRequestBody   = 2 << 20
)

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("X-Frame-Options", "DENY")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		header.Set("Cross-Origin-Opener-Policy", "same-origin")
		header.Set("Cross-Origin-Resource-Policy", "same-origin")
		header.Set("Content-Security-Policy", "default-src 'self'; base-uri 'self'; object-src 'none'; frame-ancestors 'none'; form-action 'self'; img-src 'self' data:; font-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline' 'unsafe-eval'; connect-src 'self'")
		if r.TLS != nil {
			header.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

func requestLimits(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.RequestURI) > maxRequestTarget {
			writeError(w, r, apiError{status: http.StatusRequestURITooLong, code: "request_target_too_long", message: "request target is too long"})
			return
		}
		if safeMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}
		if !largeBodyPath(r.URL.Path) {
			if r.ContentLength > maxRequestBody {
				writeError(w, r, apiError{status: http.StatusRequestEntityTooLarge, code: "request_body_too_large", message: "request body is too large"})
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
		}
		next.ServeHTTP(w, r)
	})
}

func largeBodyPath(path string) bool {
	return path == "/api/v1/files/upload" || path == "/api/v1/downloads/file" || strings.HasPrefix(path, "/api/v1/downloads/") && strings.HasSuffix(path, "/file")
}
