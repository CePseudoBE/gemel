// Package web serves the embedded viewer, which reads entities only through the public HTTP API.
package web

import (
	"embed"
	"net/http"
)

//go:embed index.html app.css app.js building.js files.js chart.js view3d.js three.js icon.svg
var files embed.FS

// Handler serves the viewer page at / and the files it loads.
func Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", serveFile("index.html", "text/html; charset=utf-8"))
	mux.HandleFunc("GET /app.js", serveFile("app.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /building.js", serveFile("building.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /files.js", serveFile("files.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /view3d.js", serveFile("view3d.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /three.js", serveFile("three.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /chart.js", serveFile("chart.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /app.css", serveFile("app.css", "text/css; charset=utf-8"))
	mux.HandleFunc("GET /icon.svg", serveFile("icon.svg", "image/svg+xml"))
	return mux
}

// contentSecurityPolicy allows blob: because the images inside a 3D file have no other address.
const contentSecurityPolicy = "default-src 'self'; img-src 'self' blob:; connect-src 'self' blob:"

// serveFile sets contentType itself because Go derives it from the Windows registry there.
func serveFile(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeFileFS(w, r, files, name)
	}
}
