package metrics

import (
	"context"
	"sync"
	"time"
)

const subscriberBuffer = 4

type Service struct {
	provider        Provider
	interval        time.Duration
	intervalChanges chan struct{}

	collectionMu sync.Mutex
	mu           sync.RWMutex
	latest       Snapshot
	hasSnapshot  bool
	subscribers  map[uint64]chan Snapshot
	nextID       uint64
}

func NewService(provider Provider, interval time.Duration) *Service {
	return &Service{
		provider:        provider,
		interval:        interval,
		intervalChanges: make(chan struct{}, 1),
		subscribers:     make(map[uint64]chan Snapshot),
	}
}

func (service *Service) Run(ctx context.Context) {
	defer service.closeSubscribers()
	_, _ = service.refresh(ctx)

	timer := time.NewTimer(service.refreshInterval())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-service.intervalChanges:
			resetTimer(timer, service.refreshInterval())
		case <-timer.C:
			_, _ = service.refresh(ctx)
			timer.Reset(service.refreshInterval())
		}
	}
}

func (service *Service) SetInterval(interval time.Duration) {
	if interval <= 0 {
		return
	}
	service.mu.Lock()
	service.interval = interval
	service.mu.Unlock()
	select {
	case service.intervalChanges <- struct{}{}:
	default:
	}
}

func (service *Service) refreshInterval() time.Duration {
	service.mu.RLock()
	defer service.mu.RUnlock()
	return service.interval
}

func resetTimer(timer *time.Timer, interval time.Duration) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(interval)
}

func (service *Service) Current(ctx context.Context) (Snapshot, error) {
	service.mu.RLock()
	if service.hasSnapshot {
		snapshot := cloneSnapshot(service.latest)
		service.mu.RUnlock()
		return snapshot, nil
	}
	service.mu.RUnlock()

	service.collectionMu.Lock()
	defer service.collectionMu.Unlock()

	service.mu.RLock()
	if service.hasSnapshot {
		snapshot := cloneSnapshot(service.latest)
		service.mu.RUnlock()
		return snapshot, nil
	}
	service.mu.RUnlock()

	return service.collect(ctx)
}

func (service *Service) refresh(ctx context.Context) (Snapshot, error) {
	service.collectionMu.Lock()
	defer service.collectionMu.Unlock()
	return service.collect(ctx)
}

func (service *Service) collect(ctx context.Context) (Snapshot, error) {
	snapshot, err := service.provider.Collect(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	snapshot = normalizeSnapshot(snapshot)
	service.publish(snapshot)
	return cloneSnapshot(snapshot), nil
}

func (service *Service) Subscribe() (<-chan Snapshot, func()) {
	service.mu.Lock()
	defer service.mu.Unlock()
	service.nextID++
	id := service.nextID
	channel := make(chan Snapshot, subscriberBuffer)
	service.subscribers[id] = channel

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			service.mu.Lock()
			defer service.mu.Unlock()
			if subscriber, ok := service.subscribers[id]; ok {
				delete(service.subscribers, id)
				close(subscriber)
			}
		})
	}
	return channel, cancel
}

func (service *Service) publish(snapshot Snapshot) {
	service.mu.Lock()
	defer service.mu.Unlock()
	service.latest = cloneSnapshot(snapshot)
	service.hasSnapshot = true
	for _, subscriber := range service.subscribers {
		select {
		case subscriber <- cloneSnapshot(snapshot):
		default:
			select {
			case <-subscriber:
			default:
			}
			select {
			case subscriber <- cloneSnapshot(snapshot):
			default:
			}
		}
	}
}

func (service *Service) closeSubscribers() {
	service.mu.Lock()
	defer service.mu.Unlock()
	for id, subscriber := range service.subscribers {
		delete(service.subscribers, id)
		close(subscriber)
	}
}

func normalizeSnapshot(snapshot Snapshot) Snapshot {
	if snapshot.Disks == nil {
		snapshot.Disks = []DiskStat{}
	}
	if snapshot.Temperatures == nil {
		snapshot.Temperatures = []TemperatureStat{}
	}
	if snapshot.Degradations == nil {
		snapshot.Degradations = []Degradation{}
	}
	snapshot.Degraded = len(snapshot.Degradations) > 0
	return cloneSnapshot(snapshot)
}

func cloneSnapshot(snapshot Snapshot) Snapshot {
	snapshot.Disks = append([]DiskStat{}, snapshot.Disks...)
	snapshot.Temperatures = append([]TemperatureStat{}, snapshot.Temperatures...)
	snapshot.Degradations = append([]Degradation{}, snapshot.Degradations...)
	return snapshot
}
