//go:build embed_frontend

package main

import (
	"embed"
	"io/fs"

	"github.com/egoist/mygo"
)

//go:embed all:dist
var embeddedDist embed.FS

func init() {
	sub, err := fs.Sub(embeddedDist, "dist")
	if err == nil {
		mygo.SetFrontend(sub)
	}
}
