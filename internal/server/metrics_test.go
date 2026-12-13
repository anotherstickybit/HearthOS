package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"hearthos/internal/metrics"
)

func TestMetricsEndpoints(t *testing.T) {
	provider := metrics.NewFakeProvider(testMetricsSnapshot())
	handler := newMetricsTestHandler(t, provider)
	for _, path := range []string{"/api/metrics", "/api/v1/metrics"} {
		response := performRequest(handler, http.MethodGet, path)
		if response.Code != http.StatusOK {
			t.Fatalf("%s status = %d, body = %s", path, response.Code, response.Body.String())
		}
		var snapshot metrics.Snapshot
		if err := json.Unmarshal(response.Body.Bytes(), &snapshot); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		if snapshot.CPU.UsagePercent != 31 || snapshot.Memory.FreeBytes != 6*1024*1024*1024 {
			t.Errorf("%s snapshot = %+v", path, snapshot)
		}
		if response.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("Cache-Control = %q", response.Header().Get("Cache-Control"))
		}
	}
}

func TestMetricsEndpointProviderFailure(t *testing.T) {
	provider := metrics.NewFakeProvider()
	provider.SetError(errors.New("secret provider details"))
	handler := newMetricsTestHandler(t, provider)
	response := performRequest(handler, http.MethodGet, "/api/metrics")
	assertErrorResponse(t, response, http.StatusServiceUnavailable, "unavailable")
	if strings.Contains(response.Body.String(), "secret") {
		t.Fatalf("response leaked provider error: %s", response.Body.String())
	}
}

func TestMetricsStreamSendsSnapshotAndStopsOnDisconnect(t *testing.T) {
	provider := metrics.NewFakeProvider(testMetricsSnapshot())
	handler := newMetricsTestHandler(t, provider)
	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/metrics/stream", nil)
	response := newFlushRecorder()
	done := make(chan struct{})
	go func() {
		handler.ServeHTTP(response, request)
		close(done)
	}()

	select {
	case <-response.flushed:
	case <-time.After(time.Second):
		t.Fatal("initial SSE event was not flushed")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("SSE handler did not stop after disconnect")
	}
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d", response.Code)
	}
	if contentType := response.Header().Get("Content-Type"); contentType != "text/event-stream" {
		t.Fatalf("Content-Type = %q", contentType)
	}
	body := response.Body.String()
	for _, expected := range []string{"retry: 1000", "event: metrics", `"usage_percent":31`} {
		if !strings.Contains(body, expected) {
			t.Errorf("stream does not contain %q: %s", expected, body)
		}
	}
}

func TestDashboardUsesMetricsAndExplicitEmptySummaries(t *testing.T) {
	handler := newMetricsTestHandler(t, metrics.NewFakeProvider(testMetricsSnapshot()))
	response := performRequest(handler, http.MethodGet, "/dashboard")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	for _, expected := range []string{"data-metric-card=\"cpu\"", ">31%<", "8,0 ГБ / 16,0 ГБ", "Свободно 500,0 ГБ · /", "43,2 °C", "Нет подключённых приложений", "Нет активных загрузок", "Очередь пуста"} {
		if !strings.Contains(body, expected) {
			t.Errorf("dashboard does not contain %q", expected)
		}
	}
	for _, excluded := range []string{"The.Sentinel", "linuxserver/deluge", "12 дн. 4 ч."} {
		if strings.Contains(body, excluded) {
			t.Errorf("dashboard contains stale demo value %q", excluded)
		}
	}
}

func TestSidebarShowsExactUptime(t *testing.T) {
	handler := newMetricsTestHandler(t, metrics.NewFakeProvider(testMetricsSnapshot()))
	response := performRequest(handler, http.MethodGet, "/applications")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	for _, expected := range []string{"data-server-uptime", `data-uptime-seconds="90060"`, "В сети · 1 дн. 1 ч. 1 мин."} {
		if !strings.Contains(body, expected) {
			t.Errorf("sidebar does not contain %q", expected)
		}
	}
	if strings.Contains(body, "12 дней") {
		t.Errorf("sidebar still contains stale demo value %q", "12 дней")
	}
}

func TestDashboardSurvivesMetricsFailure(t *testing.T) {
	provider := metrics.NewFakeProvider()
	provider.SetError(errors.New("provider offline"))
	handler := newMetricsTestHandler(t, provider)
	response := performRequest(handler, http.MethodGet, "/dashboard")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "Метрики временно недоступны") {
		t.Fatalf("degraded dashboard alert is missing: %s", response.Body.String())
	}
}

func newMetricsTestHandler(t *testing.T, provider metrics.Provider) http.Handler {
	t.Helper()
	service := metrics.NewService(provider, time.Second)
	handler, err := NewHandler(Options{Metrics: service})
	if err != nil {
		t.Fatalf("create handler: %v", err)
	}
	return handler
}

func testMetricsSnapshot() metrics.Snapshot {
	return metrics.Snapshot{
		CollectedAt: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC),
		CPU:         metrics.CPUStat{Available: true, UsagePercent: 31, LogicalCores: 8},
		Memory: metrics.MemoryStat{
			Available: true, TotalBytes: 16 * 1024 * 1024 * 1024, UsedBytes: 8 * 1024 * 1024 * 1024,
			FreeBytes: 6 * 1024 * 1024 * 1024, UsagePercent: 50,
		},
		Disks: []metrics.DiskStat{{
			Path: "/", Available: true, TotalBytes: 1000 * 1024 * 1024 * 1024,
			UsedBytes: 500 * 1024 * 1024 * 1024, FreeBytes: 500 * 1024 * 1024 * 1024, UsagePercent: 50,
		}},
		Network:      metrics.NetworkStat{Available: true, ReceiveBytesPerSecond: 1024 * 1024, TransmitBytesPerSecond: 512 * 1024},
		Temperatures: []metrics.TemperatureStat{{Sensor: "cpu", Celsius: 43.2}},
		System:       metrics.SystemStat{Hostname: "test-server", UptimeSeconds: 90060, Platform: "TestOS", PlatformVersion: "1.0", Architecture: "arm64"},
	}
}

type flushRecorder struct {
	*httptest.ResponseRecorder
	flushed chan struct{}
	once    sync.Once
}

func newFlushRecorder() *flushRecorder {
	return &flushRecorder{ResponseRecorder: httptest.NewRecorder(), flushed: make(chan struct{})}
}

func (recorder *flushRecorder) Flush() {
	recorder.ResponseRecorder.Flush()
	recorder.once.Do(func() { close(recorder.flushed) })
}
