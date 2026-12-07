package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearthos/internal/domain"
)

func TestSettingsPersistAndRedactSecrets(t *testing.T) {
	dataDir := t.TempDir()
	root := filepath.Join(dataDir, "media")
	service, err := New(dataDir, Values{AllowedRoots: []string{root}, RefreshInterval: 2 * time.Second})
	if err != nil {
		t.Fatalf("new settings: %v", err)
	}
	if err := service.UpdateGeneral([]string{root}, 5*time.Second); err != nil {
		t.Fatalf("update general: %v", err)
	}
	if err := service.UpdateIntegrations(
		Integration{URL: "http://qbittorrent:8081", Username: "owner", Password: "torrent-secret"},
		Integration{URL: "http://plex:32400", Token: "plex-secret"},
	); err != nil {
		t.Fatalf("update integrations: %v", err)
	}
	mapping := MediaMapping{MoviesCategory: "films", MoviesRoot: filepath.Join(root, "movies"), SeriesCategory: "shows", SeriesRoot: filepath.Join(root, "series")}
	if err := service.UpdateMedia(mapping); err != nil {
		t.Fatalf("update media mappings: %v", err)
	}
	public := service.Public()
	if public.Media != mapping {
		t.Fatalf("public media mappings = %+v", public.Media)
	}
	if !public.QBittorrent.HasPassword || !public.Plex.HasToken {
		t.Fatalf("public settings lost secret state: %+v", public)
	}
	encoded, err := json.Marshal(public)
	if err != nil || strings.Contains(string(encoded), "torrent-secret") || strings.Contains(string(encoded), "plex-secret") {
		t.Fatalf("public settings leaked secrets: %s, %v", encoded, err)
	}
	if public.RefreshInterval != 5*time.Second || public.RefreshSeconds != 5 {
		t.Fatalf("refresh interval = %+v", public)
	}
	info, err := os.Stat(filepath.Join(dataDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("settings mode = %o", info.Mode().Perm())
	}

	restarted, err := New(dataDir, Values{AllowedRoots: []string{root}, RefreshInterval: time.Second})
	if err != nil {
		t.Fatalf("restart settings: %v", err)
	}
	values := restarted.Get()
	if values.QBittorrent.Password != "torrent-secret" || values.Plex.Token != "plex-secret" {
		t.Fatal("integration secrets did not survive restart")
	}
	if values.Media != mapping {
		t.Fatalf("media mappings did not survive restart: %+v", values.Media)
	}
	if err := restarted.UpdateIntegrations(
		Integration{URL: "http://qbittorrent:8081", Username: "owner"},
		Integration{URL: "http://plex:32400"},
	); err != nil {
		t.Fatal(err)
	}
	values = restarted.Get()
	if values.QBittorrent.Password != "torrent-secret" || values.Plex.Token != "plex-secret" {
		t.Fatal("blank secret fields did not preserve existing values")
	}
}

func TestInvalidSettingsDoNotReplaceCurrentValues(t *testing.T) {
	root := filepath.Join(t.TempDir(), "media")
	service, err := New(t.TempDir(), Values{AllowedRoots: []string{root}, RefreshInterval: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name     string
		roots    []string
		interval time.Duration
	}{
		{name: "relative root", roots: []string{"media"}, interval: time.Second},
		{name: "duplicate roots", roots: []string{root, root}, interval: time.Second},
		{name: "empty roots", interval: time.Second},
		{name: "short interval", roots: []string{root}, interval: 0},
		{name: "fractional interval", roots: []string{root}, interval: 1500 * time.Millisecond},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := service.UpdateGeneral(test.roots, test.interval); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("error = %v", err)
			}
		})
	}
	if err := service.UpdateIntegrations(Integration{URL: "file:///etc/passwd"}, Integration{}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("invalid integration URL error = %v", err)
	}
	values := service.Get()
	if len(values.AllowedRoots) != 1 || values.AllowedRoots[0] != root || values.RefreshInterval != 2*time.Second {
		t.Fatalf("invalid update changed settings: %+v", values)
	}
	if strings.Contains(values.QBittorrent.URL, "etc/passwd") {
		t.Fatal("invalid integration URL persisted")
	}
}
