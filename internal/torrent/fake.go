package torrent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"
)

type FakeClient struct {
	mu         sync.Mutex
	Torrents   map[string]Torrent
	Info       TransferInfo
	Err        error
	Added      []string
	Removed    []string
	DeleteData map[string]bool
}

func NewFakeClient() *FakeClient {
	return &FakeClient{Torrents: make(map[string]Torrent), DeleteData: make(map[string]bool)}
}

func (client *FakeClient) List(context.Context) ([]Torrent, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.Err != nil {
		return nil, client.Err
	}
	items := make([]Torrent, 0, len(client.Torrents))
	for _, item := range client.Torrents {
		items = append(items, item)
	}
	return items, nil
}

func (client *FakeClient) AddMagnet(_ context.Context, magnet string, options AddOptions) error {
	parsed, err := url.Parse(magnet)
	if err != nil {
		return err
	}
	hash := strings.TrimPrefix(parsed.Query().Get("xt"), "urn:btih:")
	client.mu.Lock()
	defer client.mu.Unlock()
	client.Added = append(client.Added, magnet)
	client.Torrents[hash] = Torrent{Hash: hash, Name: hash, State: "downloading", Category: options.Category, SavePath: options.SavePath, AddedAt: time.Now().UTC()}
	return client.Err
}

func (client *FakeClient) AddFile(_ context.Context, name string, contents io.Reader, options AddOptions) error {
	digest := sha256.New()
	if _, err := io.Copy(digest, contents); err != nil {
		return err
	}
	hash := hex.EncodeToString(digest.Sum(nil))[:40]
	client.mu.Lock()
	defer client.mu.Unlock()
	client.Added = append(client.Added, name)
	client.Torrents[hash] = Torrent{Hash: hash, Name: name, State: "downloading", Category: options.Category, SavePath: options.SavePath, AddedAt: time.Now().UTC()}
	return client.Err
}

func (client *FakeClient) Remove(_ context.Context, hash string, deleteData bool) error {
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.Err != nil {
		return client.Err
	}
	client.Removed = append(client.Removed, hash)
	client.DeleteData[hash] = deleteData
	delete(client.Torrents, hash)
	return nil
}

func (client *FakeClient) Pause(_ context.Context, hash string) error {
	return client.setState(hash, "pausedDL")
}

func (client *FakeClient) Resume(_ context.Context, hash string) error {
	return client.setState(hash, "downloading")
}

func (client *FakeClient) setState(hash, state string) error {
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.Err != nil {
		return client.Err
	}
	item, ok := client.Torrents[hash]
	if !ok {
		return fmt.Errorf("torrent not found")
	}
	item.State = state
	client.Torrents[hash] = item
	return nil
}

func (client *FakeClient) TransferInfo(context.Context) (TransferInfo, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.Info, client.Err
}

func (client *FakeClient) SetSpeedLimits(_ context.Context, download, upload int64) error {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.Info.DownloadRateLimit = download
	client.Info.UploadRateLimit = upload
	return client.Err
}

func (client *FakeClient) Put(item Torrent) {
	client.mu.Lock()
	client.Torrents[item.Hash] = item
	client.mu.Unlock()
}
