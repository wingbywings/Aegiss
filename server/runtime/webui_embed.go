//go:build embedui

package runtimeapi

import (
	"embed"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
)

//go:embed all:webui/dist
var webuiDist embed.FS

func (a *aegissAPI) attachConsole(mux *http.ServeMux) {
	root, err := fs.Sub(webuiDist, "webui/dist")
	if err != nil {
		panic(err)
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/tasks/", http.StatusTemporaryRedirect)
	})
	// Old Run IDs and ReAct exploration IDs are independent sequences.
	// Preserve only the project and an equivalent destination for bookmarks.
	redirectBookmark := func(w http.ResponseWriter, r *http.Request) {
		target := "/tasks/"
		query := url.Values{}
		if id, err := strconv.ParseInt(r.URL.Query().Get("project"), 10, 64); err == nil && id > 0 {
			query.Set("project", strconv.FormatInt(id, 10))
		}
		switch r.URL.Query().Get("view") {
		case "llm":
			target = "/settings/"
			query.Set("tab", "llm")
		case "mcp":
			target = "/skills/"
			query.Set("tab", "mcp")
		case "sandbox":
			target = "/settings/"
			query.Set("tab", "sandbox")
		case "settings":
			target = "/settings/"
			query.Set("tab", "instance")
		case "agents":
			target = "/settings/"
			query.Set("tab", "agents")
		case "chat":
			target = "/chat/"
		case "skills":
			target = "/skills/"
		case "notify", "automation", "approvals":
			target = "/approvals/"
		}
		if len(query) != 0 {
			target += "?" + query.Encode()
		}
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
	}
	mux.HandleFunc("GET /workbench", redirectBookmark)
	mux.HandleFunc("GET /workbench/{$}", redirectBookmark)
	mux.HandleFunc("GET /aegiss-sw.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Service-Worker-Allowed", "/")
		http.ServeFileFS(w, r, root, "aegiss-sw.js")
	})
	for _, file := range []string{"aegiss.webmanifest", "aegiss-icon-192.png", "aegiss-icon-512.png"} {
		mux.HandleFunc("GET /"+file, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, root, file)
		})
	}
	mux.Handle("GET /_next/static/", http.FileServerFS(root))

	// Serve statically exported Next.js routes and clean static files
	// without shadowing any /api/* routes.
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
			http.NotFound(w, r)
			return
		}
		clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if clean == "" || clean == "." {
			http.Redirect(w, r, "/tasks/", http.StatusTemporaryRedirect)
			return
		}
		if info, err := fs.Stat(root, clean); err == nil && !info.IsDir() {
			http.ServeFileFS(w, r, root, clean)
			return
		}
		idx := path.Join(clean, "index.html")
		if info, err := fs.Stat(root, idx); err == nil && !info.IsDir() {
			http.ServeFileFS(w, r, root, idx)
			return
		}
		http.NotFound(w, r)
	})
}
