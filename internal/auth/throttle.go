package auth

import (
	"crypto/sha256"
	"fmt"
	"hash/maphash"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

const (
	// Failed logins allowed before the client has to wait: for one user, and
	// for all users together, from one address.
	freeUserFailures = 5
	freeAddrFailures = 20

	throttleMinWait = time.Second
	throttleMaxWait = 5 * time.Minute
	// throttleForget must exceed throttleMaxWait.
	throttleForget = 15 * time.Minute
	// throttleKnown is how long a user who logged in from an address is not
	// affected by the failures of others behind the same address.
	throttleKnown = 24 * time.Hour
	throttleSize  = 10000
)

// ThrottledError is returned instead of checking a password after too many
// failed logins.
type ThrottledError struct{ RetryAfter time.Duration }

func (e *ThrottledError) Error() string {
	return fmt.Sprintf("too many failed logins, retry after %s", e.RetryAfter)
}

type throttleKey [sha256.Size]byte

type attempts struct {
	failures int
	blocked  time.Time // no attempts until then
	forget   time.Time
	known    time.Time // logged in successfully; valid until then
}

// throttle slows down password guessing. Failures are counted by address and
// user, not by user alone, so that nobody can lock a user out from elsewhere.
type throttle struct {
	now  func() time.Time
	seed maphash.Seed
	// checks serialises the password checks of an address. Parallel guesses
	// can therefore not outrun the counters.
	checks [64]sync.Mutex

	mu      sync.Mutex
	entries map[throttleKey]*attempts
}

func newThrottle() *throttle {
	return &throttle{now: time.Now, seed: maphash.MakeSeed(), entries: map[throttleKey]*attempts{}}
}

// lock waits for the other password checks of the address.
func (t *throttle) lock(addr string) (unlock func()) {
	m := &t.checks[maphash.String(t.seed, addr)%uint64(len(t.checks))]
	m.Lock()
	return m.Unlock
}

func throttleKeys(addr, username string) (user, address throttleKey) {
	return sha256.Sum256([]byte("user\x00" + addr + "\x00" + username)), sha256.Sum256([]byte("addr\x00" + addr))
}

// check returns a ThrottledError when the client has to wait.
func (t *throttle) check(addr, username string) error {
	userKey, addrKey := throttleKeys(addr, username)
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	var until time.Time
	user := t.entries[userKey]
	if user != nil {
		until = user.blocked
	}
	if a := t.entries[addrKey]; a != nil && a.blocked.After(until) && (user == nil || now.After(user.known)) {
		until = a.blocked
	}
	if wait := until.Sub(now); wait > 0 {
		return &ThrottledError{RetryAfter: wait}
	}
	return nil
}

// succeeded clears the failures of the user. Those of the address remain, or
// an attacker could reset them with an account of their own.
func (t *throttle) succeeded(addr, username string) {
	userKey, _ := throttleKeys(addr, username)
	t.mu.Lock()
	defer t.mu.Unlock()
	until := t.now().Add(throttleKnown)
	*t.entry(userKey) = attempts{known: until, forget: until}
}

func (t *throttle) failed(addr, username string) {
	userKey, addrKey := throttleKeys(addr, username)
	t.mu.Lock()
	defer t.mu.Unlock()
	wait := max(t.fail(userKey, freeUserFailures), t.fail(addrKey, freeAddrFailures))
	if wait > 0 {
		slog.Warn("too many failed logins", "remote", addr, "user", fmt.Sprintf("%.150s", username), "wait", wait)
	}
}

func (t *throttle) fail(key throttleKey, free int) time.Duration {
	now := t.now()
	e := t.entry(key)
	e.failures++
	if f := now.Add(throttleForget); f.After(e.forget) {
		e.forget = f
	}
	if e.failures < free {
		return 0
	}
	wait := throttleMaxWait
	if n := e.failures - free; n < 10 {
		wait = min(throttleMinWait<<n, throttleMaxWait)
	}
	e.blocked = now.Add(wait)
	return wait
}

// entry returns the entry of key, making room for it when needed. Callers
// hold t.mu.
func (t *throttle) entry(key throttleKey) *attempts {
	now := t.now()
	e := t.entries[key]
	if e != nil && now.Before(e.forget) {
		return e
	}
	if e == nil && len(t.entries) >= throttleSize {
		for k, old := range t.entries {
			if !now.Before(old.forget) {
				delete(t.entries, k)
			}
		}
		for k := range t.entries { // still full: drop any
			if len(t.entries) < throttleSize {
				break
			}
			delete(t.entries, k)
		}
	}
	e = &attempts{}
	t.entries[key] = e
	return e
}

// clientAddr returns the address that failures are counted for. For IPv6
// that is the /64 network, as one client usually has all of it.
func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	ip = ip.Unmap().WithZone("")
	if ip.Is6() {
		if p, err := ip.Prefix(64); err == nil {
			return p.String()
		}
	}
	return ip.String()
}
