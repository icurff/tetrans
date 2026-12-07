// Package web serves the built dashboard embedded in the application binary.
package web

import (
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
)

//go:embed all:dist
var assets embed.FS

// Handler serves dashboard assets. A nonempty directory overrides the embedded
// assets, which is useful during development. API routes must be registered
// separately before the dashboard catch-all.
func Handler(directory string) (http.Handler, error) {
	var files fs.FS
	if directory != "" {
		files = os.DirFS(directory)
	} else {
		var err error
		files, err = fs.Sub(assets, "dist")
		if err != nil {
			return nil, err
		}
	}
	if _, err := fs.Stat(files, "index.html"); err != nil {
		return nil, fmt.Errorf("dashboard assets missing: build the frontend first: %w", err)
	}
	server := http.FileServer(http.FS(files))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name == "." {
			name = "index.html"
		}
		if _, err := fs.Stat(files, name); err != nil && !strings.Contains(path.Base(name), ".") {
			clone := r.Clone(r.Context())
			clone.URL.Path = "/"
			server.ServeHTTP(w, clone)
			return
		}
		server.ServeHTTP(w, r)
	}), nil
}
