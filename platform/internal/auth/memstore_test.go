package auth

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// memStore is an in-memory Store for tests.
type memStore struct {
	mu       sync.Mutex
	nextID   int
	users    map[string]*memUser // by id
	sessions map[string]memSession
	resets   map[string]*memReset
}

type memUser struct {
	user User
	hash string
}

type memSession struct {
	userID  string
	expires time.Time
}

type memReset struct {
	userID  string
	expires time.Time
	used    bool
}

func newMemStore() *memStore {
	return &memStore{
		users:    map[string]*memUser{},
		sessions: map[string]memSession{},
		resets:   map[string]*memReset{},
	}
}

func (m *memStore) CreateUser(_ context.Context, email, hash string, name *string) (User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.users {
		if strings.EqualFold(u.user.Email, email) {
			return User{}, ErrEmailTaken
		}
	}
	m.nextID++
	u := User{ID: fmt.Sprintf("user-%d", m.nextID), Email: email, Name: name, CreatedAt: time.Now()}
	m.users[u.ID] = &memUser{user: u, hash: hash}
	return u, nil
}

func (m *memStore) GetUserByEmail(_ context.Context, email string) (User, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.users {
		if strings.EqualFold(u.user.Email, email) {
			return u.user, u.hash, nil
		}
	}
	return User{}, "", ErrNotFound
}

func (m *memStore) CreateSession(_ context.Context, hash []byte, userID string, expires time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[string(hash)] = memSession{userID: userID, expires: expires}
	return nil
}

func (m *memStore) GetSessionUser(_ context.Context, hash []byte, now time.Time) (User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[string(hash)]
	if !ok || !s.expires.After(now) {
		return User{}, ErrNotFound
	}
	return m.users[s.userID].user, nil
}

func (m *memStore) DeleteSession(_ context.Context, hash []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, string(hash))
	return nil
}

func (m *memStore) CreatePasswordReset(_ context.Context, hash []byte, userID string, expires time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resets[string(hash)] = &memReset{userID: userID, expires: expires}
	return nil
}

func (m *memStore) ResetPassword(_ context.Context, hash []byte, newHash string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.resets[string(hash)]
	if !ok || r.used || !r.expires.After(now) {
		return ErrInvalidToken
	}
	m.users[r.userID].hash = newHash
	for _, other := range m.resets {
		if other.userID == r.userID {
			other.used = true
		}
	}
	for k, s := range m.sessions {
		if s.userID == r.userID {
			delete(m.sessions, k)
		}
	}
	return nil
}

// captureMailer records reset links instead of sending them.
type captureMailer struct {
	mu    sync.Mutex
	links map[string]string // email -> last link
}

func newCaptureMailer() *captureMailer { return &captureMailer{links: map[string]string{}} }

func (c *captureMailer) SendPasswordReset(_ context.Context, to, link string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.links[to] = link
	return nil
}

func (c *captureMailer) tokenFor(email string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	link, ok := c.links[email]
	if !ok {
		return ""
	}
	_, token, _ := strings.Cut(link, "?token=")
	return token
}
