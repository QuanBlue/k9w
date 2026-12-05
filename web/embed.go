// Package web embeds the built frontend (web/dist) into the binary.
//
// web/dist/.gitkeep is tracked so that `go build` and `go vet` work on a fresh
// checkout before the frontend has been built.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// subFS is fs.Sub; a var so a test can make it fail.
var subFS = fs.Sub

// FS returns the built frontend rooted at the dist directory.
func FS() fs.FS {
	sub, err := subFS(dist, "dist")
	if err != nil {
		// Cannot happen: "dist" is a fixed, embedded directory.
		panic(err)
	}
	return sub
}

// Built reports whether a real frontend build is embedded.
func Built() bool {
	_, err := fs.Stat(dist, "dist/index.html")
	return err == nil
}
