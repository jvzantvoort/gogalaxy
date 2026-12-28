package api

import (
	"bytes"
	"cmp"
	"embed"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jvzantvoort/gogalaxy/internal/api/httpx"
	"github.com/jvzantvoort/gogalaxy/internal/docs"
	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/service"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
)

//go:embed pages/*.html
var pageFiles embed.FS

// pages holds one template set per page, each with the shared layout.
var pages = func() map[string]*template.Template {
	out := map[string]*template.Template{}
	for _, name := range []string{"welcome", "browse", "collection", "docs", "plugin", "role", "error"} {
		out[name] = template.Must(template.New("layout.html").Funcs(template.FuncMap{
			"date": func(t time.Time) string { return t.Format(time.DateOnly) },
			"join": strings.Join,
			"time": func(t time.Time) string { return t.Local().Format("2006-01-02 15:04 MST") },
		}).ParseFS(pageFiles, "pages/layout.html", "pages/"+name+".html"))
	}
	return out
}()

// browsePageSize is the number of items on one page of the list.
const browsePageSize = 50

// page is the data of every template.
type page struct {
	Title string
	// Base is the path of the server, for links; usually empty.
	Base string
	Data any
}

// base returns the path of the server in its public URL.
func (h *rootHandler) base() string {
	u, err := url.Parse(h.svc.Cfg.Server.PublicURL)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(u.Path, "/")
}

func (h *rootHandler) render(w http.ResponseWriter, r *http.Request, status int, name, title string, data any) {
	var buf bytes.Buffer
	if err := pages[name].Execute(&buf, page{Title: title, Base: h.base(), Data: data}); err != nil {
		slog.Error("rendering page", "path", r.URL.Path, "error", err)
		http.Error(w, "Internal server error.", http.StatusInternalServerError)
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

func (h *rootHandler) renderError(w http.ResponseWriter, r *http.Request, err error) {
	if service.KindOf(err) == service.KindNotFound {
		h.render(w, r, http.StatusNotFound, "error", "Not found", err.Error())
		return
	}
	slog.Error("browsing", "path", r.URL.Path, "error", err)
	h.render(w, r, http.StatusInternalServerError, "error", "Something went wrong", "The log of the server has the details.")
}

// browseRoutes serves read-only pages with the stored content. They have no
// login: a browser would send it along with requests that other sites make to
// the API. They are therefore only available with anonymous read access.
func (h *rootHandler) browseRoutes(r chi.Router) {
	r.Get("/", h.browse)
	r.Get("/collections/{repo}/{namespace}/{name}/", h.browseCollection)
	r.Get("/collections/{repo}/{namespace}/{name}/docs/", h.browseDocs)
	r.Get("/collections/{repo}/{namespace}/{name}/docs/{type}/{plugin}/", h.browsePlugin)
	r.Get("/roles/{namespace}/{name}/", h.browseRole)
}

// containsAll reports whether every one of the lower case words is in texts.
func containsAll(words []string, texts ...string) bool {
	all := strings.ToLower(strings.Join(texts, " "))
	return !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(all, word) })
}

type browseItem struct {
	Role                  bool
	Repo, Namespace, Name string
	Version, Description  string
	Deprecated            bool
	Downloads             int64
}

func (h *rootHandler) browse(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	words := strings.Fields(strings.ToLower(query))
	matches := func(texts ...string) bool { return containsAll(words, texts...) }

	var items []browseItem
	hits, err := h.svc.SearchVersions(r.Context(), nil, h.svc.Cfg.Content.Repositories, func(_ string, hit storage.SearchHit) bool {
		v := hit.Version
		return hit.Highest && matches(v.FQCN(), v.Metadata.Description, strings.Join(v.Metadata.Tags, " "))
	})
	if err != nil {
		h.renderError(w, r, err)
		return
	}
	for repo, list := range hits {
		for _, hit := range list {
			v := hit.Version
			items = append(items, browseItem{
				Repo: repo, Namespace: v.Namespace, Name: v.Name, Version: v.Version, Description: v.Metadata.Description,
				Deprecated: hit.Collection.Deprecated, Downloads: hit.Collection.DownloadCount,
			})
		}
	}
	if h.svc.Cfg.Content.EnableLegacyRoles {
		roles, err := h.svc.ListRoles(r.Context(), nil, service.RoleFilter{})
		if err != nil {
			h.renderError(w, r, err)
			return
		}
		for _, role := range roles {
			if matches(role.Namespace+"."+role.Name, role.Description, strings.Join(role.Tags, " ")) {
				items = append(items, browseItem{
					Role: true, Namespace: role.Namespace, Name: role.Name, Description: role.Description, Downloads: role.DownloadCount,
				})
			}
		}
	}
	slices.SortFunc(items, func(a, b browseItem) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Repo, b.Repo))
	})

	total := len(items)
	last := max(1, (total+browsePageSize-1)/browsePageSize)
	n, _ := strconv.Atoi(r.URL.Query().Get("page"))
	n = min(max(n, 1), last)
	items = items[(n-1)*browsePageSize : min(n*browsePageSize, total)]
	h.render(w, r, http.StatusOK, "browse", "Collections and roles", map[string]any{
		"Items": items, "Total": total, "Query": query, "Page": n, "Last": last, "Previous": n - 1, "Next": n + 1,
		"ManyRepos": len(h.svc.Cfg.Content.Repositories) > 1,
	})
}

