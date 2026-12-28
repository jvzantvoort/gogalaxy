package api

import (
	"bytes"
	"cmp"
	"embed"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jvzantvoort/gogalaxy/internal/api/httpx"
	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/service"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
)

//go:embed pages/*.html
var pageFiles embed.FS

// pages holds one template set per page, each with the shared layout.
var pages = func() map[string]*template.Template {
	out := map[string]*template.Template{}
	for _, name := range []string{"welcome", "browse", "collection", "role", "error"} {
		out[name] = template.Must(template.New("layout.html").Funcs(template.FuncMap{
			"date": func(t time.Time) string { return t.Format(time.DateOnly) },
			"join": strings.Join,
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

func (h *rootHandler) render(w http.ResponseWriter, r *http.Request, status int, name, title string, data any) {
	base := ""
	if u, err := url.Parse(h.svc.Cfg.Server.PublicURL); err == nil {
		base = strings.TrimSuffix(u.Path, "/")
	}
	var buf bytes.Buffer
	if err := pages[name].Execute(&buf, page{Title: title, Base: base, Data: data}); err != nil {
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
	r.Get("/roles/{namespace}/{name}/", h.browseRole)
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
	matches := func(texts ...string) bool {
		all := strings.ToLower(strings.Join(texts, " "))
		return !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(all, word) })
	}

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

func (h *rootHandler) browseCollection(w http.ResponseWriter, r *http.Request) {
	repo, namespace, name := chi.URLParam(r, "repo"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name")
	col, err := h.svc.GetCollection(r.Context(), nil, repo, namespace, name)
	if err != nil {
		h.renderError(w, r, err)
		return
	}
	versions, err := h.svc.ListVersions(r.Context(), nil, repo, namespace, name)
	if err != nil {
		h.renderError(w, r, err)
		return
	}
	shown := service.HighestVersion(versions)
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
	h.render(w, r, http.StatusOK, "collection", namespace+"."+name, map[string]any{
		"Collection": col, "Versions": versions, "Shown": shown, "Repo": repo,
	})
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
	h.render(w, r, http.StatusOK, "welcome", "gogalaxy", struct {
		URL       string
		Anonymous bool
	}{httpx.BaseURL(r, cfg) + cfg.API.Prefix + "/", cfg.Auth.AnonymousRead})
}
