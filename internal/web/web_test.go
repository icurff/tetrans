package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHandlerServesAssetsAndClientRoutes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("dashboard"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.js"), []byte("script"), 0600); err != nil {
		t.Fatal(err)
	}
	handler, err := Handler(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path   string
		status int
		body   string
	}{
		{"/", http.StatusOK, "dashboard"},
		{"/transfers", http.StatusOK, "dashboard"},
		{"/app.js", http.StatusOK, "script"},
		{"/missing.js", http.StatusNotFound, "404"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.body) {
				t.Fatalf("status %d, body %q", response.Code, response.Body.String())
			}
		})
	}
}

func TestHandlerRequiresDashboardBuild(t *testing.T) {
	if _, err := Handler(t.TempDir()); err == nil {
		t.Fatal("expected error for missing index.html")
	}
}
