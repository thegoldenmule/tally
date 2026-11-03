package web

import (
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHandlerPlaceholderWhenUnbuilt(t *testing.T) {
	rec := httptest.NewRecorder()
	handler(fstest.MapFS{"dist/.gitkeep": {}}).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(rec.Body.String(), "UI not built") {
		t.Fatalf("unexpected body: %q", rec.Body.String())
	}
}

func TestHandlerCachingAndMethods(t *testing.T) {
	fsys := fstest.MapFS{
		"dist/app/index.html":       {Data: []byte("<html>app</html>")},
		"dist/app/assets/app-1a.js": {Data: []byte("console.log(1)")},
	}
	h := handler(fsys)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/assets/app-1a.js", nil))
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("asset: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("index: %q", rec.Header().Get("Cache-Control"))
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/", nil))
	if rec.Code != 405 {
		t.Fatalf("POST: %d", rec.Code)
	}
	_ = Built() // either answer is fine; it must not panic
}

func TestHandlerServesBuiltApp(t *testing.T) {
	fsys := fstest.MapFS{"dist/app/index.html": {Data: []byte("<html>app</html>")}}
	rec := httptest.NewRecorder()
	handler(fsys).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(rec.Body.String(), "app") || strings.Contains(rec.Body.String(), "UI not built") {
		t.Fatalf("unexpected body: %q", rec.Body.String())
	}
}
