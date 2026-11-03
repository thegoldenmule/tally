package update

import "testing"

func TestVersionOrder(t *testing.T) {
	// Ascending by semver.org precedence (§11 example plus build metadata).
	asc := []string{
		"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2",
		"1.0.0-beta.11", "1.0.0-rc.1", "v1.0.0", "1.0.1", "1.1.0-snapshot+ac90229", "1.1.0", "2.0.0",
	}
	for i := range asc {
		for j := range asc {
			a, okA := parseVersion(asc[i])
			b, okB := parseVersion(asc[j])
			if !okA || !okB {
				t.Fatalf("parse %q %q", asc[i], asc[j])
			}
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := a.compare(b); got != want {
				t.Errorf("compare(%s, %s) = %d, want %d", asc[i], asc[j], got, want)
			}
		}
	}
	if a, _ := parseVersion("1.0.0+a"); a.compare(version{major: 1}) != 0 {
		t.Fatal("build metadata must not affect precedence")
	}
	for _, bad := range []string{"", "dev", "37dc284", "1.0", "1.0.0.0", "01.0.0", "1.0.0-", "1.0.0-a..b", "a.b.c"} {
		if _, ok := parseVersion(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}
