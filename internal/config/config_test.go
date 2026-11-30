package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadUsesDefaultsWhenOptionalFileIsMissing(t *testing.T) {
	cfg, err := load(filepath.Join(t.TempDir(), "missing.yaml"), false, emptyEnvironment)
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}
	if cfg.Server.ListenAddr != defaultListenAddr {
		t.Fatalf("listen address = %q, want %q", cfg.Server.ListenAddr, defaultListenAddr)
	}
	if cfg.DataDir != defaultDataDir {
		t.Fatalf("data directory = %q, want %q", cfg.DataDir, defaultDataDir)
	}
	if cfg.Server.ReadHeaderTimeout != 5*time.Second {
		t.Fatalf("read header timeout = %s", cfg.Server.ReadHeaderTimeout)
	}
}

func TestLoadReadsYAMLAndAppliesEnvironmentPrecedence(t *testing.T) {
	path := writeTestConfig(t, `
server:
  listen_address: "127.0.0.1:9000"
  read_timeout: "20s"
  idle_timeout: "90s"
data_dir: "./yaml-data"
log:
  level: "debug"
  format: "text"
`)
	environment := map[string]string{
		"HEARTHOS_LISTEN_ADDR":  "127.0.0.1:9100",
		"HEARTHOS_DATA_DIR":     "./env-data",
		"HEARTHOS_READ_TIMEOUT": "25s",
		"HEARTHOS_LOG_FORMAT":   "json",
	}
	cfg, err := load(path, true, mapEnvironment(environment))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if cfg.Server.ListenAddr != "127.0.0.1:9100" {
		t.Errorf("listen address = %q", cfg.Server.ListenAddr)
	}
	if cfg.DataDir != "./env-data" {
		t.Errorf("data directory = %q", cfg.DataDir)
	}
	if cfg.Server.ReadTimeout != 25*time.Second {
		t.Errorf("read timeout = %s", cfg.Server.ReadTimeout)
	}
	if cfg.Server.IdleTimeout != 90*time.Second {
		t.Errorf("idle timeout = %s", cfg.Server.IdleTimeout)
	}
	if cfg.Log.Level != "debug" || cfg.Log.Format != "json" {
		t.Errorf("log config = %+v", cfg.Log)
	}
}

func TestLoadUsesConfigEnvironmentVariable(t *testing.T) {
	path := writeTestConfig(t, "server:\n  listen_address: \"127.0.0.1:9000\"\n")
	t.Setenv("HEARTHOS_CONFIG", path)
	t.Setenv("HEARTHOS_LISTEN_ADDR", "127.0.0.1:9001")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if cfg.Server.ListenAddr != "127.0.0.1:9001" {
		t.Fatalf("listen address = %q", cfg.Server.ListenAddr)
	}
}

func TestLoadRejectsMissingExplicitFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.yaml")
	_, err := load(path, true, emptyEnvironment)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error = %v, want os.ErrNotExist", err)
	}
}

func TestLoadRejectsInvalidConfiguration(t *testing.T) {
	tests := []struct {
		name     string
		contents string
		want     string
	}{
		{name: "malformed YAML", contents: "server: [", want: "parse config"},
		{name: "unknown field", contents: "unknown: true\n", want: "field unknown not found"},
		{name: "multiple documents", contents: "log:\n  level: info\n---\nlog:\n  level: debug\n", want: "multiple YAML documents"},
		{name: "invalid address", contents: "server:\n  listen_address: invalid\n", want: "server.listen_address"},
		{name: "non-numeric port", contents: "server:\n  listen_address: \"127.0.0.1:http\"\n", want: "port must be between"},
		{name: "port out of range", contents: "server:\n  listen_address: \"127.0.0.1:70000\"\n", want: "port must be between"},
		{name: "empty data directory", contents: "data_dir: \" \"\n", want: "data_dir must not be empty"},
		{name: "negative timeout", contents: "server:\n  shutdown_timeout: \"-1s\"\n", want: "server.shutdown_timeout must be greater than zero"},
		{name: "invalid log level", contents: "log:\n  level: verbose\n", want: "invalid log.level"},
		{name: "invalid log format", contents: "log:\n  format: xml\n", want: "log.format"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := writeTestConfig(t, test.contents)
			_, err := load(path, true, emptyEnvironment)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want text %q", err, test.want)
			}
		})
	}
}

func TestLoadRejectsInvalidEnvironmentDuration(t *testing.T) {
	environment := map[string]string{"HEARTHOS_WRITE_TIMEOUT": "forever"}
	_, err := load(filepath.Join(t.TempDir(), "missing.yaml"), false, mapEnvironment(environment))
	if err == nil || !strings.Contains(err.Error(), "HEARTHOS_WRITE_TIMEOUT") {
		t.Fatalf("error = %v", err)
	}
}

func writeTestConfig(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func emptyEnvironment(string) (string, bool) {
	return "", false
}

func mapEnvironment(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}
