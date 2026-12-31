package web

import (
	"bytes"
	"net/http"
	"strconv"
)

type liveView struct {
	Nav              navigationView
	Cards            []card
	CurrentHierarchy string
	Page             int
	PreviousPage     int
	NextPage         int
}

func (d *Dashboard) renderLive(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	hierarchy := r.URL.Query().Get("hierarchy")
	page := 1
	if text := r.URL.Query().Get("page"); text != "" {
		var err error
		page, err = strconv.Atoi(text)
		if err != nil || page < 1 {
			http.Error(w, "invalid page", http.StatusBadRequest)
			return
		}
	}
	d.mu.RLock()
	_, hidden, _, valid := d.visibleTargetTreeLocked(hierarchy)
	layout := d.layout
	size := 9
	if layout != nil && layout.IndexColumns > 0 && layout.IndexRows > 0 {
		if layout.IndexColumns > int(^uint(0)>>1)/layout.IndexRows {
			d.mu.RUnlock()
			http.Error(w, "invalid index grid", http.StatusInternalServerError)
			return
		}
		size = layout.IndexColumns * layout.IndexRows
	}
	d.mu.RUnlock()
	if !valid {
		http.Error(w, "unknown target hierarchy", http.StatusBadRequest)
		return
	}
	cards := d.cards()
	visible := cards[:0]
	for _, c := range cards {
		if !hidden[c.Source] {
			visible = append(visible, c)
		}
	}
	pages := 1
	if len(visible) > 0 {
		pages = (len(visible)-1)/size + 1
	}
	if page > pages {
		page = pages
	}
	start := (page - 1) * size
	end := len(visible)
	if size < end-start {
		end = start + size
	}
	nav, _ := d.navigation(hierarchy, "", "", "live")
	nav.RefreshNavigation = true
	view := liveView{Nav: nav, Cards: visible[start:end], CurrentHierarchy: hierarchy, Page: page}
	if page > 1 {
		view.PreviousPage = page - 1
	}
	if page < pages {
		view.NextPage = page + 1
	}
	var body bytes.Buffer
	if err := templates.ExecuteTemplate(&body, name, view); err != nil {
		http.Error(w, "failed to render live view", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body.Bytes())
}
