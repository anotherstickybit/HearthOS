package plex

import (
	"context"
	"errors"
	"fmt"
)

var ErrAuthentication = errors.New("plex authentication failed")

type Library struct {
	Key       string   `json:"key"`
	Title     string   `json:"title"`
	Type      string   `json:"type"`
	Locations []string `json:"locations"`
}

type Client interface {
	Libraries(ctx context.Context) ([]Library, error)
	Scan(ctx context.Context, libraryKey string) error
}

func LibraryForPath(libraries []Library, root string) (Library, error) {
	for _, library := range libraries {
		for _, location := range library.Locations {
			if sameOrWithin(location, root) || sameOrWithin(root, location) {
				return library, nil
			}
		}
	}
	return Library{}, fmt.Errorf("no Plex library contains media root %q", root)
}
