package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"

	"hearthos/internal/domain"

	"golang.org/x/crypto/bcrypt"
)

const (
	MinPasswordLength = 3
	MaxPasswordLength = 72
)

var ErrInvalidCredentials = errors.New("invalid credentials")

type Session struct {
	ID            string
	CSRFToken     string
	Authenticated bool
	ExpiresAt     time.Time
}

type storedCredentials struct {
	PasswordHash string `json:"password_hash"`
}

type loginAttempts struct {
	Failures     int
	WindowStart  time.Time
	BlockedUntil time.Time
}

type Service struct {
	path          string
	sessionTTL    time.Duration
	secureCookies bool
	now           func() time.Time
	mu            sync.Mutex
	passwordHash  string
	sessions      map[string]Session
	loginAttempts map[string]loginAttempts
}

func New(dataDir string, sessionTTL time.Duration, secureCookies bool) (*Service, error) {
	if sessionTTL <= 0 {
		return nil, fmt.Errorf("session TTL must be greater than zero")
	}
	service := &Service{
		path:          filepath.Join(dataDir, "auth.json"),
		sessionTTL:    sessionTTL,
		secureCookies: secureCookies,
		now:           time.Now,
		sessions:      make(map[string]Session),
		loginAttempts: make(map[string]loginAttempts),
	}
	contents, err := os.ReadFile(service.path)
	if errors.Is(err, os.ErrNotExist) {
		return service, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read authentication state: %w", err)
	}
	var credentials storedCredentials
	if err := json.Unmarshal(contents, &credentials); err != nil {
		return nil, fmt.Errorf("decode authentication state: %w", err)
	}
	if _, err := bcrypt.Cost([]byte(credentials.PasswordHash)); err != nil {
		return nil, fmt.Errorf("decode authentication state: invalid password hash")
	}
	service.passwordHash = credentials.PasswordHash
	return service, nil
}

func (service *Service) Configured() bool {
	service.mu.Lock()
	defer service.mu.Unlock()
	return service.passwordHash != ""
}

func (service *Service) SecureCookies() bool {
	return service.secureCookies
}

func (service *Service) SessionTTL() time.Duration {
	return service.sessionTTL
}

func (service *Service) Begin() (Session, error) {
	service.mu.Lock()
	defer service.mu.Unlock()
	return service.newSessionLocked(false)
}

func (service *Service) Session(id string) (Session, bool) {
	service.mu.Lock()
	defer service.mu.Unlock()
	session, ok := service.sessions[id]
	if !ok {
		return Session{}, false
	}
	if !session.ExpiresAt.After(service.now()) {
		delete(service.sessions, id)
		return Session{}, false
	}
	return session, true
}

func (service *Service) Setup(password string) error {
	if err := ValidatePassword(password); err != nil {
		return err
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.passwordHash != "" {
		return fmt.Errorf("setup already completed: %w", domain.ErrConflict)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if err := service.saveCredentialsLocked(string(hash)); err != nil {
		return err
	}
	service.passwordHash = string(hash)
	return nil
}

func (service *Service) Login(id, password string) (Session, error) {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.passwordHash == "" {
		return Session{}, fmt.Errorf("setup is incomplete: %w", domain.ErrConflict)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(service.passwordHash), []byte(password)); err != nil {
		return Session{}, ErrInvalidCredentials
	}
	delete(service.sessions, id)
	return service.newSessionLocked(true)
}

func (service *Service) Logout(id string) {
	service.mu.Lock()
	defer service.mu.Unlock()
	delete(service.sessions, id)
}

func (service *Service) ChangePassword(sessionID, currentPassword, newPassword string) error {
	if err := ValidatePassword(newPassword); err != nil {
		return err
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	if err := bcrypt.CompareHashAndPassword([]byte(service.passwordHash), []byte(currentPassword)); err != nil {
		return ErrInvalidCredentials
	}
	if subtle.ConstantTimeCompare([]byte(currentPassword), []byte(newPassword)) == 1 {
		return fmt.Errorf("new password matches current password: %w", domain.ErrValidation)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if err := service.saveCredentialsLocked(string(hash)); err != nil {
		return err
	}
	service.passwordHash = string(hash)
	for id := range service.sessions {
		if id != sessionID {
			delete(service.sessions, id)
		}
	}
	return nil
}

func (service *Service) ValidateCSRF(sessionID, token string) bool {
	session, ok := service.Session(sessionID)
	if !ok || token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(session.CSRFToken), []byte(token)) == 1
}

func (service *Service) LoginAllowed(key string) bool {
	service.mu.Lock()
	defer service.mu.Unlock()
	attempts, ok := service.loginAttempts[key]
	if !ok {
		return true
	}
	now := service.now()
	if now.Sub(attempts.WindowStart) >= 15*time.Minute {
		delete(service.loginAttempts, key)
		return true
	}
	return !now.Before(attempts.BlockedUntil)
}

func (service *Service) RecordLoginFailure(key string) {
	service.mu.Lock()
	defer service.mu.Unlock()
	now := service.now()
	attempts := service.loginAttempts[key]
	if now.Sub(attempts.WindowStart) >= 15*time.Minute {
		attempts = loginAttempts{WindowStart: now}
	}
	if attempts.WindowStart.IsZero() {
		attempts.WindowStart = now
	}
	attempts.Failures++
	if attempts.Failures >= 5 {
		attempts.BlockedUntil = now.Add(time.Minute)
	}
	service.loginAttempts[key] = attempts
}

func (service *Service) RecordLoginSuccess(key string) {
	service.mu.Lock()
	defer service.mu.Unlock()
	delete(service.loginAttempts, key)
}

func ValidatePassword(password string) error {
	if utf8.RuneCountInString(password) < MinPasswordLength {
		return fmt.Errorf("password must contain at least %d characters: %w", MinPasswordLength, domain.ErrValidation)
	}
	if len(password) > MaxPasswordLength {
		return fmt.Errorf("password must contain at most %d bytes: %w", MaxPasswordLength, domain.ErrValidation)
	}
	return nil
}

func (service *Service) newSessionLocked(authenticated bool) (Session, error) {
	now := service.now()
	for id, session := range service.sessions {
		if !session.ExpiresAt.After(now) {
			delete(service.sessions, id)
		}
	}
	id, err := randomToken()
	if err != nil {
		return Session{}, err
	}
	csrfToken, err := randomToken()
	if err != nil {
		return Session{}, err
	}
	session := Session{
		ID:            id,
		CSRFToken:     csrfToken,
		Authenticated: authenticated,
		ExpiresAt:     service.now().Add(service.sessionTTL),
	}
	service.sessions[id] = session
	return session, nil
}

func (service *Service) saveCredentialsLocked(hash string) error {
	contents, err := json.Marshal(storedCredentials{PasswordHash: hash})
	if err != nil {
		return fmt.Errorf("encode authentication state: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(service.path), 0o700); err != nil {
		return fmt.Errorf("create authentication directory: %w", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(service.path), ".auth-*.tmp")
	if err != nil {
		return fmt.Errorf("create authentication state: %w", err)
	}
	temporaryPath := temporary.Name()
	defer func() { _ = os.Remove(temporaryPath) }()
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("secure authentication state: %w", err)
	}
	if _, err := temporary.Write(contents); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write authentication state: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync authentication state: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close authentication state: %w", err)
	}
	if err := os.Rename(temporaryPath, service.path); err != nil {
		return fmt.Errorf("commit authentication state: %w", err)
	}
	return nil
}

func randomToken() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", fmt.Errorf("generate secure token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}
