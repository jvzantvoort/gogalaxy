package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// login sends a request with a password through a proxy.
func (e *env) login(user, password, forwardedFor string) *http.Response {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/galaxy/", nil)
	req.SetBasicAuth(user, password)
	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestFailedLogins(t *testing.T) {
	for _, trusted := range []bool{false, true} {
		settings := map[string]any{}
		if trusted {
			settings["server.trusted_proxies"] = "127.0.0.1, 10.0.0.0/8"
		}
		e := newEnv(t, settings)
		for i := range 5 {
			// The client can only make up the part on the left.
			from := fmt.Sprintf("198.51.100.%d, 203.0.113.1, 10.1.1.1", i)
			if resp := e.login("admin", "x", from); resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("attempt %d: %d", i, resp.StatusCode)
			}
		}
		if resp := e.login("admin", "pw", "203.0.113.1"); resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "1" {
			t.Errorf("trusted %v: %d, Retry-After %q", trusted, resp.StatusCode, resp.Header.Get("Retry-After"))
		}
		if code, _ := e.get("admin", "/api/galaxy/v1/users/"); code != http.StatusOK {
			t.Errorf("a token must keep working: %d", code)
		}
		want := http.StatusTooManyRequests // without configuration the header is ignored
		if trusted {
			want = http.StatusOK
		}
		if resp := e.login("admin", "pw", "203.0.113.2"); resp.StatusCode != want {
			t.Errorf("trusted %v, other client: %d, want %d", trusted, resp.StatusCode, want)
		}
	}
}

func TestUsernamesAreNotPublic(t *testing.T) {
	e := newEnv(t, nil)
	for _, path := range []string{"/api/galaxy/v1/users/", "/api/galaxy/v1/users/1/"} {
		if code, _ := e.get("", path); code != http.StatusUnauthorized {
			t.Errorf("anonymous %s: %d", path, code)
		}
		if code, _ := e.get("bob", path); code != http.StatusOK {
			t.Errorf("bob %s: %d", path, code)
		}
	}
	for _, path := range []string{"/api/galaxy/v1/namespaces/", "/api/galaxy/v1/namespaces/1/", "/api/galaxy/v3/namespaces/", "/api/galaxy/v3/namespaces/testns/"} {
		for user, want := range map[string]bool{"": false, "bob": true} {
			code, out := e.get(user, path)
			if s := fmt.Sprint(out); code != http.StatusOK || !strings.Contains(s, "testns") || strings.Contains(s, "alice") != want {
				t.Errorf("%q %s: %d %s", user, path, code, s)
			}
		}
	}
	if _, out := e.get("", "/api/galaxy/v1/namespaces/?owner=alice"); fmt.Sprint(out["count"]) != "0" {
		t.Errorf("anonymous owner filter: %v", out)
	}
}
