// Package buildinfo says which build is running.
package buildinfo

// Version is the release, without the "erd-v" of its tag.
//
// It is a var and not a const because the linker can only overwrite variables. The
// release workflow builds with -ldflags "-X .../internal/buildinfo.Version=0.2.0".
// Every other build keeps this value and counts as a dev build.
var Version = "0.0.0"

// Dev is true for a build that did not come from a release.
func Dev() bool { return Version == "0.0.0" }

// Name is what the window and the launcher are called.
func Name() string {
	if Dev() {
		return "Drizzle ERD (dev)"
	}
	return "Drizzle ERD"
}

// ID is the GTK application ID. The dock matches a window to its launcher by it, so
// it must equal the name of the .desktop file that the scripts folder installs. A dev
// build has its own, which lets it sit beside a released copy.
func ID() string {
	if Dev() {
		return "com.tigawanna.drizzle-erd.dev"
	}
	return "com.tigawanna.drizzle-erd"
}
