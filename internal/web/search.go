package web

import (
	"bytes"
	"net/http"
	"regexp"
	"sort"
)

type targetSearchResults struct {
	Query            string
	Error            string
	Matches          []TargetNode
	CurrentHierarchy string
	Nav              navigationView
}

func (d *Dashboard) renderTargetSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	data := targetSearchResults{Query: r.URL.Query().Get("filter"), CurrentHierarchy: r.URL.Query().Get("hierarchy")}
	d.mu.RLock()
	tree, _, _, validHierarchy := d.visibleTargetTreeLocked(data.CurrentHierarchy)
	d.mu.RUnlock()
	if !validHierarchy {
		http.Error(w, "unknown target hierarchy", http.StatusBadRequest)
		return
	}
	data.Nav, _ = d.navigation(data.CurrentHierarchy, "", "", "")
	switch {
	case len(data.Query) > 256:
		data.Error = "Search is limited to 256 bytes."
	case data.Query != "":
		d.mu.RLock()
		expression := data.Query
		if d.literalSearch {
			expression = regexp.QuoteMeta(expression)
		}
		d.mu.RUnlock()
		filter, err := regexp.Compile("(?i)" + expression)
		if err != nil {
			data.Error = "Invalid search expression."
			break
		}
		for _, node := range tree {
			if !node.Hidden && !node.HierarchyHeader && (filter.MatchString(node.Label) || filter.MatchString(node.Title)) {
				data.Matches = append(data.Matches, node)
			}
		}
		sort.SliceStable(data.Matches, func(i, j int) bool {
			return data.Matches[i].Label < data.Matches[j].Label
		})
	}
	name := "target-search-page.html"
	if r.Header.Get("HX-Request") == "true" {
		name = "target-search-results.html"
	}
	var body bytes.Buffer
	if err := templates.ExecuteTemplate(&body, name, data); err != nil {
		http.Error(w, "failed to render target search", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body.Bytes())
}
