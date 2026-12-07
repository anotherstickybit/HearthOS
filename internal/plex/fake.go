package plex

import (
	"context"
	"sync"
)

type FakeClient struct {
	mu        sync.Mutex
	Items     []Library
	Scans     []string
	Err       error
	ScanError error
}

func (client *FakeClient) Libraries(context.Context) ([]Library, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	return append([]Library{}, client.Items...), client.Err
}

func (client *FakeClient) Scan(_ context.Context, libraryKey string) error {
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.ScanError != nil {
		return client.ScanError
	}
	client.Scans = append(client.Scans, libraryKey)
	return client.Err
}
