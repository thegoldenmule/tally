package egress

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A followed redirect never carries the previous URL as Referer (for a
// calendar it is the secret ICS URL), and credentials never follow it to
// another host.
func TestRedirectStripsRefererAndForeignCredentials(t *testing.T) {
	type seen struct{ path, referer, auth string }
	var got []seen
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, seen{r.URL.Path, r.Header.Get("Referer"), r.Header.Get("Authorization")})
		switch r.URL.Path {
		case "/secret-token":
			http.Redirect(w, r, "/same-host", http.StatusFound)
		case "/same-host":
			port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
			http.Redirect(w, r, "http://localhost:"+port+"/other-host", http.StatusFound)
		}
	}))
	defer srv.Close()
	c := New([]AllowRule{{Source: "t", Host: "127.0.0.1"}, {Source: "t", Host: "localhost"}})
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/secret-token", nil)
	req.SetBasicAuth("me", "pw")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(got) != 3 {
		t.Fatalf("requests %+v", got)
	}
	for _, s := range got[1:] {
		if s.referer != "" {
			t.Fatalf("%s got Referer %q", s.path, s.referer)
		}
	}
	if got[1].auth == "" {
		t.Fatal("same-host redirect lost its credentials")
	}
	if got[2].auth != "" {
		t.Fatalf("other host got credentials %q", got[2].auth)
	}
}
