package galaxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeGalaxy answers like galaxy.ansible.com: HTML at the root, the API below
// /api/, redirects to the plugin paths, paginated lists and roles without a
// download URL.
func fakeGalaxy(t *testing.T) (*httptest.Server, *int) {
	t.Helper()
	failures := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html></html>") })
	mux.HandleFunc("/api/{$}", func(w http.ResponseWriter, _ *http.Request) {
		if failures > 0 {
			failures--
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"available_versions":{"v3":"v3/","v1":"v1/","pulp-v3":"pulp/api/v3/"}}`)
	})
	const index = "/api/v3/plugin/ansible/content/published/collections/index/"
	mux.HandleFunc("/api/v3/collections/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, index+strings.TrimPrefix(r.URL.Path, "/api/v3/collections/")+"?"+r.URL.RawQuery, http.StatusFound)
	})
	mux.HandleFunc(index+"netbox/netbox/versions/{$}", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("offset") == "" {
			fmt.Fprintf(w, `{"links":{"next":"%snetbox/netbox/versions/?limit=100&offset=100"},"data":[{"version":"3.1.0"}]}`, index)
			return
		}
		fmt.Fprint(w, `{"links":{"next":null},"data":[{"version":"3.0.0"}]}`)
	})
	mux.HandleFunc("/api/v1/roles/{$}", func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("owner__username") != "geerlingguy" || q.Get("name") != "docker" {
			fmt.Fprint(w, `{"results":[]}`)
			return
		}
		fmt.Fprint(w, `{"results":[{"id":7,"name":"docker","github_user":"geerlingguy","github_repo":"ansible-role-docker"}]}`)
	})
	mux.HandleFunc("/api/v1/roles/7/versions/{$}", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "" {
			fmt.Fprint(w, `{"next_link":"/api/v1/roles/7/versions/?page=2","results":[{"name":"7.0.0"}]}`)
			return
		}
		fmt.Fprint(w, `{"next_link":null,"results":[{"name":"6.0.0","download_url":"https://example.com/6.tar.gz"}]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &failures
}

func newClient(t *testing.T, source string) *Client {
	t.Helper()
	c, err := New(source)
	if err != nil {
		t.Fatal(err)
	}
	c.retryDelay = time.Millisecond
	return c
}

func TestCollectionVersions(t *testing.T) {
	srv, failures := fakeGalaxy(t)
	ctx := context.Background()
	for _, source := range []string{srv.URL, srv.URL + "/api/"} {
		*failures = 2 // retried
		got, err := newClient(t, source).CollectionVersions(ctx, "netbox", "netbox")
		if err != nil || !slices.Equal(got, []string{"3.1.0", "3.0.0"}) {
			t.Errorf("%s: got %v, %v", source, got, err)
		}
	}
	if _, err := newClient(t, srv.URL).CollectionVersions(ctx, "no", "such"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing collection: %v", err)
	}
	*failures = 100
	if _, err := newClient(t, srv.URL).CollectionVersions(ctx, "netbox", "netbox"); err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("server down: %v", err)
	}
}

func TestSourceWithoutAPI(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	_, err := newClient(t, srv.URL).CollectionVersions(context.Background(), "a", "b")
	if err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("got %v, want an error other than ErrNotFound", err)
	}
}

func TestRole(t *testing.T) {
	srv, _ := fakeGalaxy(t)
	c := newClient(t, srv.URL)
	r, err := c.Role(context.Background(), "geerlingguy", "docker")
	if err != nil {
		t.Fatal(err)
	}
	want := []RoleVersion{
		{"7.0.0", "https://github.com/geerlingguy/ansible-role-docker/archive/7.0.0.tar.gz"},
		{"6.0.0", "https://example.com/6.tar.gz"},
	}
	if !slices.Equal(r.Versions, want) {
		t.Errorf("got %v", r.Versions)
	}
	if _, err := c.Role(context.Background(), "geerlingguy", "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing role: %v", err)
	}
}

func TestDownloadRefusesUnsafeURLs(t *testing.T) {
	c := newClient(t, "https://galaxy.example.com")
	for _, u := range []string{"http://example.com/x.tar.gz", "file:///etc/passwd"} {
		if body, err := c.Download(context.Background(), u); err == nil {
			_, _ = io.Copy(io.Discard, body)
			t.Errorf("%s was accepted", u)
		}
	}
}

func TestParseSource(t *testing.T) {
	for in, want := range map[string]string{
		"galaxy.ansible.com":             "https://galaxy.ansible.com/",
		"http://localhost:8000/api/gal/": "http://localhost:8000/api/gal/",
		"ftp://example.com":              "",
		"https://user:pw@example.com":    "",
		"https://":                       "",
	} {
		u, err := ParseSource(in)
		if (err != nil) != (want == "") || (err == nil && u.String() != want) {
			t.Errorf("%q: got %v, %v", in, u, err)
		}
		if err != nil && strings.Contains(err.Error(), "pw") {
			t.Errorf("error shows the password: %v", err)
		}
	}
}
