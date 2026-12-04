package metrics

import (
	"context"
	"sync"
)

type FakeProvider struct {
	mu        sync.Mutex
	snapshots []Snapshot
	calls     int
	err       error
}

func NewFakeProvider(snapshots ...Snapshot) *FakeProvider {
	return &FakeProvider{snapshots: append([]Snapshot(nil), snapshots...)}
}

func (provider *FakeProvider) Collect(context.Context) (Snapshot, error) {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	provider.calls++
	if provider.err != nil {
		return Snapshot{}, provider.err
	}
	if len(provider.snapshots) == 0 {
		return Snapshot{}, nil
	}
	index := min(provider.calls-1, len(provider.snapshots)-1)
	return cloneSnapshot(provider.snapshots[index]), nil
}

func (provider *FakeProvider) SetError(err error) {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	provider.err = err
}

func (provider *FakeProvider) Calls() int {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	return provider.calls
}
