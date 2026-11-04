package sources

import (
	"slices"
	"testing"
)

func TestNormalizeHosts(t *testing.T) {
	got, err := NormalizeHosts([]string{" P01-CalDAV.icloud.com ", "", "p01-caldav.icloud.com", "*.Example.com", "*.googleusercontent.com"})
	if err != nil || !slices.Equal(got, []string{"p01-caldav.icloud.com", "*.example.com", "*.googleusercontent.com"}) {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"*.com", "*.uk", "*.co.uk", "*.com.au", "*", "*.", "a/b", "user@host", "host:443", "a..b", "*.*.example.com", ".example.com"} {
		if _, err := NormalizeHosts([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
