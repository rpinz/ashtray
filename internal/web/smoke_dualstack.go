package web

import (
	"bytes"
	"fmt"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

// SmokeDualStackLocalSender is the reserved identity for a local measurement.
const SmokeDualStackLocalSender = "local"

// SmokeDualStackMember points at one existing family-specific archive. Host
// must be a literal measured destination equal to Address; Source and Host
// retain the archive's existing identity.
type SmokeDualStackMember struct {
	Source, Host, Sender, Address, Label string
}

// SmokeDualStackComparison is an opt-in view over two independent archives.
// It does not create a probe, archive, or combined health result.
type SmokeDualStackComparison struct {
	Source, Group, Label string
	IPv4, IPv6           SmokeDualStackMember
}

// ConfigureSmokeDualStackComparisons atomically registers fixed-address
// comparisons over existing local or sender-specific SmokePing history.
func (d *Dashboard) ConfigureSmokeDualStackComparisons(comparisons []SmokeDualStackComparison) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	result := make(map[targetKey]SmokeDualStackComparison, len(comparisons))
	for _, comparison := range comparisons {
		key := targetKey{source: comparison.Source, host: comparison.Group}
		if comparison.Source == "" || comparison.Group == "" {
			return fmt.Errorf("invalid dual-stack comparison: source and group are required")
		}
		if _, exists := result[key]; exists {
			return fmt.Errorf("duplicate dual-stack comparison %q/%q", comparison.Source, comparison.Group)
		}
		if _, exists := d.groupFields[comparison.Source][comparison.Group]; exists {
			return fmt.Errorf("dual-stack comparison %q/%q conflicts with a group", comparison.Source, comparison.Group)
		}
		if _, exists := d.smokeComparisons[key]; exists {
			return fmt.Errorf("dual-stack comparison %q/%q conflicts with a smoke comparison", comparison.Source, comparison.Group)
		}
		if err := d.validateSmokeDualStackMember(comparison.IPv4, 4); err != nil {
			return fmt.Errorf("dual-stack comparison %q/%q IPv4 member: %w", comparison.Source, comparison.Group, err)
		}
		if err := d.validateSmokeDualStackMember(comparison.IPv6, 6); err != nil {
			return fmt.Errorf("dual-stack comparison %q/%q IPv6 member: %w", comparison.Source, comparison.Group, err)
		}
		if comparison.IPv4.Source == comparison.IPv6.Source && comparison.IPv4.Host == comparison.IPv6.Host {
			return fmt.Errorf("dual-stack comparison %q/%q must use distinct archive identities", comparison.Source, comparison.Group)
		}
		if comparison.Label == "" {
			comparison.Label = comparison.Source + " / " + comparison.Group
		}
		result[key] = comparison
	}
	d.smokeDualStack = result
	return nil
}

func (d *Dashboard) validateSmokeDualStackMember(member SmokeDualStackMember, family int) error {
	if member.Source == "" || member.Host == "" || member.Sender == "" || member.Address == "" {
		return fmt.Errorf("source, host, sender, and address are required")
	}
	address, err := netip.ParseAddr(member.Address)
	if err != nil {
		return fmt.Errorf("address %q must be a literal IPv%d address", member.Address, family)
	}
	if (family == 4) != address.Is4() || address.Is4In6() {
		return fmt.Errorf("address %q is not IPv%d", member.Address, family)
	}
	host, err := netip.ParseAddr(member.Host)
	if err != nil || host != address {
		return fmt.Errorf("address %q must match the literal measured archive host %q", member.Address, member.Host)
	}
	remote, isRemote := d.remoteSmoke[targetKey{source: member.Source, host: member.Host}]
	local := member.Host != "" && d.smokeHosts[member.Source] == member.Host
	if !d.smokeSources[member.Source] || d.smokeHistory == nil || (!local && !(isRemote && remote.History)) {
		return fmt.Errorf("unknown or unavailable history archive %q/%q", member.Source, member.Host)
	}
	if isRemote {
		if remote.SenderIdentity == "" || member.Sender != remote.SenderIdentity || member.Sender == SmokeDualStackLocalSender {
			return fmt.Errorf("sender %q does not match an explicit remote archive sender", member.Sender)
		}
	} else if member.Sender != SmokeDualStackLocalSender {
		return fmt.Errorf("local archive sender must be %q", SmokeDualStackLocalSender)
	}
	return nil
}

