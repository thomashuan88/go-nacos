// Package version holds build information injected at link time.
package version

// Version is overridden with -ldflags "-X user-api/internal/version.Version=x.y.z".
var Version = "dev"
