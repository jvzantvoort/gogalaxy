// Package galaxy is a read-only client for Ansible Galaxy servers
// (galaxy.ansible.com, galaxy_ng, gogalaxy), used to mirror content.
package galaxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jvzantvoort/gogalaxy/internal/version"
)

// ErrNotFound is returned when the server does not have the requested content.
var ErrNotFound = errors.New("not found on the source")

const (
	maxJSONSize = 64 << 20
	maxPages    = 1000
	attempts    = 3
)

// httpClient bounds the wait for a response separately from the total time,
// which includes downloading large artifacts.
var httpClient = &http.Client{
	Timeout: 15 * time.Minute,
	Transport: func() http.RoundTripper {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.ResponseHeaderTimeout = time.Minute
		return t
	}(),
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return fmt.Errorf("refusing redirect from https to %s", req.URL.Scheme)
		}
		return nil
	},
}

// Client talks to one Galaxy server.
type Client struct {
	source *url.URL
	// roots maps API versions ("v1", "v3") to their root URL.
	roots map[string]*url.URL
	// retryDelay is the wait before the first retry; it doubles every time.
	retryDelay time.Duration
}

// ParseSource validates a server URL. The scheme defaults to https.
func ParseSource(s string) (*url.URL, error) {
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("invalid source: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid source %q, expected an http(s) URL", u.Redacted())
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("invalid source %q, credentials, query and fragment are not supported", u.Redacted())
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/"
	return u, nil
}

// New returns a client for the server at source, either its base URL or its
// API root (such as https://host/api/galaxy/).
func New(source string) (*Client, error) {
	u, err := ParseSource(source)
	if err != nil {
		return nil, err
	}
	return &Client{source: u, retryDelay: 2 * time.Second}, nil
}

// root returns the root URL of an API version, looking it up like
// ansible-galaxy does: at the source itself, then below api/.
func (c *Client) root(ctx context.Context, api string) (*url.URL, error) {
	if c.roots == nil {
		var firstErr error
		for _, u := range []*url.URL{c.source, c.source.JoinPath("api/")} {
			var doc struct {
				Available map[string]string `json:"available_versions"`
			}
			base, err := c.getJSON(ctx, u, &doc)
			if err != nil || len(doc.Available) == 0 {
				// Report the server's problem rather than e.g. "HTML is not JSON".
				var se *statusError
				if err != nil && (firstErr == nil || errors.As(err, &se)) {
					firstErr = err
				}
				continue
			}
			roots := map[string]*url.URL{}
			for name, p := range doc.Available {
				if r, err := base.Parse(strings.TrimRight(p, "/") + "/"); err == nil {
					roots[name] = r
				}
			}
			c.roots = roots
			break
		}
		if c.roots == nil {
			if firstErr != nil {
				// %v: a wrong source must not look like missing content.
				return nil, fmt.Errorf("no Galaxy API at %s: %v", c.source, firstErr) //nolint:errorlint // see above
			}
			return nil, fmt.Errorf("no Galaxy API at %s", c.source)
		}
	}
	r := c.roots[api]
	if r == nil {
		return nil, fmt.Errorf("%s does not offer the %s API", c.source, api)
	}
	return r, nil
}

