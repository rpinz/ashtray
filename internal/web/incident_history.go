package web

import (
	"bytes"
	"errors"
	"html/template"
	"net/http"
	"net/netip"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rpinz/ashtray/internal/incidenttrace"
)

const (
	incidentHistoryPath  = "/incident-traces"
	incidentHistoryLimit = 128
	incidentHopLimit     = 64
)

var incidentHistoryTemplate = template.Must(template.New("incident-history").Funcs(template.FuncMap{"viewHead": ViewHead}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Incident trace history</title>{{viewHead}}</head>
<body><main>
<nav aria-label="Dashboard navigation"><a href="/">Dashboard</a></nav>
<h1>Incident trace history</h1>
<p>Local vantage: {{.Vantage}}</p>
<p>Routes are observations, not fault attribution. Missing replies are unknown.</p>
{{if not .Results}}<p>No captures.</p>{{end}}
{{range .Results}}
<section>
<h2>{{.Target}} — {{.Kind}}</h2>
<p>Started: {{.Started}}; destination: {{.Destination}}</p>
{{if .Error}}<p>Capture error: {{.Error}}</p>{{end}}
{{if .Hops}}<table><caption>Observed hops</caption><thead><tr><th>Hop</th><th>Address</th></tr></thead><tbody>
{{range .Hops}}<tr><td>{{.TTL}}</td><td>{{.Address}}</td></tr>{{end}}
</tbody></table>{{end}}
{{if .Incident}}{{if .Comparison}}
<table><caption>Comparison with previous healthy capture to the same destination</caption>
<thead><tr><th>Hop</th><th>Previous</th><th>Current</th><th>Observation</th></tr></thead><tbody>
{{range .Comparison}}<tr><td>{{.TTL}}</td><td>{{.Previous}}</td><td>{{.Current}}</td><td>{{.Status}}</td></tr>{{end}}
</tbody></table>
{{else}}<p>No previous healthy path comparison available.</p>{{end}}{{end}}
</section>
{{end}}
</main></body></html>`))

type incidentHistorySource interface {
	History() []incidenttrace.Result
}

type incidentHistoryPage struct {
	Vantage string
	Results []incidentHistoryResult
}

type incidentHistoryResult struct {
	Target, Kind, Started, Destination, Error string
	Incident                                  bool
	Hops                                      []incidentHistoryHop
	Comparison                                []incidentHistoryComparison
}

type incidentHistoryHop struct {
	TTL     int
	Address string
}

type incidentHistoryComparison struct {
	TTL                       int
	Previous, Current, Status string
}

// WithIncidentTraceHistory explicitly enables a read-only history page around
// an existing dashboard handler. It requires the already-loaded dashboard
// authentication object and independently applies its Protect wrapper to the
// page. next must still be protected separately, as in the normal runtime.
// vantage must be the configured identity of the executing local process;
// never supply a remote alert's identity. The manager owns the bounded history.
func WithIncidentTraceHistory(next http.Handler, auth *DashboardAuth, vantage string, manager *incidenttrace.Manager) (http.Handler, error) {
	if next == nil || auth == nil || manager == nil || !validIncidentVantage(vantage) {
		return nil, errors.New("incident trace history requires dashboard auth, local vantage and manager")
	}
	page := auth.Protect(incidentHistoryHandler(vantage, manager))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == incidentHistoryPath {
			page.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	}), nil
}

func validIncidentVantage(value string) bool {
	if len(value) == 0 || len(value) > 64 || strings.TrimSpace(value) != value || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func incidentAddress(addr netip.Addr) string {
	if !addr.IsValid() {
		return "unknown"
	}
	return addr.String()
}

func incidentBoundedText(value string) string {
	if len(value) > 256 || !utf8.ValidString(value) {
		return "(unavailable)"
	}
	return value
}

func incidentHistoryHandler(vantage string, source incidentHistorySource) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; "+ViewScriptPolicy()+"; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", ReferrerPolicy)
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.RawQuery != "" {
			http.Error(w, "query parameters are not supported", http.StatusBadRequest)
			return
		}
		results := source.History()
		if len(results) > incidentHistoryLimit {
			results = results[len(results)-incidentHistoryLimit:]
		}
		page := incidentHistoryPage{Vantage: vantage, Results: make([]incidentHistoryResult, 0, len(results))}
		for i := len(results) - 1; i >= 0; i-- {
			result := results[i]
			started := "unknown"
			if !result.Started.IsZero() {
				started = result.Started.UTC().Format(time.RFC3339)
			}
			item := incidentHistoryResult{Target: incidentBoundedText(result.Target), Kind: incidentBoundedText(string(result.Kind)),
				Started: started, Destination: incidentAddress(result.Destination), Error: incidentBoundedText(result.Error),
				Incident: result.Kind == incidenttrace.Incident}
			hops := result.Hops
			if len(hops) > incidentHopLimit {
				hops = hops[:incidentHopLimit]
			}
			for _, hop := range hops {
				item.Hops = append(item.Hops, incidentHistoryHop{TTL: hop.TTL, Address: incidentAddress(hop.Address)})
			}
			// The core emits comparisons only for the prior successful healthy
			// capture to the same resolved destination. Never synthesize one.
			if item.Incident && result.Error == "" {
				comparisons := result.Comparison
				if len(comparisons) > incidentHopLimit {
					comparisons = comparisons[:incidentHopLimit]
				}
				for _, comparison := range comparisons {
					status := comparison.Status
					if status != "same" && status != "different" && status != "unknown" {
						status = "unknown"
					}
					item.Comparison = append(item.Comparison, incidentHistoryComparison{
						TTL: comparison.TTL, Previous: incidentAddress(comparison.Previous),
						Current: incidentAddress(comparison.Current), Status: status,
					})
				}
			}
			page.Results = append(page.Results, item)
		}
		var output bytes.Buffer
		if err := incidentHistoryTemplate.Execute(&output, page); err != nil {
			http.Error(w, "cannot render incident trace history", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method == http.MethodGet {
			_, _ = w.Write(output.Bytes())
		}
	})
}
