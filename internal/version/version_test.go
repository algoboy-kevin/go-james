package version

import (
	"runtime/debug"
	"testing"
)

// TestVersionPrefersStampedValue proves the -ldflags -X override wins over the
// build info: the whole point of the fallback is that a release can stamp a
// version without changing debug.ReadBuildInfo's own value.
func TestVersionPrefersStampedValue(t *testing.T) {
	old := stamped
	stamped = "9.9.9-stamped"
	defer func() { stamped = old }()

	if got := Version(); got != "9.9.9-stamped" {
		t.Fatalf("Version() with stamp = %q, want %q", got, "9.9.9-stamped")
	}
}

// TestVersionFallsBackToBuildInfo pins the no-stamp path: the result is either
// the module version embedded by debug.ReadBuildInfo or the "(devel)" sentinel.
func TestVersionFallsBackToBuildInfo(t *testing.T) {
	if stamped != "" {
		t.Skip("build was stamped; the fallback is not exercised")
	}
	want := "(devel)"
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			want = v
		}
	}
	if got := Version(); got != want {
		t.Fatalf("Version() = %q, want %q", got, want)
	}
}

// TestVersionIsNotEmpty pins the public contract: a version is always printed,
// never an empty envelope field.
func TestVersionIsNotEmpty(t *testing.T) {
	if got := Version(); got == "" {
		t.Fatal("Version() = empty, want a non-empty fallback")
	}
}
