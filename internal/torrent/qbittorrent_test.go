package torrent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"hearthos/internal/domain"
)

func TestQBittorrentAuthenticatesAndRetriesRequests(t *testing.T) {
	var mu sync.Mutex
	calls := make(map[string]int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls[r.URL.Path]++
		mu.Unlock()
		if r.URL.Path == "/api/v2/auth/login" {
			_ = r.ParseForm()
			if r.FormValue("username") != "owner" || r.FormValue("password") != "secret" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "session", Path: "/"})
			_, _ = io.WriteString(w, "Ok.")
			return
		}
		if cookie, err := r.Cookie("SID"); err != nil || cookie.Value != "session" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api/v2/torrents/info":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"hash": strings.Repeat("a", 40), "name": "Movie", "progress": 1, "content_path": "/downloads/Movie.mkv", "added_on": 100, "completion_on": 200, "dlspeed": 10, "upspeed": 20}})
		case "/api/v2/transfer/info":
			_, _ = io.WriteString(w, `{"dl_info_speed":100,"up_info_speed":50,"dl_rate_limit":1000,"up_rate_limit":2000}`)
		case "/api/v2/torrents/add":
			_ = r.ParseMultipartForm(1 << 20)
			if r.FormValue("urls") == "" && r.FormValue("category") != "movies" {
				t.Errorf("missing add form: %+v", r.Form)
			}
		default:
			_ = r.ParseForm()
		}
	}))
	defer server.Close()
	client, err := NewQBittorrent(Config{URL: server.URL, Username: "owner", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	items, err := client.List(context.Background())
	if err != nil || len(items) != 1 || !items[0].Complete() || items[0].CompletedAt.Unix() != 200 {
		t.Fatalf("List() = %+v, %v", items, err)
	}
	magnet := "magnet:?xt=urn:btih:" + strings.Repeat("b", 40)
	if err := client.AddMagnet(context.Background(), magnet, AddOptions{Category: "movies"}); err != nil {
		t.Fatalf("AddMagnet replay after login: %v", err)
	}
	if err := client.AddFile(context.Background(), "movie.torrent", strings.NewReader("torrent bytes"), AddOptions{Category: "movies"}); err != nil {
		t.Fatalf("AddFile replay after login: %v", err)
	}
	if err := client.Remove(context.Background(), strings.Repeat("a", 40), true); err != nil {
		t.Fatal(err)
	}
	if err := client.Pause(context.Background(), strings.Repeat("a", 40)); err != nil {
		t.Fatal(err)
	}
	if err := client.Resume(context.Background(), strings.Repeat("a", 40)); err != nil {
		t.Fatal(err)
	}
	info, err := client.TransferInfo(context.Background())
	if err != nil || info.DownloadSpeed != 100 || info.UploadRateLimit != 2000 {
		t.Fatalf("TransferInfo() = %+v, %v", info, err)
	}
	if err := client.SetSpeedLimits(context.Background(), 1000, 2000); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v2/torrents/add", "/api/v2/torrents/delete", "/api/v2/torrents/stop", "/api/v2/torrents/start", "/api/v2/transfer/setDownloadLimit", "/api/v2/transfer/setUploadLimit"} {
		if calls[path] == 0 {
			t.Errorf("endpoint %s was not called", path)
		}
	}
}

func TestQBittorrentSetWebUIPassword(t *testing.T) {
	var mu sync.Mutex
	password := "temporary"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			_ = r.ParseForm()
			mu.Lock()
			valid := r.FormValue("username") == "admin" && r.FormValue("password") == password
			mu.Unlock()
			if !valid {
				_, _ = io.WriteString(w, "Fails.")
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "session", Path: "/"})
			_, _ = io.WriteString(w, "Ok.")
			return
		}
		cookie, err := r.Cookie("SID")
		if err != nil || cookie.Value != "session" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api/v2/app/setPreferences":
			_ = r.ParseForm()
			var preferences map[string]string
			if err := json.Unmarshal([]byte(r.FormValue("json")), &preferences); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			password = preferences["web_ui_password"]
			mu.Unlock()
		case "/api/v2/torrents/info":
			_, _ = io.WriteString(w, "[]")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client, err := NewQBittorrent(Config{URL: server.URL, Username: "admin", Password: "temporary"})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SetWebUIPassword(context.Background(), "new password"); err != nil {
		t.Fatal(err)
	}
	updated, err := NewQBittorrent(Config{URL: server.URL, Username: "admin", Password: "new password"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := updated.List(context.Background()); err != nil {
		t.Fatalf("queue with updated password: %v", err)
	}
	previous, err := NewQBittorrent(Config{URL: server.URL, Username: "admin", Password: "temporary"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := previous.List(context.Background()); !errors.Is(err, ErrAuthentication) {
		t.Fatalf("queue with previous password error = %v", err)
	}
}

func TestQBittorrentTypedAuthenticationErrorDoesNotLeakPassword(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			_, _ = io.WriteString(w, "Fails.")
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	client, err := NewQBittorrent(Config{URL: server.URL, Username: "owner", Password: "very-secret"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.List(context.Background())
	if !errors.Is(err, ErrAuthentication) || !errors.Is(err, domain.ErrForbidden) || strings.Contains(fmt.Sprint(err), "very-secret") {
		t.Fatalf("authentication error = %v", err)
	}
}

func TestQBittorrentRejectsInvalidConfiguration(t *testing.T) {
	if _, err := NewQBittorrent(Config{URL: "file:///tmp/qbit"}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("error = %v", err)
	}
}

func TestAddMagnetForm(t *testing.T) {
	form := url.Values{}
	applyAddOptions(form, AddOptions{Category: "series", SavePath: "/downloads"})
	if form.Get("category") != "series" || form.Get("savepath") != "/downloads" {
		t.Fatalf("form = %v", form)
	}
}
