// Package web holds the dashboard single-page app and embeds its built assets
// into the binary, so distribution stays exactly what it was: one file with no
// runtime dependencies. Only the build gained a step, not the artifact.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Dist is the built SPA, rooted so that "index.html" is at the top. It returns
// nil when the bundle has not been built, which lets `go build` and `go test`
// work on a checkout that has never run the frontend build; the server then
// serves a short page explaining how to build it rather than 404ing.
func Dist() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil
	}
	return sub
}
