//go:build windows
// +build windows

package insim

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestInstallKeepsNewer: a newer copy (another program on a newer SDK
// installed it) is left as it is, so two programs don't replace each
// other's copy at every start; InstallForce replaces it; a copy with no
// readable version is replaced.
func TestInstallKeepsNewer(t *testing.T) {
	pk := t.TempDir()
	if err := Install(pk); err != nil {
		t.Fatal(err)
	}
	man := filepath.Join(Dir(pk), "manifest.json")
	cur, _ := os.ReadFile(man)
	setVersion := func(v string) {
		t.Helper()
		_ = os.WriteFile(man, []byte(strings.Replace(string(cur), `"package_version": "`+PackageVersion+`"`, `"package_version": "`+v+`"`, 1)), 0o644)
		if Installed(pk) != v {
			t.Fatalf("the test's version not written: %q", Installed(pk))
		}
	}
	setVersion("99.0.0")
	if err := Install(pk); err != nil {
		t.Fatal(err)
	}
	if Installed(pk) != "99.0.0" {
		t.Fatalf("a newer copy was replaced: %q", Installed(pk))
	}
	if err := InstallForce(pk); err != nil {
		t.Fatal(err)
	}
	if Installed(pk) != PackageVersion {
		t.Fatalf("InstallForce left %q", Installed(pk))
	}
	setVersion("beta")
	if err := Install(pk); err != nil {
		t.Fatal(err)
	}
	if Installed(pk) != PackageVersion {
		t.Fatalf("an unreadable version was kept: %q", Installed(pk))
	}
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
		ok   bool
	}{
		{"1.0.0", "1.0.0", 0, true},
		{"1.0.1", "1.0.0", 1, true},
		{"1.2", "1.2.0", 0, true},
		{"1.10.0", "1.9.0", 1, true},
		{"0.9.0", "1.0.0", -1, true},
		{"beta", "1.0.0", 0, false},
		{"", "1.0.0", 0, false},
	} {
		got, ok := compareVersions(c.a, c.b)
		if got != c.want || ok != c.ok {
			t.Errorf("compareVersions(%q, %q) = %d, %v; want %d, %v", c.a, c.b, got, ok, c.want, c.ok)
		}
	}
}
