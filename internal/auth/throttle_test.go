package auth

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/jvzantvoort/gogalaxy/internal/config"
	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
	_ "github.com/jvzantvoort/gogalaxy/internal/storage/file"
)

// The tests check many passwords, which is slow at the normal cost.
func TestMain(m *testing.M) {
	h := cheapHash("no such user")
	noUserHash = func() string { return h }
	os.Exit(m.Run())
}

func cheapHash(password string) string {
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		panic(err)
	}
	return string(h)
}

type login struct {
	t   *testing.T
	b   *BasicAuth
	now time.Time
}

func newLogin(t *testing.T) *login {
	t.Helper()
	store, err := storage.Open(config.StorageConfig{Driver: "file", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	hash := cheapHash("pw")
	for _, name := range []string{"alice", "bob"} {
		if err := store.Users().Create(t.Context(), &model.User{Username: name, PasswordHash: hash, IsActive: true}); err != nil {
			t.Fatal(err)
		}
	}
	l := &login{t: t, b: NewBasicAuth(store), now: time.Now()}
	l.b.throttle.now = func() time.Time { return l.now }
	return l
}

// try returns "ok", "wrong" or the time to wait.
func (l *login) try(addr, user, password string) string {
	r, _ := http.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = addr
	r.SetBasicAuth(user, password)
	u, err := l.b.Authenticate(r)
	var throttled *ThrottledError
	switch {
	case errors.As(err, &throttled):
		return throttled.RetryAfter.String()
	case errors.Is(err, ErrInvalidCredentials):
		return "wrong"
	case err != nil || u == nil:
		l.t.Errorf("%v, %v", u, err)
	}
	return "ok"
}

func (l *login) expect(want, addr, user, password string) {
	l.t.Helper()
	if got := l.try(addr, user, password); got != want {
		l.t.Fatalf("%s from %s: %s, want %s", user, addr, got, want)
	}
}

func TestThrottleUser(t *testing.T) {
	for _, user := range []string{"alice", "nobody"} { // must not differ
		l := newLogin(t)
		for range freeUserFailures {
			l.expect("wrong", "192.0.2.1:1", user, "x")
		}
		l.expect("1s", "192.0.2.1:2", user, "x")
		l.now = l.now.Add(time.Second)
		l.expect("wrong", "192.0.2.1:1", user, "x")
		l.expect("2s", "192.0.2.1:1", user, "x")
		for range 12 {
			l.now = l.now.Add(throttleMaxWait)
			l.expect("wrong", "192.0.2.1:1", user, "x")
		}
		l.expect("5m0s", "192.0.2.1:1", user, "x")
	}
}

func TestThrottleCorrectPassword(t *testing.T) {
	l := newLogin(t)
	l.expect("ok", "192.0.2.9:1", "alice", "pw") // puts the password in the cache
	for range freeUserFailures {
		l.expect("wrong", "192.0.2.1:1", "alice", "x")
	}
	l.expect("1s", "192.0.2.1:1", "alice", "pw") // the cache must not reveal it
	l.expect("ok", "192.0.2.9:1", "alice", "pw") // and alice is not locked out
	l.expect("ok", "192.0.2.1:1", "bob", "pw")
	l.now = l.now.Add(time.Second)
	l.expect("ok", "192.0.2.1:1", "alice", "pw")
	for range freeUserFailures { // counted from zero again
		l.expect("wrong", "192.0.2.1:1", "alice", "x")
	}
}

func TestThrottleAddress(t *testing.T) {
	l := newLogin(t)
	l.expect("ok", "[2001:db8::1]:1", "alice", "pw")
	for i := range freeAddrFailures { // all from the same /64
		l.expect("wrong", fmt.Sprintf("[2001:db8::%x]:1", i+1), fmt.Sprintf("user%d", i), "x")
	}
	l.expect("1s", "[2001:db8::1]:1", "bob", "pw")
	l.expect("ok", "[2001:db8::1]:1", "alice", "pw") // known here
	l.expect("ok", "[2001:db8:0:1::1]:1", "bob", "pw")
	for range freeUserFailures { // but her password cannot be guessed either
		l.expect("wrong", "[2001:db8::1]:1", "alice", "x")
	}
	if got := l.try("[2001:db8::1]:1", "alice", "pw"); got == "ok" || got == "wrong" {
		t.Errorf("known user not throttled: %s", got)
	}
}

func TestThrottleParallel(t *testing.T) {
	l := newLogin(t)
	run := func(password string) (ok, wrong int32) {
		var o, w atomic.Int32
		var wg sync.WaitGroup
		for range 30 {
			wg.Go(func() {
				switch l.try("192.0.2.1:1", "alice", password) {
				case "ok":
					o.Add(1)
				case "wrong":
					w.Add(1)
				}
			})
		}
		wg.Wait()
		return o.Load(), w.Load()
	}
	if ok, _ := run("pw"); ok != 30 {
		t.Errorf("%d of 30 correct logins accepted", ok)
	}
	if _, wrong := run("x"); wrong != freeUserFailures {
		t.Errorf("%d guesses checked, want %d", wrong, freeUserFailures)
	}
}

func TestThrottleIsBounded(t *testing.T) {
	th := newThrottle()
	for i := range throttleSize + 100 {
		th.succeeded("192.0.2.1", fmt.Sprint(i))
	}
	if len(th.entries) > throttleSize {
		t.Errorf("%d entries", len(th.entries))
	}
}
