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

func TestHandlerServesBuiltApp(t *testing.T) {
	fsys := fstest.MapFS{"dist/app/index.html": {Data: []byte("<html>app</html>")}}
	rec := httptest.NewRecorder()
	handler(fsys).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(rec.Body.String(), "app") || strings.Contains(rec.Body.String(), "UI not built") {
		t.Fatalf("unexpected body: %q", rec.Body.String())
	}
}
