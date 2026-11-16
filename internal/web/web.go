// Package web serves the embedded viewer, which reads entities only through the public HTTP API.
package web

import (
	"embed"
	"net/http"
)

//go:embed index.html app.js
var files embed.FS

// Handler serves the viewer page at / and its script at /app.js.
func Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", serveFile("index.html"))
	mux.HandleFunc("GET /app.js", serveFile("app.js"))
	return mux
}

func serveFile(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeFileFS(w, r, files, name)
	}
}
