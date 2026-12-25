// Package web holds the page's files, compressed, inside the program.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Assets returns the page's files, each stored as name.gz.
func Assets() fs.FS {
	s, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return s
}
