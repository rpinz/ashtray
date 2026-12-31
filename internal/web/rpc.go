package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

type rpcResponse struct {
	Meta map[string]string `json:"meta"`
	Data any               `json:"data"`
}

func rpcRequest(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	return true
}

func writeRPC(w http.ResponseWriter, data any, err error) {
	meta := make(map[string]string)
	if err != nil {
		meta["error"] = err.Error()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rpcResponse{Meta: meta, Data: data})
}

// groupHistory returns stored samples for configured members of a group.
func (d *Dashboard) groupHistory(source string) (map[string][]sample, error) {
	parts := strings.Split(source, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, fmt.Errorf("source must be data_id.group_name")
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	var cutoff uint64
	if window := d.rpcWindows[parts[0]]; len(window) > 0 {
		cutoff = window[0]
	}
	members := make(map[string][]sample)
	found := false
	for key, label := range d.labels {
		if key.source != parts[0] {
			continue
		}
		for _, group := range label.Groups {
			if group == parts[1] {
				found = true
				history := d.targets[targetKey{source: parts[0], host: key.host}]
				if len(history) == 0 {
					history = d.routes[targetKey{source: parts[0], host: key.host}]
				}
				if len(history) == 0 {
					history = d.records[targetKey{source: parts[0], host: key.host}]
				}
				first := sort.Search(len(history), func(i int) bool { return history[i].sequence >= cutoff })
				if first < len(history) {
					members[key.host] = append([]sample(nil), history[first:]...)
				}
				break
			}
		}
	}
	if !found {
		return nil, fmt.Errorf("unknown source %q", source)
	}
	return members, nil
}

func (d *Dashboard) renderTargetsRPC(w http.ResponseWriter, r *http.Request) {
	if !rpcRequest(w, r) {
		return
	}
	result := []string{}
	if err := r.ParseForm(); err != nil {
		writeRPC(w, result, err)
		return
	}
	source := r.Form.Get("source")
	if source == "" {
		writeRPC(w, result, fmt.Errorf("No source specified"))
		return
	}
	histories, err := d.groupHistory(source)
	if err == nil {
		for _, host := range orderedHosts(histories, nil) {
			if !strings.HasPrefix(host, "_") {
				result = append(result, host)
			}
		}
	}
	writeRPC(w, result, err)
}

func (d *Dashboard) renderGraphDataRPC(w http.ResponseWriter, r *http.Request) {
	if !rpcRequest(w, r) {
		return
	}
	result := [][]map[string]any{}
	if err := r.ParseForm(); err != nil {
		writeRPC(w, result, err)
		return
	}
	source := r.Form.Get("source")
	if source == "" {
		writeRPC(w, result, fmt.Errorf("No source specified"))
		return
	}
	timestamps := make(map[string]float64)
	for key, values := range r.Form {
		if strings.HasPrefix(key, "ts_") && len(values) > 0 {
			timestamp, err := strconv.ParseFloat(values[0], 64)
			if err != nil || math.IsNaN(timestamp) || math.IsInf(timestamp, 0) {
				writeRPC(w, result, fmt.Errorf("invalid timestamp %q", key))
				return
			}
			timestamps[strings.TrimPrefix(key, "ts_")] = timestamp
		}
	}
	histories, err := d.groupHistory(source)
	if err != nil {
		writeRPC(w, result, err)
		return
	}
	targets := strings.Split(r.Form.Get("targets"), ",")
	all := len(targets) == 1 && targets[0] == "all"
	allowed := make(map[string]bool, len(targets))
	for _, target := range targets {
		allowed[target] = true
	}
	for _, host := range orderedHosts(histories, timestamps) {
		if all || allowed[host] {
			var points []map[string]any
			for _, point := range histories[host] {
				if ts := timestamps[host]; ts != 0 && ts >= point.ts {
					continue
				}
				millis := point.ts * 1000
				if math.IsInf(millis, 0) {
					writeRPC(w, result, fmt.Errorf("timestamp for %q is out of range", host))
					return
				}
				var data map[string]any
				decoder := json.NewDecoder(bytes.NewReader(point.raw))
				decoder.UseNumber()
				if err := decoder.Decode(&data); err != nil {
					writeRPC(w, result, fmt.Errorf("decode stored data: %w", err))
					return
				}
				data["time"] = millis
				data["id"] = host
				points = append(points, data)
			}
			if len(points) > 0 {
				result = append(result, points)
			}
		}
	}
	writeRPC(w, result, nil)
}

func orderedHosts(histories map[string][]sample, timestamps map[string]float64) []string {
	first := make(map[string]uint64)
	var hosts []string
	for host, history := range histories {
		for _, point := range history {
			if ts := timestamps[host]; ts == 0 || ts < point.ts {
				first[host] = point.sequence
				hosts = append(hosts, host)
				break
			}
		}
	}
	sort.Slice(hosts, func(i, j int) bool { return first[hosts[i]] < first[hosts[j]] })
	return hosts
}
