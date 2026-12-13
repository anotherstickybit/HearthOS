package server

import (
	"testing"

	"hearthos/internal/metrics"
)

func TestMetricViewsHandleUnavailableData(t *testing.T) {
	views := newMetricViews(metrics.Snapshot{})
	if len(views) != 4 {
		t.Fatalf("metric view count = %d", len(views))
	}
	for _, view := range views {
		if view.Available || view.Value != "Нет данных" || view.Percent != 0 {
			t.Errorf("unavailable view = %+v", view)
		}
	}
	system := newSystemView(metrics.Snapshot{})
	if system.Temperature != "Недоступна" || system.Uptime != "Нет данных" || system.Hostname != "Этот сервер" {
		t.Errorf("empty system view = %+v", system)
	}
}

func TestFormatBytes(t *testing.T) {
	tests := []struct {
		value uint64
		want  string
	}{
		{value: 0, want: "0 Б"},
		{value: 1023, want: "1023 Б"},
		{value: 1024, want: "1,0 КБ"},
		{value: 1536, want: "1,5 КБ"},
		{value: 1024 * 1024 * 1024, want: "1,0 ГБ"},
	}
	for _, test := range tests {
		if got := formatBytes(test.value); got != test.want {
			t.Errorf("formatBytes(%d) = %q, want %q", test.value, got, test.want)
		}
	}
}

func TestFormatUptime(t *testing.T) {
	if got := formatUptime(90060); got != "1 дн. 1 ч. 1 мин." {
		t.Errorf("day uptime = %q", got)
	}
	if got := formatUptime(3660); got != "1 ч. 1 мин." {
		t.Errorf("hour uptime = %q", got)
	}
	if got := formatUptime(120); got != "2 мин." {
		t.Errorf("minute uptime = %q", got)
	}
}
