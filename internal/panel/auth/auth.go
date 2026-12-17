// Package auth: password hashing, session tokens, login rate limiting,
// origin check and session middleware for the single-admin panel.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	// SessionCookie is the session cookie over HTTPS. The __Host- prefix makes the browser
	// refuse it unless it is Secure, Path=/ and without Domain, so a bot site on a subdomain
	// can never set (toss) a cookie of this name for the panel's host.
	SessionCookie = "__Host-lh_session"
	// DevSessionCookie is the name in --dev over plain HTTP, where __Host- cookies can't be set.
	DevSessionCookie = "lh_session"
	SessionTTL       = 7 * 24 * time.Hour

	argonMemory  = 19456 // KiB
	argonTime    = 2
	argonThreads = 1
	argonKeyLen  = 32
	argonSaltLen = 16

	maxMemory  = 256 * 1024 // KiB (256 MiB)
	maxTime    = 10
	maxThreads = 16
)

// HashPassword returns a PHC string for pw using argon2id.
func HashPassword(pw string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// VerifyPassword checks pw against a PHC string in constant time.
// Malformed or absurd parameters yield false.
func VerifyPassword(encoded, pw string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false
	}
	var version int
	if n, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || n != 1 || version != argon2.Version {
		return false
	}
	var m, t, p uint32
	if n, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || n != 3 {
		return false
	}
	if m < 1 || m > maxMemory || t < 1 || t > maxTime || p < 1 || p > maxThreads {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 8 || len(salt) > 64 {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) < 16 || len(want) > 64 {
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, t, m, uint8(p), uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// ValidatePassword enforces the password policy (counted in runes).
func ValidatePassword(pw string) error {
	n := utf8.RuneCountInString(pw)
	if n < 12 {
		return errors.New("A senha precisa ter pelo menos 12 caracteres.")
	}
	if n > 256 {
		return errors.New("A senha pode ter no máximo 256 caracteres.")
	}
	return nil
}

// NewToken returns a random session token and its stored hash.
func NewToken() (token, hash string) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("auth: crypto/rand failed: " + err.Error())
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, HashToken(token)
}

// HashToken returns the lowercase hex sha256 of token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Limiter limits failed logins per IP within a sliding window.
type Limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	fails  map[string][]time.Time
}

func NewLimiter(max int, window time.Duration) *Limiter {
	return &Limiter{max: max, window: window, fails: map[string][]time.Time{}}
}

// prune drops timestamps outside the window; caller holds the lock.
func (l *Limiter) prune(ip string, now time.Time) []time.Time {
	ts := l.fails[ip]
	keep := ts[:0]
	for _, t := range ts {
		if now.Sub(t) <= l.window {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		delete(l.fails, ip)
		return nil
	}
	l.fails[ip] = keep
	return keep
}

const sweepThreshold = 1024

// key normalises an IP: IPv6 by its /64 prefix, IPv4 (and unparsable input) as is.
func limiterKey(ip string) string {
	addr := net.ParseIP(ip)
	if addr == nil || addr.To4() != nil {
		return ip
	}
	return addr.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// sweep removes every entry whose timestamps are all outside the window.
func (l *Limiter) sweep(now time.Time) {
	for k := range l.fails {
		l.prune(k, now)
	}
}

func (l *Limiter) Allowed(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.prune(limiterKey(ip), now)) < l.max
}

func (l *Limiter) Fail(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.record(limiterKey(ip), now)
}

// record appends a failure, sweeping the map when it grows large.
func (l *Limiter) record(k string, now time.Time) {
	if len(l.fails) > sweepThreshold {
		l.sweep(now)
	}
	l.prune(k, now)
	l.fails[k] = append(l.fails[k], now)
}

// Take atomically checks and records an attempt. It returns false (recording
// nothing) when the IP already has max attempts within the window. Call Reset
// on successful login.
func (l *Limiter) Take(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := limiterKey(ip)
	if len(l.prune(k, now)) >= l.max {
		return false
	}
	l.record(k, now)
	return true
}

// Recent returns the attempts recorded for ip within the window (a success resets them, so
// these are the recent failures plus the attempt in progress).
func (l *Limiter) Recent(ip string, now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.prune(limiterKey(ip), now))
}

func (l *Limiter) Reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, limiterKey(ip))
}

// SessionChecker is satisfied by the store.
type SessionChecker interface {
	SessionValid(hash string, now time.Time) (bool, error)
}

func writeErr(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(body + "\n"))
}

// CookieName is the session cookie's name: SessionCookie, or DevSessionCookie in dev.
func CookieName(dev bool) string {
	if dev {
		return DevSessionCookie
	}
	return SessionCookie
}

// RequireSession lets only requests with a valid session in the cookie named cookie through.
func RequireSession(st SessionChecker, cookie string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(cookie)
		if err != nil || c.Value == "" {
			writeErr(w, http.StatusUnauthorized, `{"error":"Não autenticado."}`)
			return
		}
		ok, err := st.SessionValid(HashToken(c.Value), time.Now())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, `{"error":"Erro interno."}`)
			return
		}
		if !ok {
			writeErr(w, http.StatusUnauthorized, `{"error":"Não autenticado."}`)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// CheckOrigin rejects state-changing requests whose Origin is not exactly allowed
// (a missing Origin is rejected too).
func CheckOrigin(allowed string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			o := r.Header.Get("Origin")
			if o == "" || subtle.ConstantTimeCompare([]byte(o), []byte(allowed)) != 1 {
				writeErr(w, http.StatusForbidden, `{"error":"Origem não permitida."}`)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// ClientIP is the peer address host; proxy headers are never trusted.
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
