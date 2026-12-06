package metrics

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFakeProviderIsDeterministic(t *testing.T) {
	provider := NewFakeProvider(
		Snapshot{CPU: CPUStat{UsagePercent: 10}},
		Snapshot{CPU: CPUStat{UsagePercent: 20}},
	)
	for index, want := range []float64{10, 20, 20} {
		snapshot, err := provider.Collect(context.Background())
		if err != nil {
			t.Fatalf("collect %d: %v", index, err)
		}
		if snapshot.CPU.UsagePercent != want {
			t.Errorf("collect %d CPU = %f, want %f", index, snapshot.CPU.UsagePercent, want)
		}
	}
	provider.SetError(errors.New("unavailable"))
	if _, err := provider.Collect(context.Background()); err == nil {
		t.Fatal("expected injected provider error")
	}
}

func TestServiceCachesSnapshot(t *testing.T) {
	provider := NewFakeProvider(Snapshot{CPU: CPUStat{Available: true, UsagePercent: 25}})
	service := NewService(provider, time.Second)
	for range 2 {
		if _, err := service.Current(context.Background()); err != nil {
			t.Fatalf("current: %v", err)
		}
	}
	if provider.Calls() != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.Calls())
	}
}

func TestServiceDoesNotOverlapInitialCollections(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	provider := ProviderFunc(func(context.Context) (Snapshot, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return Snapshot{CPU: CPUStat{Available: true}}, nil
	})
	service := NewService(provider, time.Second)

	var wait sync.WaitGroup
	wait.Add(2)
	errorsChannel := make(chan error, 2)
	for range 2 {
		go func() {
			defer wait.Done()
			_, err := service.Current(context.Background())
			errorsChannel <- err
		}()
	}
	<-started
	select {
	case err := <-errorsChannel:
		t.Fatalf("a caller finished before collection was released: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	waitDone := make(chan struct{})
	go func() {
		wait.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-time.After(time.Second):
		t.Fatal("concurrent callers did not finish")
	}
	close(errorsChannel)
	for err := range errorsChannel {
		if err != nil {
			t.Fatalf("current: %v", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("provider calls = %d, want 1", calls.Load())
	}
}

func TestServiceBoundsSlowSubscriberAndKeepsLatestSnapshot(t *testing.T) {
	service := NewService(NewFakeProvider(Snapshot{}), time.Second)
	updates, cancel := service.Subscribe()
	defer cancel()
	for index := 1; index <= subscriberBuffer+3; index++ {
		service.publish(Snapshot{CPU: CPUStat{UsagePercent: float64(index)}})
	}
	if len(updates) != subscriberBuffer {
		t.Fatalf("buffered updates = %d, want %d", len(updates), subscriberBuffer)
	}
	var last Snapshot
	for range subscriberBuffer {
		last = <-updates
	}
	if last.CPU.UsagePercent != subscriberBuffer+3 {
		t.Fatalf("latest CPU = %f, want %d", last.CPU.UsagePercent, subscriberBuffer+3)
	}
}

func TestServiceSetIntervalUpdatesRunningCollector(t *testing.T) {
	provider := NewFakeProvider(Snapshot{CPU: CPUStat{Available: true, UsagePercent: 1}}, Snapshot{CPU: CPUStat{Available: true, UsagePercent: 2}})
	service := NewService(provider, time.Hour)
	updates, cancelSubscription := service.Subscribe()
	defer cancelSubscription()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		service.Run(ctx)
		close(done)
	}()
	select {
	case <-updates:
	case <-time.After(time.Second):
		t.Fatal("initial update was not published")
	}
	service.SetInterval(5 * time.Millisecond)
	select {
	case snapshot := <-updates:
		if snapshot.CPU.UsagePercent != 2 {
			t.Fatalf("updated CPU = %f, want 2", snapshot.CPU.UsagePercent)
		}
	case <-time.After(time.Second):
		t.Fatal("new refresh interval was not applied")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("service did not stop")
	}
}

func TestServiceRunRefreshesAndClosesSubscribersOnCancellation(t *testing.T) {
	provider := NewFakeProvider(Snapshot{CPU: CPUStat{UsagePercent: 1}}, Snapshot{CPU: CPUStat{UsagePercent: 2}})
	service := NewService(provider, 5*time.Millisecond)
	updates, cancelSubscription := service.Subscribe()
	defer cancelSubscription()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		service.Run(ctx)
		close(done)
	}()

	select {
	case snapshot := <-updates:
		if snapshot.CPU.UsagePercent != 1 {
			t.Fatalf("initial CPU = %f", snapshot.CPU.UsagePercent)
		}
	case <-time.After(time.Second):
		t.Fatal("initial update was not published")
	}
	select {
	case snapshot := <-updates:
		if snapshot.CPU.UsagePercent != 2 {
			t.Fatalf("refreshed CPU = %f, want 2", snapshot.CPU.UsagePercent)
		}
	case <-time.After(time.Second):
		t.Fatal("scheduled update was not published")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("service did not stop")
	}
	for range updates {
	}
}
