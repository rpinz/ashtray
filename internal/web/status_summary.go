package web

import (
	"bytes"
	"net/http"
	"time"
)

type statusSummaryView struct {
	AsOf                                string
	Healthy, Warning, Critical, Unknown int
	Maintenance                         int
}

func summarizePublicStatus(page PublicStatusPage) statusSummaryView {
	summary := statusSummaryView{AsOf: page.AsOf.UTC().Format(time.RFC3339)}
	for _, target := range page.Targets {
		switch publicStatusName(target.Status) {
		case "healthy":
			summary.Healthy++
		case "warning":
			summary.Warning++
		case "critical":
			summary.Critical++
		case "maintenance":
			summary.Maintenance++
		default:
			summary.Unknown++
		}
	}
	return summary
}

func (d *Dashboard) renderStatusSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	d.mu.RLock()
	snapshot := d.statusSummary
	d.mu.RUnlock()
	if snapshot == nil {
		http.NotFound(w, r)
		return
	}
	var body bytes.Buffer
	if err := templates.ExecuteTemplate(&body, "status-summary.html", summarizePublicStatus(snapshot())); err != nil {
		http.Error(w, "failed to render status summary", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body.Bytes())
}
