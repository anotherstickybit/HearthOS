package config

import (
	"fmt"
	"net"
	"os"
	"strings"
)

const (
	defaultListenAddr = "127.0.0.1:8080"
	defaultDataDir    = "./data"
)

type Config struct {
	ListenAddr string
	DataDir    string
}

func Load() (Config, error) {
	cfg := Config{
		ListenAddr: defaultListenAddr,
		DataDir:    defaultDataDir,
	}

	if value, ok := os.LookupEnv("HEARTHOS_LISTEN_ADDR"); ok {
		cfg.ListenAddr = value
	}
	if value, ok := os.LookupEnv("HEARTHOS_DATA_DIR"); ok {
		cfg.DataDir = value
	}

	if _, _, err := net.SplitHostPort(cfg.ListenAddr); err != nil {
		return Config{}, fmt.Errorf("invalid listen address %q: %w", cfg.ListenAddr, err)
	}
	if strings.TrimSpace(cfg.DataDir) == "" {
		return Config{}, fmt.Errorf("data directory must not be empty")
	}

	return cfg, nil
}
