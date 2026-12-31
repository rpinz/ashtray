package app

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/rpinz/ashtray/internal/web"
	"gopkg.in/yaml.v3"
)

type layoutGraph struct {
	Config  string `yaml:"config"`
	Fit     string `yaml:"fit"`
	Targets string `yaml:"targets"`
	ID      string `yaml:"id"`
}

type layoutDefinition struct {
	Type   string      `yaml:"type"`
	Title  string      `yaml:"title"`
	Grid   string      `yaml:"grid"`
	Graph  layoutGraph `yaml:"graph"`
	Layout []struct {
		Height float64 `yaml:"height"`
		Cols   []struct {
			Width int         `yaml:"width"`
			Graph layoutGraph `yaml:"graph"`
		} `yaml:"cols"`
	} `yaml:"layout"`
}

// dashboardLayout loads the subset of graphsrv layouts used by the preview.
func dashboardLayout(apps map[string]any) (*web.Layout, error) {
	graphsrv, ok := apps["graphsrv"].(map[string]any)
	if !ok {
		return nil, nil
	}
	value, exists := graphsrv["layout_config_file"]
	if !exists {
		return nil, nil
	}
	path, ok := value.(string)
	if !ok || path == "" {
		return nil, errors.New("graphsrv layout_config_file must be a nonempty string")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open graphsrv layout %q: %w", path, err)
	}
	defer file.Close()
	var raw struct {
		Layouts map[string]layoutDefinition `yaml:"layouts"`
	}
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("parse graphsrv layout %q: %w", path, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("graphsrv layout %q must contain one YAML document", path)
	}
	graphType := func(name string) (string, string, *web.GraphPresentation, error) {
		graphs, _ := graphsrv["graphs"].(map[string]any)
		graph, found := graphs[name]
		if !found {
			return "", "", nil, fmt.Errorf("layout references undefined graph %q", name)
		}
		node, ok := graph.(map[string]any)
		if !ok {
			return "", "", nil, fmt.Errorf("invalid graph %q", name)
		}
		if _, err := legacyGraphIntervals(name, node); err != nil {
			return "", "", nil, err
		}
		kind, _ := node["type"].(string)
		if kind != "multitarget" && kind != "smokestack" && kind != "mtr" && kind != "smoke" {
			return "", "", nil, fmt.Errorf("graph %q: unsupported type %q", name, kind)
		}
		var presentation *web.GraphPresentation
		supported := make(map[string]bool)
		if kind == "multitarget" {
			var err error
			presentation, supported, err = parseGraphPresentation(name, node)
			if err != nil {
				return "", "", nil, err
			}
		}
		field := "avg"
		for key, val := range node {
			switch key {
			case "type", "sizes_x":
			case "id_field":
				if val != "host" && val != "path" {
					return "", "", nil, fmt.Errorf("graph %q: unsupported id_field %v", name, val)
				}
			case "plot_y":
				var valid bool
				field, valid = val.(string)
				if !valid || field == "" {
					return "", "", nil, fmt.Errorf("graph %q: invalid plot_y %v", name, val)
				}
			case "format_y", "popover":
				if !supported[key] && !(kind == "smokestack" && key == "format_y" && val == "ms") {
					return "", "", nil, fmt.Errorf("graph %q: unsupported %s %v", name, key, val)
				}
			default:
				return "", "", nil, fmt.Errorf("graph %q: unsupported option %q", name, key)
			}
		}
		if kind == "mtr" {
			if id, exists := node["id_field"]; exists && id != "host" {
				return "", "", nil, fmt.Errorf("MTR graph %q requires host id_field", name)
			}
			if _, exists := node["plot_y"]; exists {
				return "", "", nil, fmt.Errorf("MTR graph %q does not support plot_y", name)
			}
			if _, exists := node["format_y"]; exists {
				return "", "", nil, fmt.Errorf("MTR graph %q does not support format_y", name)
			}
		}
		if kind == "smoke" {
			if id, exists := node["id_field"]; exists && id != "host" {
				return "", "", nil, fmt.Errorf("smoke graph %q requires host id_field", name)
			}
			if _, exists := node["plot_y"]; exists {
				return "", "", nil, fmt.Errorf("smoke graph %q does not support plot_y", name)
			}
			field = ""
		}
		return kind, field, presentation, nil
	}
	result := web.DefaultLayout()
	if index, exists := raw.Layouts["index"]; exists {
		if index.Type != "index" || len(index.Layout) != 0 || index.Graph.ID != "" {
			return nil, errors.New("layout index requires index type")
		}
		columns, rows, ok := strings.Cut(index.Grid, "x")
		colCount, colErr := strconv.Atoi(columns)
		rowCount, rowErr := strconv.Atoi(rows)
		if !ok || colErr != nil || rowErr != nil || colCount < 1 || colCount > 12 || rowCount < 1 || rowCount > 12 {
			return nil, errors.New("layout index grid must be NxM with dimensions from 1 to 12")
		}
		if kind, _, _, err := graphType(index.Graph.Config); err != nil {
			return nil, err
		} else if kind != "multitarget" || index.Graph.Targets != "all" || index.Graph.Fit != "yes" {
			return nil, errors.New("layout index requires a fitted multitarget graph with all targets")
		}
		result.IndexColumns = colCount
		result.IndexRows = rowCount
		result.IndexTitle = index.Title
	}
	parseRows := func(name string, definition layoutDefinition) ([]web.LayoutRow, error) {
		if definition.Type != "custom" || definition.Grid != "" || definition.Graph != (layoutGraph{}) {
			return nil, fmt.Errorf("layout %q requires custom type", name)
		}
		var result []web.LayoutRow
		for _, row := range definition.Layout {
			if math.IsNaN(row.Height) || math.IsInf(row.Height, 0) || row.Height <= 0 || row.Height > 100 || len(row.Cols) == 0 {
				return nil, fmt.Errorf("layout %q: row requires a height greater than 0 and at most 100, and columns", name)
			}
			parsed := web.LayoutRow{Height: row.Height}
			width := 0
			for _, col := range row.Cols {
				kind, field, presentation, err := graphType(col.Graph.Config)
				if err != nil {
					return nil, err
				}
				if col.Width < 1 || col.Width > 12 || col.Graph.Targets != "all" || col.Graph.Fit != "yes" {
					return nil, errors.New("layout column requires width from 1 to 12 and a fitted graph with all targets")
				}
				width += col.Width
				graphs, _ := graphsrv["graphs"].(map[string]any)
				node := graphs[col.Graph.Config].(map[string]any)
				intervals, err := legacyGraphIntervals(col.Graph.Config, node)
				if err != nil {
					return nil, err
				}
				interval := 0
				if len(intervals) > 0 {
					interval = intervals[0]
				}
				parsed.Columns = append(parsed.Columns, web.LayoutColumn{Width: col.Width, Kind: kind, Name: col.Graph.ID, Field: field, Presentation: presentation, RefreshInterval: interval})
			}
			if width > 12 {
				return nil, errors.New("layout row column widths exceed 12")
			}
			result = append(result, parsed)
		}
		if len(result) == 0 {
			return nil, fmt.Errorf("layout %q requires at least one row", name)
		}
		return result, nil
	}
	var names []string
	for name := range raw.Layouts {
		if name != "index" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
			return nil, fmt.Errorf("invalid layout name %q", name)
		}
		rows, err := parseRows(name, raw.Layouts[name])
		if err != nil {
			return nil, err
		}
		if name == "detail" {
			result.Rows = rows
			result.Title = raw.Layouts[name].Title
		} else {
			if result.Named == nil {
				result.Named = make(map[string][]web.LayoutRow)
				result.NamedTitles = make(map[string]string)
			}
			result.Named[name] = rows
			result.NamedTitles[name] = raw.Layouts[name].Title
		}
	}
	return result, nil
}
