package web

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"html/template"
	"net/http"
)

//go:embed static/view.js
var viewScript string

//go:embed static/view.css
var viewStyle string

func viewScriptHash() string {
	sum := sha256.Sum256([]byte(viewScript))
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}

// ViewHead provides only public, static presentation resources.
func ViewHead() template.HTML {
	return template.HTML(`<link rel="stylesheet" href="/ui/view.css"><script src="/ui/view.js" integrity="` + viewScriptHash() + `"></script>`)
}

// ViewScriptPolicy permits exactly the version of the switch script shipped here.
func ViewScriptPolicy() string { return "script-src '" + viewScriptHash() + "'" }

// ViewAssets serves only the presentation resources, with no dashboard data.
func ViewAssets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body string
	switch r.URL.Path {
	case "/ui/view.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		body = viewScript
	case "/ui/view.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		body = viewStyle
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(body))
	}
}
