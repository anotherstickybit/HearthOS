package files

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"hearthos/internal/domain"
)

func TestFileWorkflow(t *testing.T) {
	root := filepath.Join(t.TempDir(), "media")
	service, err := New([]string{root}, 1024)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	if err := service.Mkdir("", "", "movies"); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	written, err := service.Upload("", "movies", "sample.mkv", strings.NewReader("video contents"))
	if err != nil || written != int64(len("video contents")) {
		t.Fatalf("upload = %d, %v", written, err)
	}
	listing, err := service.List("", "movies")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(listing.Entries) != 1 || listing.Entries[0].Name != "sample.mkv" || listing.Entries[0].Size != int64(len("video contents")) {
		t.Fatalf("listing = %+v", listing.Entries)
	}
	if listing.Storage == nil || listing.Storage.TotalBytes == 0 {
		t.Fatal("storage usage is missing")
	}
	file, err := openAndRead(service, "movies/sample.mkv")
	if err != nil || file != "video contents" {
		t.Fatalf("download = %q, %v", file, err)
	}
	if err := service.Mkdir("", "", "library"); err != nil {
		t.Fatal(err)
	}
	if err := service.Move("", "movies/sample.mkv", "", "library/renamed.mkv"); err != nil {
		t.Fatalf("move: %v", err)
	}
	if _, err := service.List("", "movies/sample.mkv"); err == nil {
		t.Fatal("old file remained after move")
	}
	if err := service.Delete("", "library"); err != nil {
		t.Fatalf("delete directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "library")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted directory still exists: %v", err)
	}
}

func TestUploadLimitAndNoOverwrite(t *testing.T) {
	root := filepath.Join(t.TempDir(), "media")
	service, err := New([]string{root}, 8)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Upload("", "", "file.txt", strings.NewReader("12345678")); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Upload("", "", "file.txt", strings.NewReader("replacement")); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("overwrite error = %v", err)
	}
	contents, err := os.ReadFile(filepath.Join(root, "file.txt"))
	if err != nil || string(contents) != "12345678" {
		t.Fatalf("original file changed: %q, %v", contents, err)
	}
	if _, err := service.Upload("", "", "large.txt", strings.NewReader("123456789")); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("upload limit error = %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "file.txt" {
		t.Fatalf("temporary or oversized files remain: %+v", entries)
	}
}

func TestEveryOperationRejectsTraversal(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "media")
	outside := filepath.Join(parent, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	service, err := New([]string{root}, 1024)
	if err != nil {
		t.Fatal(err)
	}
	operations := map[string]func(string) error{
		"list":   func(path string) error { _, err := service.List("", path); return err },
		"mkdir":  func(path string) error { return service.Mkdir("", path, "created") },
		"move":   func(path string) error { return service.Move("", path, "", "renamed") },
		"delete": func(path string) error { return service.Delete("", path) },
		"upload": func(path string) error {
			_, err := service.Upload("", path, "uploaded.txt", strings.NewReader("data"))
			return err
		},
		"download": func(path string) error {
			file, err := service.Open("", path)
			if file != nil {
				_ = file.Close()
			}
			return err
		},
	}
	for _, attack := range []string{"../../outside", "/tmp/outside", "../outside/secret.txt"} {
		for name, operation := range operations {
			t.Run(name+"/"+attack, func(t *testing.T) {
				if err := operation(attack); err == nil {
					t.Fatalf("operation accepted path %q", attack)
				}
			})
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "created")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("mkdir escaped the root")
	}
	if _, err := os.Stat(filepath.Join(outside, "uploaded.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("upload escaped the root")
	}
	contents, err := os.ReadFile(filepath.Join(outside, "secret.txt"))
	if err != nil || string(contents) != "secret" {
		t.Fatalf("outside file changed: %q, %v", contents, err)
	}
}

func TestEveryOperationRejectsSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires additional privileges on Windows")
	}
	parent := t.TempDir()
	root := filepath.Join(parent, "media")
	outside := filepath.Join(parent, "outside")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "secret-link")); err != nil {
		t.Fatal(err)
	}
	service, err := New([]string{root}, 1024)
	if err != nil {
		t.Fatal(err)
	}
	operations := map[string]func(string) error{
		"list":   func(path string) error { _, err := service.List("", path); return err },
		"mkdir":  func(path string) error { return service.Mkdir("", path, "created") },
		"move":   func(path string) error { return service.Move("", path, "", "renamed") },
		"delete": func(path string) error { return service.Delete("", path) },
		"upload": func(path string) error {
			_, err := service.Upload("", path, "uploaded.txt", strings.NewReader("data"))
			return err
		},
		"download": func(path string) error {
			file, err := service.Open("", path)
			if file != nil {
				_ = file.Close()
			}
			return err
		},
	}
	for _, attack := range []string{"escape", "escape/secret.txt", "secret-link"} {
		for name, operation := range operations {
			t.Run(name+"/"+attack, func(t *testing.T) {
				if err := operation(attack); !errors.Is(err, domain.ErrForbidden) {
					t.Fatalf("error = %v, want forbidden", err)
				}
			})
		}
	}
	if contents, err := os.ReadFile(secret); err != nil || string(contents) != "secret" {
		t.Fatalf("outside file changed: %q, %v", contents, err)
	}
}

func TestMoveRejectsUnsafeDestinationAndCrossRoot(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "media")
	other := filepath.Join(parent, "other")
	service, err := New([]string{root, other}, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Upload("media", "", "source.txt", strings.NewReader("source")); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Upload("media", "", "existing.txt", strings.NewReader("existing")); err != nil {
		t.Fatal(err)
	}
	if err := service.Move("media", "source.txt", "media", "existing.txt"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("overwrite error = %v", err)
	}
	if err := service.Move("media", "source.txt", "media", "../escape.txt"); err == nil {
		t.Fatal("destination traversal accepted")
	}
	if err := service.Move("media", "source.txt", "other", "moved.txt"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("cross-root error = %v", err)
	}
	if err := service.Delete("media", ""); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("root deletion error = %v", err)
	}
}

func openAndRead(service *Service, path string) (string, error) {
	file, err := service.Open("", path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	contents, err := io.ReadAll(file)
	return string(contents), err
}
