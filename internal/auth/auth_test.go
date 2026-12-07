package auth

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"hearthos/internal/domain"
)

const testPassword = "correct horse battery"

func TestPasswordMinimumLength(t *testing.T) {
	tests := []struct {
		name     string
		password string
		valid    bool
	}{
		{name: "two ASCII characters", password: "ab", valid: false},
		{name: "three ASCII characters", password: "abc", valid: true},
		{name: "two Unicode characters", password: "ёж", valid: false},
		{name: "three Unicode characters", password: "ёжк", valid: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidatePassword(test.password)
			if (err == nil) != test.valid {
				t.Fatalf("ValidatePassword(%q) error = %v, valid = %v", test.password, err, test.valid)
			}
		})
	}
}

func TestSetupPersistsOnlyBcryptHash(t *testing.T) {
	dataDir := t.TempDir()
	service, err := New(dataDir, time.Hour, false)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	if service.Configured() {
		t.Fatal("fresh service unexpectedly has a default password")
	}
	if err := service.Setup("no"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("short password error = %v", err)
	}
	if err := service.Setup(testPassword); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := service.Setup(testPassword); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("repeat setup error = %v", err)
	}
	contents, err := os.ReadFile(filepath.Join(dataDir, "auth.json"))
	if err != nil {
		t.Fatalf("read credentials: %v", err)
	}
	if string(contents) == testPassword || len(contents) == 0 {
		t.Fatalf("unexpected credentials contents: %s", contents)
	}
	var stored storedCredentials
	if err := json.Unmarshal(contents, &stored); err != nil {
		t.Fatalf("decode credentials: %v", err)
	}
	if bcrypt.CompareHashAndPassword([]byte(stored.PasswordHash), []byte(testPassword)) != nil {
		t.Fatal("stored hash does not match password")
	}
	info, err := os.Stat(filepath.Join(dataDir, "auth.json"))
	if err != nil {
		t.Fatalf("stat credentials: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("credentials mode = %o", info.Mode().Perm())
	}

	restarted, err := New(dataDir, time.Hour, false)
	if err != nil {
		t.Fatalf("restart service: %v", err)
	}
	if !restarted.Configured() {
		t.Fatal("restarted service lost credentials")
	}
	if _, err := restarted.Login("", "wrong password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password error = %v", err)
	}
	if _, err := restarted.Login("", testPassword); err != nil {
		t.Fatalf("login after restart: %v", err)
	}
}

func TestSessionsExpireLogoutAndValidateCSRF(t *testing.T) {
	service, err := New(t.TempDir(), time.Hour, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Setup(testPassword); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	service.now = func() time.Time { return now }
	anonymous, err := service.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if anonymous.Authenticated || !service.ValidateCSRF(anonymous.ID, anonymous.CSRFToken) {
		t.Fatal("anonymous session or CSRF token is invalid")
	}
	session, err := service.Login(anonymous.ID, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if !session.Authenticated || session.ID == anonymous.ID || session.CSRFToken == anonymous.CSRFToken {
		t.Fatal("login did not rotate the session")
	}
	if _, ok := service.Session(anonymous.ID); ok {
		t.Fatal("old anonymous session survived login")
	}
	if service.ValidateCSRF(session.ID, "wrong") {
		t.Fatal("invalid CSRF token accepted")
	}
	now = now.Add(2 * time.Hour)
	if _, ok := service.Session(session.ID); ok {
		t.Fatal("expired session accepted")
	}

	now = now.Add(-time.Hour)
	session, err = service.Login("", testPassword)
	if err != nil {
		t.Fatal(err)
	}
	service.Logout(session.ID)
	if _, ok := service.Session(session.ID); ok {
		t.Fatal("logged out session accepted")
	}
}

func TestPasswordChangeRevokesOtherSessions(t *testing.T) {
	service, err := New(t.TempDir(), time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Setup(testPassword); err != nil {
		t.Fatal(err)
	}
	first, _ := service.Login("", testPassword)
	second, _ := service.Login("", testPassword)
	if err := service.ChangePassword(first.ID, "wrong", "another secure password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong current password error = %v", err)
	}
	if err := service.ChangePassword(first.ID, testPassword, "another secure password"); err != nil {
		t.Fatalf("change password: %v", err)
	}
	if _, ok := service.Session(first.ID); !ok {
		t.Fatal("current session was revoked")
	}
	if _, ok := service.Session(second.ID); ok {
		t.Fatal("other session survived password change")
	}
	if _, err := service.Login("", testPassword); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal("old password still works")
	}
	if _, err := service.Login("", "another secure password"); err != nil {
		t.Fatalf("new password does not work: %v", err)
	}
}

func TestLoginRateLimit(t *testing.T) {
	service, err := New(t.TempDir(), time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	service.now = func() time.Time { return now }
	for range 5 {
		if !service.LoginAllowed("127.0.0.1") {
			t.Fatal("login blocked before five failures")
		}
		service.RecordLoginFailure("127.0.0.1")
	}
	if service.LoginAllowed("127.0.0.1") {
		t.Fatal("login allowed after five failures")
	}
	if !service.LoginAllowed("127.0.0.2") {
		t.Fatal("rate limit leaked to another client")
	}
	now = now.Add(61 * time.Second)
	if !service.LoginAllowed("127.0.0.1") {
		t.Fatal("login remained blocked after timeout")
	}
	service.RecordLoginSuccess("127.0.0.1")
	if !service.LoginAllowed("127.0.0.1") {
		t.Fatal("successful login did not reset rate limit")
	}
}
