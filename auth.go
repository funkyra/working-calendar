package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

const passwordIterations = 600_000

func randomToken() string { return rand.Text() }

func passwordHash(password string) string {
	salt := randomToken()
	key, err := pbkdf2.Key(sha256.New, password, []byte(salt), passwordIterations, 32)
	if err != nil {
		panic(err)
	}
	return salt + "$" + hex.EncodeToString(key)
}

func verifyPassword(hash, password string) bool {
	salt, expected, _ := strings.Cut(hash, "$")
	key, err := pbkdf2.Key(sha256.New, password, []byte(salt), passwordIterations, 32)
	return err == nil && subtle.ConstantTimeCompare([]byte(expected), []byte(hex.EncodeToString(key))) == 1
}

// Registration creates a fresh salted hash, so old tickets cannot authorize a
// new account registered with the same Telegram ID.
type accountKey struct {
	id           string
	passwordHash string
}

type ticket struct {
	account accountKey
	expires time.Time
}

type loginLimit struct {
	count int
	until time.Time
}

type auth struct {
	mu       sync.Mutex
	sessions map[[32]byte]ticket
	codes    map[[32]byte]ticket
	limits   map[string]loginLimit
	nextGC   time.Time
}

func newAuth() *auth {
	return &auth{
		sessions: make(map[[32]byte]ticket), codes: make(map[[32]byte]ticket),
		limits: make(map[string]loginLimit),
	}
}

func (a *auth) collectLocked(now time.Time) {
	if now.Before(a.nextGC) {
		return
	}
	a.nextGC = now.Add(time.Minute)
	for _, entries := range []map[[32]byte]ticket{a.codes, a.sessions} {
		for key, t := range entries {
			if !now.Before(t.expires) {
				delete(entries, key)
			}
		}
	}
	for ip, limit := range a.limits {
		if !now.Before(limit.until) {
			delete(a.limits, ip)
		}
	}
}

func (a *auth) issue(entries map[[32]byte]ticket, account accountKey, lifetime time.Duration) string {
	token := randomToken()
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.collectLocked(now)
	entries[sha256.Sum256([]byte(token))] = ticket{account: account, expires: now.Add(lifetime)}
	return token
}

func (a *auth) lookup(entries map[[32]byte]ticket, token string, consume bool) accountKey {
	key := sha256.Sum256([]byte(token))
	a.mu.Lock()
	defer a.mu.Unlock()
	t := entries[key]
	if consume {
		delete(entries, key)
	}
	if time.Now().Before(t.expires) {
		return t.account
	}
	return accountKey{}
}

func (a *auth) allowLogin(ip string) bool {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.collectLocked(now)
	limit := a.limits[ip]
	if !now.Before(limit.until) {
		limit = loginLimit{until: now.Add(5 * time.Minute)}
	}
	if limit.count >= 12 {
		return false
	}
	limit.count++
	a.limits[ip] = limit
	return true
}