type smokeDualStackPoint struct {
	X, LossX, MedianY, LossY, LossHeight, LossWidth, Description string
	HasMedian, HasLoss                                           bool
}

type smokeDualStackPanel struct {
	Family, State, StateClass, Loss, LastMedian string
	SmokeDualStackMember
	Points        []smokeDualStackPoint
	MedianLines   []string
	LatencyAxes   graphAxes
	LossAxes      graphAxes
	HistoryNotice string
}

type smokeDualStackView struct {
	SmokeDualStackComparison
	Nav              navigationView
	Selected, Anchor string
	CurrentHierarchy string
	Ranges           []SmokeHistoryRange
	Panels           []smokeDualStackPanel
}

func (d *Dashboard) renderSmokeDualStack(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	d.mu.RLock()
	comparison, found := d.smokeDualStack[targetKey{source: r.URL.Query().Get("source"), host: r.URL.Query().Get("group")}]
	if found {
		found = d.validateSmokeDualStackMember(comparison.IPv4, 4) == nil &&
			d.validateSmokeDualStackMember(comparison.IPv6, 6) == nil
	}
	fetch := d.smokeHistory
	ranges := append([]SmokeHistoryRange(nil), d.smokeRanges...)
	hierarchy := r.URL.Query().Get("hierarchy")
	_, _, _, validHierarchy := d.visibleTargetTreeLocked(hierarchy)
	d.mu.RUnlock()
	if !found || fetch == nil {
		http.NotFound(w, r)
		return
	}
	if !validHierarchy {
		http.Error(w, "unknown target hierarchy", http.StatusBadRequest)
		return
	}
	if len(ranges) == 0 {
		ranges = []SmokeHistoryRange{{"1h", "1h"}, {"1d", "1d"}, {"7d", "7d"}}
	}
	span := r.URL.Query().Get("range")
	if span == "" {
		span = ranges[0].Range
	}
	validRange := false
	for _, option := range ranges {
		validRange = validRange || option.Range == span
	}
	if !validRange {
		http.Error(w, "unsupported history range", http.StatusBadRequest)
		return
	}
	duration, err := smokeping.ParseDetailRange(span)
	if err != nil {
		http.Error(w, "invalid configured history range", http.StatusInternalServerError)
		return
	}
	end := time.Now().Unix()
	if value := r.URL.Query().Get("until"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed <= int64(duration/time.Second) || parsed > end {
			http.Error(w, "invalid history end time", http.StatusBadRequest)
			return
		}
		end = parsed
	}
	view := smokeDualStackView{SmokeDualStackComparison: comparison, Selected: span, Anchor: strconv.FormatInt(end, 10), Ranges: ranges, CurrentHierarchy: hierarchy}
	view.Nav, _ = d.navigation(hierarchy, comparison.Source, comparison.Group, "")
	for _, item := range []struct {
		family string
		member SmokeDualStackMember
	}{
		{"IPv4", comparison.IPv4},
		{"IPv6", comparison.IPv6},
	} {
		if r.Context().Err() != nil {
			return
		}
		panel := smokeDualStackPanel{Family: item.family, SmokeDualStackMember: item.member, State: "unknown", StateClass: "unknown", Loss: "unknown", LastMedian: "unknown"}
		if panel.Label == "" {
			panel.Label = item.family
		}
		series, fetchErr := fetch(r.Context(), item.member.Source, item.member.Host, "-"+span, end, map[string]any{"host": item.member.Host})
		if r.Context().Err() != nil {
			return
		}
		if fetchErr == nil {
			_, valid := smokeTimeTicks(series)
			if !valid {
				panel.HistoryNotice = "History timestamps are invalid."
			} else {
				panel = smokeDualStackPanelFromSeries(panel, series)
			}
		} else {
			panel.HistoryNotice = "History unavailable."
		}
		view.Panels = append(view.Panels, panel)
	}
	name := "smoke-dualstack-page.html"
	w.Header().Add("Vary", "HX-Request")
	if r.Header.Get("HX-Request") == "true" {
		name = "smoke-dualstack.html"
	}
	var body bytes.Buffer
	if err := templates.ExecuteTemplate(&body, name, view); err != nil {
		http.Error(w, "failed to render dual-stack history", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body.Bytes())
}

func smokeDualStackPanelFromSeries(panel smokeDualStackPanel, series SmokeHistorySeries) smokeDualStackPanel {
	if len(series.Points) == 0 {
		panel.HistoryNotice = "No history available for this interval."
		return panel
	}
	last := series.Points[len(series.Points)-1]
	if isFinite(last.Loss) && last.Loss >= 0 && last.Loss <= 1 {
		panel.Loss = formatSmokeValue(last.Loss*100, 1) + "%"
		if last.Loss > 0 {
			panel.State, panel.StateClass = "loss", "loss"
		} else {
			panel.State, panel.StateClass = "measured", "measured"
		}
	}
	maxMedian := 0.0
	hasMedian := false
	for _, point := range series.Points {
		if isFinite(point.Median) && point.Median >= 0 {
			hasMedian = true
			maxMedian = math.Max(maxMedian, point.Median)
		}
	}
	if isFinite(last.Median) && last.Median >= 0 {
		panel.LastMedian = formatSmokeValue(last.Median, 2)
	}
	if maxMedian == 0 {
		maxMedian = 1
	}
	end := series.From + int64(len(series.Points))*series.Step
	ticks, notice := graphTimeTicks(float64(series.From), float64(end), true)
	panel.LatencyAxes = graphAxes{Label: "Latency in milliseconds", Values: graphValueTicks(0, maxMedian, "", hasMedian), Times: ticks, TimeNotice: notice}
	panel.LossAxes = graphAxes{Label: "Packet loss percent", Values: graphValueTicks(0, 100, "", true), Times: ticks, TimeNotice: notice}
	var segment []string
	flush := func() {
		if len(segment) > 1 {
			panel.MedianLines = append(panel.MedianLines, strings.Join(segment, " "))
		}
		segment = nil
	}
	for i, point := range series.Points {
		x := float64(i+1) / float64(len(series.Points)) * 300
		entry := smokeDualStackPoint{
			X:         strconv.FormatFloat(x, 'f', 2, 64),
			LossX:     strconv.FormatFloat(float64(i)*300/float64(len(series.Points)), 'f', 2, 64),
			LossWidth: strconv.FormatFloat(300/float64(len(series.Points)), 'f', 4, 64),
		}
		if isFinite(point.Median) && point.Median >= 0 {
			y := 95 - fraction(point.Median, 0, maxMedian)*90
			entry.MedianY = strconv.FormatFloat(y, 'f', 2, 64)
			entry.HasMedian = true
			segment = append(segment, entry.X+","+entry.MedianY)
			stamp := series.From + int64(i+1)*series.Step
			entry.Description = time.Unix(stamp, 0).UTC().Format(time.RFC3339) + " UTC: " + formatSmokeValue(point.Median, 2) + " ms"
		} else {
			flush()
		}
		if isFinite(point.Loss) && point.Loss >= 0 && point.Loss <= 1 {
			entry.LossY = strconv.FormatFloat(100-point.Loss*100, 'f', 2, 64)
			entry.LossHeight = strconv.FormatFloat(point.Loss*100, 'f', 2, 64)
			entry.HasLoss = true
		}
		panel.Points = append(panel.Points, entry)
	}
	flush()
	if !isFinite(last.Median) || last.Median < 0 {
		panel.LastMedian = "unknown"
	}
	return panel
}

func isFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}
