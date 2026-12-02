// Package version reports the version of the james binary.
//
// Version() is the single source of truth for `james version`. It is never
// empty and never invents a release number: the -ldflags -X stamp wins, then
// the module version debug.ReadBuildInfo reports, then the "(devel)" sentinel.
package version

import "runtime/debug"

// stamped is the build-time override from -ldflags -X. It is unexported so the
// only way to set it is the linker flag; an empty value means no override.
var stamped string

// Version returns the version for this build: the -ldflags -X override, then
// the module version embedded by debug.ReadBuildInfo, then "(devel)". It never
// invents a release number (D11 is still open).
func Version() string {
	if stamped != "" {
		return stamped
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
	}
	return "(devel)"
}
