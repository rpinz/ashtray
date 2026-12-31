package web

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func assertGraphGrids(t *testing.T, body string) {
	t.Helper()
	root, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var visit func(*html.Node)
	count := 0
	visit = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == "svg" {
			count++
			var grid *html.Node
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				if child.Type != html.ElementNode || child.Data != "g" {
					continue
				}
				for _, attr := range child.Attr {
					if attr.Key == "class" && (attr.Val == "graph-grid" || attr.Val == "history-grid") {
						grid = child
					}
				}
			}
			if grid == nil {
				t.Errorf("graph has no grid: %s", body)
			} else {
				horizontal, vertical := false, false
				for line := grid.FirstChild; line != nil; line = line.NextSibling {
					if line.Type != html.ElementNode || line.Data != "line" {
						continue
					}
					attrs := make(map[string]string)
					for _, attr := range line.Attr {
						attrs[attr.Key] = attr.Val
					}
					horizontal = horizontal || (attrs["y1"] == attrs["y2"] && attrs["x1"] != attrs["x2"])
					vertical = vertical || (attrs["x1"] == attrs["x2"] && attrs["y1"] != attrs["y2"])
				}
				if !horizontal || !vertical {
					t.Errorf("grid missing horizontal or vertical lines: %s", body)
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(root)
	if count == 0 {
		t.Fatalf("no graphs in response: %s", body)
	}
}
