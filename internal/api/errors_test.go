package api_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jvzantvoort/gogalaxy/internal/testutil"
)

// ansible-galaxy shows "default" for URLs outside /v3/.
func TestErrorsForAnsibleGalaxy(t *testing.T) {
	e := newEnv(t, nil)
	e.tokens["wrong"] = "wrong"
	for _, c := range []struct{ user, path, want string }{
		{"wrong", "/api/galaxy/", "token or password is not valid"},
		{"", "/foo/", "is at /api/galaxy/."},
		{"", "/api/galaxy/content/staging/", `Repository "staging" does not exist.`},
		{"", "/api/galaxy/v1/roles/99/", "ot found"},
		{"", "/api/galaxy/v1/users/", "--token"},
	} {
		code, out := e.get(c.user, c.path)
		if msg, _ := out["default"].(string); code < 400 || !strings.Contains(msg, c.want) {
			t.Errorf("%s: %d %q, want %q", c.path, code, msg, c.want)
		}
	}

	for _, c := range []struct{ user, ns, want string }{
		{"bob", "testns", "gogalaxy namespace add-owner testns bob"},
		{"bob", "nope", "gogalaxy namespace create nope"},
		{"alice", "testns", ""},
		{"alice", "testns", "increase the version"},
	} {
		_, out := e.publish(c.user, c.ns+"-demo-1.0.0.tar.gz", testutil.Collection(t, c.ns, "demo", "1.0.0", nil))
		if msg, _ := out["default"].(string); !strings.Contains(msg, c.want) || (c.want == "") != (msg == "") {
			t.Errorf("%s publishes to %s: %q, want %q", c.user, c.ns, msg, c.want)
		}
	}
}

func TestWelcomePage(t *testing.T) {
	e := newEnv(t, nil)
	for accept, want := range map[string]int{"text/html,application/xhtml+xml": http.StatusOK, "*/*": http.StatusNotFound, "": http.StatusNotFound} {
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/", nil)
		req.Header.Set("Accept", accept)
		req.Header.Set("X-Forwarded-Host", "<script>")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != want || strings.Contains(string(body), "<script>") {
			t.Errorf("Accept %q: %d %s", accept, resp.StatusCode, body)
		}
		if want == http.StatusOK && !strings.Contains(string(body), "/api/galaxy/\n") {
			t.Errorf("no URL in %s", body)
		}
	}
}
