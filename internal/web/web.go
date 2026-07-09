// Package web embeds the static dashboard assets into the binary so the gateway
// ships as a single self-contained executable.
package web

import (
	"embed"
	"io/fs"
)

//go:embed static
var files embed.FS

// FS returns the dashboard file system rooted at the static directory.
func FS() fs.FS {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		panic(err) // embedded path is a compile-time constant; this cannot fail
	}
	return sub
}
