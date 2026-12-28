package api

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"net/http"
	"path"
	"time"

	"github.com/go-chi/chi/v5"
)

//go:embed assets
var assetFiles embed.FS

// assetRoutes serves the images of the web pages. They are public, like the
// welcome page.
func assetRoutes(r chi.Router) {
	// Browsers ask for this path by themselves.
	r.Get("/favicon.ico", asset("galaxy-favicon.ico", "image/x-icon"))
	r.Get("/assets/galaxy-favicon.png", asset("galaxy-favicon.png", "image/png"))
	r.Get("/assets/galaxy-main.png", asset("galaxy-main.png", "image/png"))
}

func asset(name, contentType string) http.HandlerFunc {
	data, err := assetFiles.ReadFile(path.Join("assets", name))
	if err != nil {
		panic(err) // not part of the build
	}
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	return func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", contentType)
		h.Set("Cache-Control", "public, max-age=86400")
		h.Set("ETag", etag)
		h.Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	}
}
