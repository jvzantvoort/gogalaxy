package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/service"
	"github.com/jvzantvoort/gogalaxy/internal/testutil"
)

func (e *env) page(path string) (int, string) {
	e.t.Helper()
	resp, err := http.Get(e.srv.URL + path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func (e *env) shows(path string, status int, want ...string) string {
	e.t.Helper()
	code, body := e.page(path)
	if code != status {
		e.t.Errorf("%s: status %d", path, code)
	}
	for _, w := range want {
		if !strings.Contains(body, w) {
			e.t.Errorf("%s: no %q in\n%s", path, w, body)
		}
	}
	return body
}

func TestBrowse(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	e.shows("/browse/", 200, "no collections or roles yet")
	for _, v := range []string{"1.0.0", "2.0.0", "3.0.0-beta.1"} {
		if code, body := e.publish("alice", "testns-web-"+v+".tar.gz", testutil.Collection(t, "testns", "web", v, map[string]string{"lib.a": ">=1.0.0"})); code != http.StatusAccepted {
			t.Fatalf("publish: %d %v", code, body)
		}
	}
	// A role with hostile texts.
	if err := e.svc.Store.Roles().Save(ctx, &model.Role{
		Namespace: "testns", Name: "base", Description: "<script>alert(1)</script>", Readme: "</pre><script>x</script>",
		Versions: []model.RoleVersion{{Name: "0.1.0"}},
	}); err != nil {
		t.Fatal(err)
	}

	body := e.shows("/browse", 200, "/browse/collections/published/testns/web/", "2.0.0", "/browse/roles/testns/base/", "Found: 2")
	if strings.Contains(body, "<script") || strings.Contains(body, "3.0.0") {
		t.Errorf("list:\n%s", body)
	}
	if body = e.shows("/browse/?q=DEMO+web", 200, "testns.web"); strings.Contains(body, "testns.base") {
		t.Error("search does not filter")
	}
	e.shows("/browse/?q=%22%3E%3Cscript%3E", 200, "Nothing found", "&lt;script&gt;")

	body = e.shows("/browse/collections/published/testns/web/", 200, "ansible-galaxy collection install testns.web:2.0.0",
		"3.0.0-beta.1", "lib.a &gt;=1.0.0", `href="https://example.com/repo"`)
	if strings.Contains(body, "alice") {
		t.Error("shows the uploader")
	}
	e.shows("/browse/collections/published/testns/web/?version=1.0.0", 200, "install testns.web:1.0.0")
	e.shows("/browse/collections/published/testns/web/?version=9", 404, "not found")
	e.shows("/browse/collections/published/testns/nope/", 404, "not found")
	e.shows("/browse/collections/nope/testns/web/", 404, "not found")
	e.shows("/browse/roles/testns/nope/", 404, "not found")
	if body = e.shows("/browse/roles/testns/base/", 200, "ansible-galaxy role install testns.base", "0.1.0"); strings.Contains(body, "<script") {
		t.Errorf("not escaped:\n%s", body)
	}
}

func TestAssets(t *testing.T) {
	// The welcome page uses them too, so they do not depend on anonymous access.
	e := newEnv(t, map[string]any{"auth.anonymous_read": false, "server.public_url": "https://example.com/galaxy"})
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/", nil)
	req.Header.Set("Accept", "text/html")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "img-src 'self'") {
		t.Error("the policy blocks images")
	}
	for path, contentType := range map[string]string{
		"/favicon.ico": "image/x-icon", "/assets/galaxy-favicon.png": "image/png", "/assets/galaxy-main.png": "image/png",
	} {
		if !strings.Contains(string(page), `"/galaxy`+path+`"`) {
			t.Errorf("%s is not used in\n%s", path, page)
		}
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+path, nil)
		for _, want := range []int{http.StatusOK, http.StatusNotModified} {
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != want || (want == http.StatusOK) != (len(body) > 0) {
				t.Errorf("%s: status %d, %d bytes", path, resp.StatusCode, len(body))
			}
			if want == http.StatusOK && resp.Header.Get("Content-Type") != contentType {
				t.Errorf("%s: %s", path, resp.Header.Get("Content-Type"))
			}
			req.Header.Set("If-None-Match", resp.Header.Get("ETag"))
		}
	}
}

