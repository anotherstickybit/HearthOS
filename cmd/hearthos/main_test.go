package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearthos/internal/config"
)

func TestRunStopsAfterContextCancellation(t *testing.T) {
	listenConfig := net.ListenConfig{}
	listener, err := listenConfig.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve localhost port: %v", err)
	}
	listenAddr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("release localhost port: %v", err)
	}

	dataDir := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	contents := "server:\n  listen_address: \"" + listenAddr + "\"\ndata_dir: \"" + dataDir + "\"\nlog:\n  level: \"error\"\n"
	if err := os.WriteFile(configPath, []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("HEARTHOS_CONFIG", configPath)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() {
		done <- run(ctx)
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned an error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not stop after context cancellation")
	}
}

func TestRunRejectsInvalidConfiguration(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(configPath, []byte("server:\n  listen_address: \"127.0.0.1:0\"\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("HEARTHOS_CONFIG", configPath)
	err := run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "load configuration") || !strings.Contains(err.Error(), "port must be between") {
		t.Fatalf("error = %v", err)
	}
}

func TestNewLoggerFormats(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			logger, err := newLogger(config.LogConfig{Level: "info", Format: format})
			if err != nil || logger == nil {
				t.Fatalf("newLogger() = %v, %v", logger, err)
			}
		})
	}
}