// CollectionVersions lists all versions of a collection, in no particular order.
func (c *Client) CollectionVersions(ctx context.Context, namespace, name string) ([]string, error) {
	root, err := c.root(ctx, "v3")
	if err != nil {
		return nil, err
	}
	u := root.JoinPath("collections", namespace, name, "versions/")
	u.RawQuery = "limit=100"
	var out []string
	for range maxPages {
		var page struct {
			Data  []struct{ Version string }
			Links struct{ Next string }
		}
		base, err := c.getJSON(ctx, u, &page)
		if err != nil {
			return nil, err
		}
		for _, v := range page.Data {
			out = append(out, v.Version)
		}
		if page.Links.Next == "" {
			if len(out) == 0 {
				return nil, ErrNotFound
			}
			return out, nil
		}
		if u, err = base.Parse(page.Links.Next); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("too many result pages")
}

// CollectionArtifact is a downloadable collection version.
type CollectionArtifact struct {
	URL    string
	SHA256 string
}

// CollectionVersion returns the artifact of a collection version.
func (c *Client) CollectionVersion(ctx context.Context, namespace, name, ver string) (*CollectionArtifact, error) {
	root, err := c.root(ctx, "v3")
	if err != nil {
		return nil, err
	}
	var doc struct {
		DownloadURL string `json:"download_url"`
		Artifact    struct{ SHA256 string }
	}
	base, err := c.getJSON(ctx, root.JoinPath("collections", namespace, name, "versions", url.PathEscape(ver)+"/"), &doc)
	if err != nil {
		return nil, err
	}
	if doc.DownloadURL == "" || doc.Artifact.SHA256 == "" {
		return nil, errors.New("the source returned no download URL or checksum")
	}
	dl, err := base.Parse(doc.DownloadURL)
	if err != nil {
		return nil, err
	}
	return &CollectionArtifact{URL: dl.String(), SHA256: doc.Artifact.SHA256}, nil
}

// Role is a role on the server.
type Role struct {
	GithubUser string
	GithubRepo string
	Versions   []RoleVersion
}

// RoleVersion is a downloadable role version.
type RoleVersion struct {
	Name string
	URL  string
}

// Role looks up a role and its versions, in no particular order.
func (c *Client) Role(ctx context.Context, namespace, name string) (*Role, error) {
	root, err := c.root(ctx, "v1")
	if err != nil {
		return nil, err
	}
	u := root.JoinPath("roles/")
	u.RawQuery = url.Values{"owner__username": {namespace}, "name": {name}}.Encode()
	var found struct {
		Results []struct {
			ID         int64
			Name       string
			GithubUser string `json:"github_user"`
			GithubRepo string `json:"github_repo"`
		}
	}
	if _, err := c.getJSON(ctx, u, &found); err != nil {
		return nil, err
	}
	for _, r := range found.Results {
		if r.Name != name {
			continue
		}
		role := &Role{GithubUser: r.GithubUser, GithubRepo: r.GithubRepo}
		u := root.JoinPath("roles", strconv.FormatInt(r.ID, 10), "versions/")
		u.RawQuery = "page_size=50"
		for range maxPages {
			var page struct {
				Results []struct {
					Name        string
					DownloadURL string `json:"download_url"`
				}
				NextLink string `json:"next_link"`
			}
			base, err := c.getJSON(ctx, u, &page)
			if err != nil {
				return nil, err
			}
			for _, v := range page.Results {
				dl := v.DownloadURL
				if dl == "" {
					// Same fallback as ansible-galaxy.
					dl = fmt.Sprintf("https://github.com/%s/%s/archive/%s.tar.gz",
						url.PathEscape(r.GithubUser), url.PathEscape(r.GithubRepo), url.PathEscape(v.Name))
				}
				abs, err := base.Parse(dl)
				if err != nil {
					return nil, err
				}
				role.Versions = append(role.Versions, RoleVersion{Name: v.Name, URL: abs.String()})
			}
			if page.NextLink == "" {
				return role, nil
			}
			if u, err = base.Parse(page.NextLink); err != nil {
				return nil, err
			}
		}
		return nil, errors.New("too many result pages")
	}
	return nil, ErrNotFound
}

// Download opens the archive at rawURL.
func (c *Client) Download(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "https" && (u.Scheme != "http" || c.source.Scheme != "http") {
		return nil, fmt.Errorf("refusing to download from %s", u.Redacted())
	}
	resp, err := c.get(ctx, u, "")
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// getJSON decodes the document at u into out and returns its final URL
// (after redirects), which relative links in it are resolved against.
func (c *Client) getJSON(ctx context.Context, u *url.URL, out any) (*url.URL, error) {
	resp, err := c.get(ctx, u, "application/json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONSize)).Decode(out); err != nil {
		return nil, fmt.Errorf("invalid response from %s: %w", u.Redacted(), err)
	}
	return resp.Request.URL, nil
}

type statusError struct {
	url    string
	status string
}

func (e *statusError) Error() string { return fmt.Sprintf("%s: %s", e.url, e.status) }

// get requests u, retrying connection problems, rate limiting and server errors.
func (c *Client) get(ctx context.Context, u *url.URL, accept string) (*http.Response, error) {
	delay := c.retryDelay
	for try := 1; ; try++ {
		resp, retry, err := c.getOnce(ctx, u, accept)
		if err == nil || !retry || try == attempts {
			return resp, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		delay *= 2
	}
}

func (c *Client) getOnce(ctx context.Context, u *url.URL, accept string) (resp *http.Response, retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", "gogalaxy/"+version.Version)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err = httpClient.Do(req)
	if err != nil {
		return nil, ctx.Err() == nil, err
	}
	if resp.StatusCode == http.StatusOK {
		return resp, false, nil
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, false, ErrNotFound
	}
	retry = resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError
	return nil, retry, &statusError{url: u.Redacted(), status: resp.Status}
}