// shownVersion returns the collection in the URL with its versions, and the
// version that is asked for or else the highest. It returns ok false after
// answering the request with an error.
func (h *rootHandler) shownVersion(w http.ResponseWriter, r *http.Request) (
	col *model.Collection, versions []*model.CollectionVersion, shown *model.CollectionVersion, ok bool) {
	repo, namespace, name := chi.URLParam(r, "repo"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name")
	col, err := h.svc.GetCollection(r.Context(), nil, repo, namespace, name)
	if err != nil {
		h.renderError(w, r, err)
		return
	}
	versions, err = h.svc.ListVersions(r.Context(), nil, repo, namespace, name)
	if err != nil {
		h.renderError(w, r, err)
		return
	}
	shown = service.HighestVersion(versions)
	if want := r.URL.Query().Get("version"); want != "" {
		i := slices.IndexFunc(versions, func(v *model.CollectionVersion) bool { return v.Version == want })
		if i < 0 {
			h.render(w, r, http.StatusNotFound, "error", "Not found", "Version "+want+" of "+namespace+"."+name+" not found.")
			return
		}
		shown = versions[i]
	}
	if shown == nil { // deleted since GetCollection
		h.render(w, r, http.StatusNotFound, "error", "Not found", namespace+"."+name+" has no versions.")
		return
	}
	return col, versions, shown, true
}

func (h *rootHandler) browseCollection(w http.ResponseWriter, r *http.Request) {
	col, versions, shown, ok := h.shownVersion(w, r)
	if !ok {
		return
	}
	repo := chi.URLParam(r, "repo")
	data := map[string]any{"Collection": col, "Versions": versions, "Shown": shown, "Repo": repo}
	// The page is useful without documentation too.
	if d, err := h.svc.CollectionDocs(r.Context(), nil, repo, shown.Namespace, shown.Name, shown.Version); err == nil {
		data["Contents"] = summary(d)
		if readme, err := docs.Markdown(d.Readme); err == nil && strings.EqualFold(path.Ext(d.ReadmeName), ".md") {
			data["Readme"] = readme
		} else {
			data["ReadmeText"] = d.Readme
		}
	}
	h.render(w, r, http.StatusOK, "collection", shown.FQCN(), data)
}

// summary counts the entries, as in "3 modules, 1 filter plugin".
func summary(d *docs.Docs) string {
	var out []string
	for i := 0; i < len(d.Entries); {
		typ, n := d.Entries[i].Type, 0
		for ; i < len(d.Entries) && d.Entries[i].Type == typ; i++ {
			n++
		}
		if typ != "module" && typ != "role" {
			typ += " plugin"
		}
		if n > 1 {
			typ += "s"
		}
		out = append(out, strconv.Itoa(n)+" "+typ)
	}
	return strings.Join(out, ", ")
}

// docsView is the data of the documentation pages.
type docsView struct {
	*docs.Entry
	Version *model.CollectionVersion
	Query   string
	Groups  []docsGroup
	Total   int

	path    string // of the documentation of this collection
	entries *docs.Docs
}

type docsGroup struct {
	Type    string
	Entries []*docs.Entry
}

// Link returns the address of an entry.
func (v docsView) Link(typ, name string) string {
	return v.path + url.PathEscape(typ) + "/" + url.PathEscape(name) + "/?version=" + url.QueryEscape(v.Version.Version)
}

// Up returns the address of the list.
func (v docsView) Up() string { return v.path + "?version=" + url.QueryEscape(v.Version.Version) }

// Collection returns the address of the collection.
func (v docsView) Collection() string {
	return strings.TrimSuffix(v.path, "docs/") + strings.TrimPrefix(v.Up(), v.path)
}

// Action returns the address for the search form.
func (v docsView) Action() string { return v.path }

// HTML renders Ansible markup, with links to plugins of this collection.
func (v docsView) HTML(s string) template.HTML {
	return docs.HTML(s, func(typ, name string) string {
		short, ok := strings.CutPrefix(name, v.Version.FQCN()+".")
		if !ok || v.entries.Find(typ, short) == nil {
			return ""
		}
		return v.Link(typ, short)
	})
}

// With returns the data for the template that shows options or, with values
// set, returned values.
func (v docsView) With(options []docs.Option, values bool) any {
	return struct {
		View    docsView
		Options []docs.Option
		Values  bool
	}{v, options, values}
}

// docsFor returns the view for the version in the URL, or ok false after
// answering the request with an error.
func (h *rootHandler) docsFor(w http.ResponseWriter, r *http.Request) (v docsView, ok bool) {
	_, _, shown, ok := h.shownVersion(w, r)
	if !ok {
		return v, false
	}
	repo := chi.URLParam(r, "repo")
	d, err := h.svc.CollectionDocs(r.Context(), nil, repo, shown.Namespace, shown.Name, shown.Version)
	if err != nil {
		h.renderError(w, r, err)
		return v, false
	}
	return docsView{Version: shown, entries: d, path: h.base() + "/browse/collections/" + repo + "/" + shown.Namespace + "/" + shown.Name + "/docs/"}, true
}

func (h *rootHandler) browseDocs(w http.ResponseWriter, r *http.Request) {
	v, ok := h.docsFor(w, r)
	if !ok {
		return
	}
	v.Query = strings.TrimSpace(r.URL.Query().Get("q"))
	words := strings.Fields(strings.ToLower(v.Query))
	for _, e := range v.entries.Entries {
		if !containsAll(words, e.Name, e.Short, e.Type) {
			continue
		}
		v.Total++
		if n := len(v.Groups); n == 0 || v.Groups[n-1].Type != e.Type {
			v.Groups = append(v.Groups, docsGroup{Type: e.Type})
		}
		g := &v.Groups[len(v.Groups)-1]
		g.Entries = append(g.Entries, e)
	}
	h.render(w, r, http.StatusOK, "docs", "Documentation of "+v.Version.FQCN(), v)
}

func (h *rootHandler) browsePlugin(w http.ResponseWriter, r *http.Request) {
	v, ok := h.docsFor(w, r)
	if !ok {
		return
	}
	typ, name := chi.URLParam(r, "type"), chi.URLParam(r, "plugin")
	if unescaped, err := url.PathUnescape(name); err == nil {
		name = unescaped
	}
	if v.Entry = v.entries.Find(typ, name); v.Entry == nil {
		h.render(w, r, http.StatusNotFound, "error", "Not found", "There is no "+typ+" "+name+" in "+v.Version.FQCN()+" "+v.Version.Version+".")
		return
	}
	h.render(w, r, http.StatusOK, "plugin", v.Version.FQCN()+"."+name, v)
}

func (h *rootHandler) browseRole(w http.ResponseWriter, r *http.Request) {
	role, err := h.svc.GetRole(r.Context(), nil, chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
	if err != nil {
		h.renderError(w, r, err)
		return
	}
	h.render(w, r, http.StatusOK, "role", role.Namespace+"."+role.Name, role)
}

// welcome explains the server to people who open its address in a browser.
// Other clients get a 404: ansible-galaxy then tries /api/.
func (h *rootHandler) welcome(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Vary", "Accept")
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		httpx.V3Error(w, http.StatusNotFound, "not_found", "Not found.", "")
		return
	}
	cfg := h.svc.Cfg
	var sources []service.SourceStatus
	if cfg.Auth.AnonymousRead { // otherwise not everybody's business
		var err error
		if sources, err = h.svc.Sources(r.Context()); err != nil {
			slog.Error("listing mirror sources", "error", err)
		}
	}
	h.render(w, r, http.StatusOK, "welcome", "gogalaxy", struct {
		URL       string
		Anonymous bool
		Sources   []service.SourceStatus
	}{httpx.BaseURL(r, cfg) + cfg.API.Prefix + "/", cfg.Auth.AnonymousRead, sources})
}
