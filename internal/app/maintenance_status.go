package app

import (
	"html/template"
	"net/http"
	"sort"
	"time"

	"github.com/rpinz/ashtray/internal/web"
)

const maintenanceStatusPath = "/maintenance"

var maintenanceStatusTemplate = template.Must(template.New("maintenance").Funcs(template.FuncMap{"viewHead": web.ViewHead}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Maintenance schedule</title>{{viewHead}}</head>
<body><main>
<nav aria-label="Dashboard navigation"><a href="/">Dashboard</a></nav>
<h1>Maintenance schedule</h1>
<p>Schedule status only; not a health or recovery assessment. Running probes are not interrupted. Independent remote senders are not controlled.</p>
{{if .Suppression}}<p>Suppression covers only the selected target's configured alert recipients and webhooks; independent notifications are not covered. In-flight delivery cannot be recalled.</p>{{end}}
{{if .Remote}}<p>Receiver-only suppression does not confirm sender participation or pause probes. Sender silence does not make the alert detector unknown; a stale observation cannot reconcile a clear.</p>{{end}}
{{if not .Enabled}}<p>Maintenance scheduling is disabled.</p>{{else}}
<table><thead><tr><th>Target</th><th>Sender</th><th>Current window</th></tr></thead><tbody>
{{range .Targets}}<tr><td>{{.Path}}</td><td>{{if .Sender}}{{.Sender}}{{else}}local{{end}}</td><td>{{if .Active}}{{if .Suppression}}Notification suppression scheduled{{else}}Measurement pause scheduled{{end}}{{else}}No active {{if .Suppression}}suppression{{else}}pause{{end}} window{{end}}</td></tr>{{end}}
</tbody></table>
{{end}}</main></body></html>`))

// MaintenanceTargetStatus reports schedule state, not target health or proof
// that a probe or independent sender stopped.
type MaintenanceTargetStatus struct {
	Path        string
	Sender      string
	Active      bool
	Suppression bool
}

// MaintenanceStatus is a point-in-time view of selected local target windows.
type MaintenanceStatus struct {
	Enabled     bool
	Remote      bool
	Suppression bool
	Targets     []MaintenanceTargetStatus
}

// StatusAt returns only selected targets from an enabled validated schedule.
// The zero/nil/disabled schedule exposes no target paths.
func (pause *MaintenancePause) StatusAt(at time.Time) MaintenanceStatus {
	if pause == nil || pause.plan == nil {
		return MaintenanceStatus{}
	}
	status := MaintenanceStatus{Enabled: true, Remote: len(pause.remote) != 0, Suppression: len(pause.remote)+len(pause.localAlerts) != 0, Targets: make([]MaintenanceTargetStatus, 0, len(pause.targets)+len(pause.remote)+len(pause.localAlerts))}
	for source, path := range pause.targets {
		sender := ""
		if pause.senderCoord != nil {
			sender = pause.sender
		}
		status.Targets = append(status.Targets, MaintenanceTargetStatus{
			Path: path, Sender: sender, Active: pause.DecisionAt(source, at).PauseMeasurements,
		})
	}
	if pause.receiverCoord != nil {
		cfg := pause.receiverCoord.config
		status.Targets = append(status.Targets, MaintenanceTargetStatus{Path: cfg.Target, Sender: cfg.Sender,
			Active: pause.plan.DecisionAt(cfg.Target, cfg.Sender, at).PauseMeasurements})
	}
	for key := range pause.remote {
		status.Targets = append(status.Targets, MaintenanceTargetStatus{Path: key.target, Sender: key.sender,
			Suppression: true, Active: pause.plan.DecisionAt(key.target, key.sender, at).SuppressNotifications})
	}
	for _, path := range pause.localAlerts {
		status.Targets = append(status.Targets, MaintenanceTargetStatus{Path: path, Suppression: true,
			Active: pause.plan.DecisionAt(path, "", at).SuppressNotifications})
	}
	sort.Slice(status.Targets, func(i, j int) bool {
		if status.Targets[i].Path == status.Targets[j].Path {
			return status.Targets[i].Sender < status.Targets[j].Sender
		}
		return status.Targets[i].Path < status.Targets[j].Path
	})
	return status
}

// WithMaintenanceStatus wraps an existing dashboard handler and serves the
// exact /maintenance path. The page uses the supplied dashboard auth wrapper;
// next must retain its own protection. A nil auth means dashboard auth is
// disabled, as in web.DashboardAuth.Protect. A nil or disabled pause hides all
// paths and reports scheduling disabled. The caller must pass the same pause
// instance used by the local scheduler; this handler does not install gates.
func WithMaintenanceStatus(next http.Handler, auth *web.DashboardAuth, pause *MaintenancePause) http.Handler {
	page := auth.Protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; "+web.ViewScriptPolicy()+"; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", web.ReferrerPolicy)
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.RawQuery != "" {
			http.Error(w, "query parameters are not supported", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method == http.MethodHead {
			return
		}
		_ = maintenanceStatusTemplate.Execute(w, pause.StatusAt(time.Now()))
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == maintenanceStatusPath {
			page.ServeHTTP(w, r)
			return
		}
		if next == nil {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
