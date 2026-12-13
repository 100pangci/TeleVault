// Package web serves only the compiled, local Vue application.
package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed dist
var bundle embed.FS

func Handler() http.Handler {
	root, _ := fs.Sub(bundle, "dist")
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path[len(r.URL.Path)-1] == '/' {
			http.NotFound(w, r)
			return
		}
		if _, err := fs.Stat(root, "index.html"); err != nil {
			http.Error(w, "Build web assets before compiling TeleVault", 503)
			return
		}
		files.ServeHTTP(w, r)
	})
}
