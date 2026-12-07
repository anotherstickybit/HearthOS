package plex

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hearthos/internal/domain"
)

func TestLibrariesAndScanUseRedactedTokenHeader(t *testing.T) {
	var requestedURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedURL = r.URL.String()
		if r.Header.Get("X-Plex-Token") != "secret-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/library/sections" {
			_, _ = w.Write([]byte(`{"MediaContainer":{"Directory":[{"key":"1","title":"Movies","type":"movie","Location":[{"path":"/media/movies"}]}]}}`))
			return
		}
		if r.URL.Path != "/library/sections/1/refresh" {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client, err := New(Config{URL: server.URL, Token: "secret-token"})
	if err != nil {
		t.Fatal(err)
	}
	libraries, err := client.Libraries(context.Background())
	if err != nil || len(libraries) != 1 || libraries[0].Locations[0] != "/media/movies" {
		t.Fatalf("Libraries() = %+v, %v", libraries, err)
	}
	if err := client.Scan(context.Background(), "1"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(requestedURL, "secret-token") {
		t.Fatalf("token leaked into URL: %s", requestedURL)
	}
}

func TestPlexAuthenticationAndUnavailableErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	client, err := New(Config{URL: server.URL, Token: "bad"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Libraries(context.Background())
	server.Close()
	if !errors.Is(err, ErrAuthentication) || !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("error = %v", err)
	}
}

func TestLibraryForPath(t *testing.T) {
	libraries := []Library{{Key: "1", Locations: []string{"/media/movies"}}, {Key: "2", Locations: []string{"/media/series"}}}
	library, err := LibraryForPath(libraries, "/media/movies/action")
	if err != nil || library.Key != "1" {
		t.Fatalf("LibraryForPath() = %+v, %v", library, err)
	}
	if _, err := LibraryForPath(libraries, "/other"); err == nil {
		t.Fatal("expected missing library error")
	}
}
