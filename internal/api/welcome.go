package api

import (
	"html/template"
	"net/http"
	"strings"

	"github.com/jvzantvoort/gogalaxy/internal/api/httpx"
)

var welcomePage = template.Must(template.New("welcome").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>gogalaxy</title>
<style>
:root { color-scheme: light dark }
body { font: 1rem/1.5 system-ui, sans-serif; max-width: 42rem; margin: 3rem auto; padding: 0 1rem }
pre { padding: 1rem; overflow-x: auto; border: 1px solid; border-radius: .25rem }
</style>
</head>
<body>
<h1>gogalaxy</h1>
<p>This is an Ansible Galaxy server. Use it with <code>ansible-galaxy</code>, by putting this in <code>ansible.cfg</code>:</p>
<pre>[galaxy]
server_list = gogalaxy

[galaxy_server.gogalaxy]
url = {{.URL}}
token = &lt;token&gt;</pre>
<p>{{if .Anonymous}}Without a token you can install collections and roles, but not publish them; leave out the <code>token</code> line.{{else}}A token is required.{{end}}
The administrator of this server can create a token for you.</p>
</body>
</html>
`))

// welcome explains the server to people who open its address in a browser.
// Other clients get a 404: ansible-galaxy then tries /api/.
func (h *rootHandler) welcome(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Vary", "Accept")
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		httpx.V3Error(w, http.StatusNotFound, "not_found", "Not found.", "")
		return
	}
	cfg := h.svc.Cfg
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	_ = welcomePage.Execute(w, struct {
		URL       string
		Anonymous bool
	}{httpx.BaseURL(r, cfg) + cfg.API.Prefix + "/", cfg.Auth.AnonymousRead})
}