func TestBrowsePages(t *testing.T) {
	e := newEnv(t, nil)
	for i := range 51 {
		if err := e.svc.Store.Roles().Save(context.Background(), &model.Role{Namespace: "testns", Name: fmt.Sprintf("r%02d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if body := e.shows("/browse/?q=r", 200, "r00", "Page 1 of 2", "/browse/?q=r&amp;page=2"); strings.Contains(body, "testns.r50") {
		t.Error("first page is too long")
	}
	e.shows("/browse/?page=2", 200, "testns.r50", "Page 2 of 2")
	e.shows("/browse/?page=-1", 200, "Page 1 of 2")
	e.shows("/browse/?page=99", 200, "Page 2 of 2")
}

func TestBrowseNeedsAnonymousRead(t *testing.T) {
	e := newEnv(t, map[string]any{"auth.anonymous_read": false})
	for _, p := range []string{"/browse/", "/browse/roles/a/b/", "/browse/collections/published/a/b/"} {
		if code, _ := e.page(p); code != http.StatusNotFound {
			t.Errorf("%s: %d", p, code)
		}
	}
}

func TestCollectionDownloadCount(t *testing.T) {
	for _, index := range []bool{true, false} {
		t.Run(fmt.Sprintf("index=%t", index), func(t *testing.T) {
			e := newEnv(t, map[string]any{"storage.index": index})
			e.publish("alice", "testns-web-1.0.0.tar.gz", testutil.Collection(t, "testns", "web", "1.0.0", nil))
			file := "/api/galaxy/v3/plugin/ansible/content/published/collections/artifacts/testns-web-1.0.0.tar.gz"
			count := func(want float64) {
				t.Helper()
				_, body := e.get("", "/api/galaxy/v3/plugin/ansible/content/published/collections/index/testns/web/")
				if body["download_count"] != want {
					raw, _ := json.Marshal(body)
					t.Errorf("want %v downloads: %s", want, raw)
				}
			}
			count(0)
			for range 3 {
				if code, _ := e.page(file); code != 200 {
					t.Fatal(code)
				}
			}
			e.page(strings.Replace(file, "1.0.0", "9.9.9", 1))
			req, _ := http.NewRequest(http.MethodGet, e.srv.URL+file, nil)
			req.Header.Set("Range", "bytes=5-") // continues a download
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			count(3)
			// Changes to the collection keep the count.
			if _, err := e.svc.SetDeprecated(context.Background(), service.System, "published", "testns", "web", true); err != nil {
				t.Fatal(err)
			}
			count(3)
			e.publish("alice", "testns-web-1.1.0.tar.gz", testutil.Collection(t, "testns", "web", "1.1.0", nil))
			count(3)
		})
	}
}

func TestDocumentation(t *testing.T) {
	e := newEnv(t, nil)
	collection := func(version, short string) {
		t.Helper()
		data := testutil.TarGz(t, map[string]string{
			"MANIFEST.json": `{"collection_info":{"namespace":"testns","name":"web","version":"` + version + `","authors":["a"],"readme":"README.md"}}`,
			"README.md":     "# Read *me*\n<script>x</script>",
			"plugins/modules/site.py": "DOCUMENTATION = '''\nshort_description: " + short + "\ndescription: See M(testns.web.page) and <script>.\n" +
				"options:\n  name: {type: str, suboptions: {deep: {default: 7}}}\nextends_documentation_fragment: [files]\n'''\nRETURN = '''\nurl: {returned: always}\n'''",
			"plugins/modules/page.py": "",
		})
		if code, body := e.publish("alice", "testns-web-"+version+".tar.gz", data); code != http.StatusAccepted {
			t.Fatalf("publish: %d %v", code, body)
		}
	}
	collection("1.0.0", "Old text")
	collection("1.1.0", "New text")
	const base = "/browse/collections/published/testns/web/"
	pages := []string{
		e.shows(base, 200, "2 modules", base+"docs/?version=1.1.0", "Read <em>me</em>"),
		e.shows(base+"docs/", 200, "New text", base+"docs/module/site/?version=1.1.0"),
		e.shows(base+"docs/?version=1.0.0", 200, "Old text"),
		e.shows(base+"docs/module/site/", 200, "New text", "<code>7</code>", "Returned: always", "<code>files</code>",
			`<a href="`+base+`docs/module/page/?version=1.1.0">testns.web.page</a>`),
		e.shows(base+"docs/module/page/", 200, "no documentation"),
	}
	for _, p := range pages {
		if strings.Contains(p, "<script") {
			t.Errorf("not escaped:\n%s", p)
		}
	}
	if body := e.shows(base+"docs/?q=NEW", 200, "Found: 1"); strings.Contains(body, "module/page") {
		t.Error("search does not filter")
	}
	e.shows(base+"docs/module/nope/", 404, "There is no module nope")
	e.shows(base+"docs/?version=9", 404)
	_, info := e.get("", "/api/galaxy/v3/plugin/ansible/content/published/collections/index/testns/web/")
	if info["download_count"] != float64(0) {
		t.Errorf("reading documentation counts as a download: %v", info["download_count"])
	}
}

func TestStartPageSources(t *testing.T) {
	start := func(e *env) string {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/", nil)
		req.Header.Set("Accept", "text/html")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}
	for _, anonymous := range []bool{true, false} {
		e := newEnv(t, map[string]any{"auth.anonymous_read": anonymous})
		if strings.Contains(start(e), "Mirror sources") {
			t.Error("shows sources without mirrors")
		}
		other := newEnv(t, nil)
		for name, source := range map[string]string{"good": other.srv.URL, "bad": other.srv.URL + "/nothing"} {
			if _, _, err := e.svc.SetMirror(context.Background(), model.MirrorCollection, "ns", name, service.MirrorSettings{Source: source}); err != nil {
				t.Fatal(err)
			}
		}
		if body := start(e); strings.Count(body, "Not tested yet") != map[bool]int{true: 2}[anonymous] {
			t.Errorf("before the test:\n%s", body)
		}
		e.svc.TestDueSources(context.Background())
		body := start(e)
		if !anonymous {
			if strings.Contains(body, other.srv.URL) {
				t.Error("shows the sources to everybody")
			}
			continue
		}
		for _, want := range []string{">Works<", "Does not work", "is not a Galaxy server", other.srv.URL + "/nothing/"} {
			if !strings.Contains(body, want) {
				t.Errorf("no %q in\n%s", want, body)
			}
		}
	}
}
