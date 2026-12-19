package webui

import (
	"html"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	loginUserMaxFailures = 5
	loginUserWindow      = 15 * time.Minute
	loginUserLockout     = 5 * time.Minute
	loginIPMaxFailures   = 50
	loginIPWindow        = 10 * time.Minute
	loginIPLockout       = 10 * time.Minute
)

type attemptBucket struct {
	failures    int
	first       time.Time
	lockedUntil time.Time
}

// loginGuard throttles failed login attempts per username and per client IP.
type loginGuard struct {
	mu     sync.Mutex
	byUser map[string]*attemptBucket
	byIP   map[string]*attemptBucket
}

func newLoginGuard() *loginGuard {
	return &loginGuard{
		byUser: make(map[string]*attemptBucket),
		byIP:   make(map[string]*attemptBucket),
	}
}

// Allow reports whether an attempt is permitted; if not, wait is how long
// until the lockout expires.
func (g *loginGuard) Allow(username, ip string) (bool, time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if b := g.byUser[strings.ToLower(strings.TrimSpace(username))]; b != nil && now.Before(b.lockedUntil) {
		return false, time.Until(b.lockedUntil)
	}
	if b := g.byIP[ip]; b != nil && now.Before(b.lockedUntil) {
		return false, time.Until(b.lockedUntil)
	}
	return true, 0
}

// Fail records a failed login attempt.
func (g *loginGuard) Fail(username, ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	bump := func(m map[string]*attemptBucket, key string, max int, window, lockout time.Duration) {
		b := m[key]
		if b == nil || now.Sub(b.first) > window {
			b = &attemptBucket{first: now}
			m[key] = b
		}
		b.failures++
		if b.failures >= max {
			b.lockedUntil = now.Add(lockout)
			b.failures = 0
			b.first = now
		}
	}
	bump(g.byUser, strings.ToLower(strings.TrimSpace(username)), loginUserMaxFailures, loginUserWindow, loginUserLockout)
	if ip != "" {
		bump(g.byIP, ip, loginIPMaxFailures, loginIPWindow, loginIPLockout)
	}
	if len(g.byUser) > 10000 || len(g.byIP) > 10000 {
		for k, b := range g.byUser {
			if now.After(b.lockedUntil) && now.Sub(b.first) > loginUserWindow {
				delete(g.byUser, k)
			}
		}
		for k, b := range g.byIP {
			if now.After(b.lockedUntil) && now.Sub(b.first) > loginIPWindow {
				delete(g.byIP, k)
			}
		}
	}
}

// Success clears the per-username failure counter.
func (g *loginGuard) Success(username string) {
	g.mu.Lock()
	delete(g.byUser, strings.ToLower(strings.TrimSpace(username)))
	g.mu.Unlock()
}

// clientIP extracts the peer IP from a request.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

// sameOrigin validates the Origin (or Referer) header on state-changing
// requests when a browser supplies one. Missing headers are allowed so
// non-browser clients (curl, scripts) keep working.
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		origin = r.Header.Get("Referer")
	}
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// loginErrorHTML renders the login error page with a custom message.
func loginErrorHTML(msg string) string {
	if msg == "" {
		msg = "Invalid username or password"
	}
	return strings.Replace(loginPageHTMLError, "Invalid username or password", html.EscapeString(msg), 1)
}
