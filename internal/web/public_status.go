package web

import (
	"context"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"strings"
	"time"
)

// PublicStatusPoint contains only information approved for public display.
type PublicStatusPoint struct {
	Time              time.Time
	LatencyMS, LossPC *float64
}

type PublicStatusTarget struct {
	Alias, Status, MaintenanceNotice string
	History                          []PublicStatusPoint
	Partial                          bool
}

type PublicStatusPage struct {
	AsOf    time.Time
	Targets []PublicStatusTarget
}

type publicStatusChart struct {
	Path, Maximum, Label string
	Available            bool
	Values               [5]string
	Times                []smokeTimeTick
}

type publicStatusRow struct {
	ID, LatencyID, LossID, MaintenanceID       string
	ChartsID, CloseID                          string
	Alias, Status, Coverage, MaintenanceNotice string
	HasMaintenance                             bool
	Latency, Loss                              publicStatusChart
}

type publicStatusView struct {
	AsOf, Overall string
	Targets       []publicStatusRow
}

var publicStatusTemplate = template.Must(template.New("public-status").Funcs(template.FuncMap{"viewHead": ViewHead}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Service status</title><style>
body{font-family:system-ui,sans-serif;max-width:72rem;margin:auto;padding:1rem;line-height:1.5}
body{color:#17212b;background:#fff}
a{color:#0645ad}
a:focus-visible{outline:3px solid #8a3ffc;outline-offset:3px}
.status-index{border:1px solid #768390;border-radius:.5rem;padding:.5rem 1rem;margin:1rem 0}
.status-index ul{display:flex;flex-wrap:wrap;gap:.35rem 1.25rem;padding-left:1.25rem}
.status-index ul ul{display:inline-flex;padding-left:.75rem}
article{border:1px solid #768390;border-radius:.5rem;padding:1rem;margin:1rem 0;scroll-margin-top:1rem}
section{min-width:0;scroll-margin-top:1rem}
.chart-plot{display:grid;grid-template-columns:max-content minmax(0,1fr);column-gap:.5rem;margin-top:.8rem}
.chart-values{position:relative;grid-column:1;grid-row:1;width:5.5em;text-align:right;font-size:.75rem}
.chart-values span{position:absolute;right:0;transform:translateY(-50%)}
.chart-values span:nth-child(1){top:0}.chart-values span:nth-child(2){top:25%}.chart-values span:nth-child(3){top:50%}.chart-values span:nth-child(4){top:75%}.chart-values span:nth-child(5){top:100%}
.chart-plot svg{grid-column:2;grid-row:1;display:block;width:100%;height:auto;overflow:visible}
.chart-grid{stroke:#9aabb7;stroke-width:1;vector-effect:non-scaling-stroke}
.chart-data{fill:none;stroke:#1565c0;stroke-width:2;vector-effect:non-scaling-stroke}
.chart-times{position:relative;grid-column:2;grid-row:2;height:2.8em;font-size:.7rem;white-space:nowrap;margin-top:.3rem}
.chart-times span{position:absolute;transform:translateX(-50%);text-align:center}
.chart-times .first{transform:none;text-align:left}.chart-times .last{transform:translateX(-100%);text-align:right}
.chart-times span:nth-child(2),.chart-times span:nth-child(4){display:none}
.time-caption{text-align:center;font-size:.8rem;margin:.2rem 0}
.charts{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,20rem),1fr));gap:1rem}
.charts section{container-type:inline-size}
@container (max-width:290px){.chart-times span:nth-child(3){display:none}}
.charts-toggle{display:none}
@media(max-width:600px){
 body{padding:.65rem}
 article{padding:.7rem;margin:.7rem 0}
 .status-index{padding:.5rem .7rem}
 .status-index ul{gap:.15rem .75rem}
 .status-index ul ul{gap:.15rem .5rem}
 @supports selector(article:has(:target)){
  .charts{display:none}
  .charts-toggle{display:inline}
  article:target .charts,article:has(.charts:target) .charts,article:has(.charts section:target) .charts{display:grid}
 }
}
</style>{{viewHead}}</head><body><main>
<h1>Service status</h1><p>Overall status: <strong>{{.Overall}}</strong></p><p>Updated {{.AsOf}}.</p>
<p>History coverage describes available data; charts show the last 24 hours, with gaps for missing observations.</p>
<nav class="status-index" aria-label="Status page index"><h2>On this page</h2><ul>
{{range .Targets}}<li><a href="#{{.ID}}">{{.Alias}}</a> <span>— {{.Status}}</span><ul>
<li><a href="#{{.LatencyID}}">Latency chart</a></li><li><a href="#{{.LossID}}">Loss chart</a></li>
{{if .HasMaintenance}}<li><a href="#{{.MaintenanceID}}">Maintenance</a></li>{{end}}
</ul></li>{{end}}</ul></nav>
{{range .Targets}}<article id="{{.ID}}" aria-labelledby="{{.ID}}-heading"><h2 id="{{.ID}}-heading">{{.Alias}}</h2><p>Status: <strong>{{.Status}}</strong></p>
{{if .HasMaintenance}}<section id="{{.MaintenanceID}}" aria-labelledby="{{.MaintenanceID}}-heading"><h3 id="{{.MaintenanceID}}-heading">Maintenance</h3>
{{if eq .Status "maintenance"}}<p>Scheduled maintenance is active.</p>{{end}}
{{if .MaintenanceNotice}}<p>{{.MaintenanceNotice}}</p>{{end}}</section>{{end}}
<p>History coverage: {{.Coverage}}</p>
<a id="{{.CloseID}}" class="charts-toggle" href="#{{.ChartsID}}" aria-controls="{{.ChartsID}}">Show charts for {{.Alias}}</a> <a class="charts-toggle" href="#{{.CloseID}}" aria-controls="{{.ChartsID}}">Hide charts for {{.Alias}}</a>
<div class="charts" id="{{.ChartsID}}" role="region" aria-label="Charts for {{.Alias}}" tabindex="-1">
<section id="{{.LatencyID}}" aria-labelledby="{{.LatencyID}}-heading"><h3 id="{{.LatencyID}}-heading">Latency (ms)</h3>{{if .Latency.Available}}
<p>Independent scale: 0–{{.Latency.Maximum}} ms; last 24 hours ending at update time.</p>
{{template "public-chart" .Latency}}
{{else}}<p>Unavailable</p>{{end}}</section>
<section id="{{.LossID}}" aria-labelledby="{{.LossID}}-heading"><h3 id="{{.LossID}}-heading">Loss (%)</h3>{{if .Loss.Available}}
<p>Scale: 0–100%; last 24 hours ending at update time.</p>
{{template "public-chart" .Loss}}
{{else}}<p>Unavailable</p>{{end}}</section></div></article>{{end}}
</main></body></html>
{{define "public-chart"}}<div class="chart-plot">
<div class="chart-values" aria-label="Value scale">{{range .Values}}<span>{{.}}</span>{{end}}</div>
<svg viewBox="0 0 480 120" preserveAspectRatio="none" role="img" aria-label="{{.Label}} over the last 24 hours; gaps indicate missing data">
<g class="chart-grid" aria-hidden="true"><line x1="0" x2="480" y1="0" y2="0"/><line x1="0" x2="480" y1="30" y2="30"/><line x1="0" x2="480" y1="60" y2="60"/><line x1="0" x2="480" y1="90" y2="90"/><line x1="0" x2="480" y1="120" y2="120"/>
{{range .Times}}<line x1="{{.X}}" x2="{{.X}}" y1="0" y2="120" transform="scale(1.6 1)"/>{{end}}</g>
<path class="chart-data" d="{{.Path}}"/></svg>
<div class="chart-times" aria-label="Time in UTC">{{range .Times}}<span class="{{if .First}}first{{end}}{{if .Last}}last{{end}}" style="left:{{.Percent}}%" title="{{.Timestamp}}"><time datetime="{{.Timestamp}}" aria-label="{{.Timestamp}}">{{.Time}}<br>{{.Date}}</time></span>{{end}}</div>
</div><p class="time-caption">Time (UTC)</p>{{end}}`))

// NewPublicStatusHandler renders a snapshot that has already been restricted to
// public aliases. It never accepts a target identifier or history range from a request.
func NewPublicStatusHandler(snapshot func(context.Context) (PublicStatusPage, error)) http.Handler {
	slots := make(chan struct{}, 4)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ui/view.js" || r.URL.Path == "/ui/view.css" {
			ViewAssets(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self' 'unsafe-inline'; "+ViewScriptPolicy()+"; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", ReferrerPolicy)
		if r.URL.Path != "/status" || r.URL.RawPath != "" || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "status unavailable", http.StatusServiceUnavailable)
			return
		}
		page, err := snapshot(r.Context())
		if err != nil || len(page.Targets) == 0 || len(page.Targets) > 64 || page.AsOf.IsZero() {
			http.Error(w, "status unavailable", http.StatusServiceUnavailable)
			return
		}
		view := publicStatusView{AsOf: page.AsOf.UTC().Format(time.RFC3339), Overall: "maintenance"}
		for i, target := range page.Targets {
			if len(target.History) > 2048 || target.Alias == "" {
				http.Error(w, "status unavailable", http.StatusServiceUnavailable)
				return
			}
			status := publicStatusName(target.Status)
			if publicStatusRank(status) > publicStatusRank(view.Overall) {
				view.Overall = status
			}
			id := fmt.Sprintf("target-%d", i+1)
			row := publicStatusRow{
				ID: id, LatencyID: id + "-latency", LossID: id + "-loss", MaintenanceID: id + "-maintenance", ChartsID: id + "-charts", CloseID: id + "-close",
				Alias: target.Alias, Status: status, Coverage: "24 hours", MaintenanceNotice: target.MaintenanceNotice,
				HasMaintenance: status == "maintenance" || target.MaintenanceNotice != "",
			}
			if target.Partial {
				row.Coverage = "partial (up to 24 hours)"
			}
			row.Latency = publicChart(target.History, page.AsOf, false)
			row.Loss = publicChart(target.History, page.AsOf, true)
			if !row.Latency.Available && !row.Loss.Available {
				row.Coverage = "unavailable"
			}
			view.Targets = append(view.Targets, row)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = publicStatusTemplate.Execute(w, view)
	})
}

func publicStatusName(status string) string {
	switch status {
	case "healthy", "warning", "critical", "maintenance":
		return status
	default:
		return "unknown"
	}
}

func publicStatusRank(status string) int {
	switch status {
	case "critical":
		return 4
	case "warning":
		return 3
	case "unknown":
		return 2
	case "healthy":
		return 1
	default:
		return 0
	}
}

func publicChart(points []PublicStatusPoint, now time.Time, loss bool) publicStatusChart {
	maximum := 0.0
	if loss {
		maximum = 100
	}
	start := now.Add(-24 * time.Hour)
	for _, point := range points {
		value := point.LatencyMS
		if loss {
			value = point.LossPC
		}
		if point.Time.Before(start) || point.Time.After(now) || value == nil ||
			math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 || (loss && *value > 100) {
			continue
		}
		if *value > maximum {
			maximum = *value
		}
	}
	if maximum == 0 {
		maximum = 1
	}
	var path strings.Builder
	connected := false
	var last time.Time
	for _, point := range points {
		value := point.LatencyMS
		if loss {
			value = point.LossPC
		}
		if point.Time.Before(start) || point.Time.After(now) || (!last.IsZero() && !point.Time.After(last)) ||
			value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 || (loss && *value > 100) {
			connected = false
			continue
		}
		x := point.Time.Sub(start).Seconds() / (24 * time.Hour).Seconds() * 480
		y := 120 - *value/maximum*120
		if connected {
			fmt.Fprintf(&path, " L %.2f %.2f", x, y)
		} else {
			fmt.Fprintf(&path, " M %.2f %.2f", x, y)
			// A zero-length segment makes a single observation visible.
			fmt.Fprintf(&path, " l 0.01 0")
		}
		connected = true
		last = point.Time
	}
	ticks, _ := graphTimeTicks(float64(start.Unix())+float64(start.Nanosecond())/1e9, float64(now.Unix())+float64(now.Nanosecond())/1e9, true)
	label := "Latency"
	if loss {
		label = "Loss"
	}
	return publicStatusChart{
		Path: path.String(), Maximum: fmt.Sprintf("%.4g", maximum), Label: label, Available: path.Len() != 0,
		Values: graphValueTicks(0, maximum, "", true), Times: ticks,
	}
}
