package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSecurityHeadersAndRequestLimits(t *testing.T) {
	handler := newTestHandler(t, fakeHealthChecker{})
	response := performRequest(handler, http.MethodGet, "/api/health")
	for name, expected := range map[string]string{
		"X-Content-Type-Options":     "nosniff",
		"X-Frame-Options":            "DENY",
		"Referrer-Policy":            "no-referrer",
		"Cross-Origin-Opener-Policy": "same-origin",
	} {
		if value := response.Header().Get(name); value != expected {
			t.Errorf("%s = %q, want %q", name, value, expected)
		}
	}
	if policy := response.Header().Get("Content-Security-Policy"); !strings.Contains(policy, "frame-ancestors 'none'") || !strings.Contains(policy, "object-src 'none'") {
		t.Fatalf("Content-Security-Policy = %q", policy)
	}

	large := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/settings/general", strings.NewReader(strings.Repeat("x", maxRequestBody+1)))
	largeResponse := httptest.NewRecorder()
	handler.ServeHTTP(largeResponse, large)
	assertErrorResponse(t, largeResponse, http.StatusRequestEntityTooLarge, "request_body_too_large")

	longTarget := httptest.NewRecorder()
	handler.ServeHTTP(longTarget, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/"+strings.Repeat("a", maxRequestTarget+1), nil))
	assertErrorResponse(t, longTarget, http.StatusRequestURITooLong, "request_target_too_long")
}
