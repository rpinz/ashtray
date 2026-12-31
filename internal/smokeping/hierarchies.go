package smokeping

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

func buildTargetHierarchies(cfg *Config, nodes []*node) error {
	byName := make(map[string]int, len(cfg.Hierarchies))
	trees := make([]map[string]HierarchyNode, len(cfg.Hierarchies))
	for i, hierarchy := range cfg.Hierarchies {
		if hierarchy.Title == "" {
			return fmt.Errorf("Presentation hierarchy %q requires title", hierarchy.Name)
		}
		byName[hierarchy.Name] = i
		trees[i] = make(map[string]HierarchyNode)
	}
	count := 0
	for i, n := range nodes {
		if n.parents == "" {
			continue
		}
		parents := strings.Split(n.parents, " ")
		if len(parents) > 64 {
			return fmt.Errorf("target %q has too many alternate parents", n.path)
		}
		for _, parent := range parents {
			name, branch, ok := strings.Cut(parent, ":")
			index, exists := byName[name]
			if !ok || !exists {
				return fmt.Errorf("target %q references unknown hierarchy %q", n.path, name)
			}
			if !strings.HasPrefix(branch, "/") || len(branch) > 1024 {
				return fmt.Errorf("target %q has invalid alternate parent %q", n.path, parent)
			}
			components := strings.Split(strings.TrimPrefix(branch, "/"), "/")
			if branch == "/" {
				components = nil
			}
			if len(components) > 32 {
				return fmt.Errorf("target %q alternate parent is too deep", n.path)
			}
			tree := trees[index]
			current := ""
			for _, component := range components {
				if !safeName.MatchString(component) {
					return fmt.Errorf("target %q has invalid alternate parent %q", n.path, parent)
				}
				if current != "" {
					current += "/"
				}
				current += component
				if _, exists := tree[current]; !exists {
					tree[current] = HierarchyNode{Path: current, Label: component}
					count++
				}
			}
			if current != "" {
				current += "/"
			}
			current += path.Base(n.path)
			entry := tree[current]
			if entry.RealPath != "" && entry.RealPath != n.path {
				return fmt.Errorf("hierarchy %q path %q links multiple targets", name, current)
			}
			if entry.Path == "" {
				count++
			}
			physical := cfg.TargetNodes[i]
			tree[current] = HierarchyNode{Path: current, RealPath: n.path, Label: physical.Label,
				Title: physical.Title, Remark: physical.Remark, Measured: physical.Measured, Hidden: n.hide == "yes"}
			if count > 4096 {
				return fmt.Errorf("alternate hierarchies exceed 4096 nodes")
			}
		}
	}
	for i := range cfg.Hierarchies {
		paths := make([]string, 0, len(trees[i]))
		for name := range trees[i] {
			paths = append(paths, name)
		}
		sort.Slice(paths, func(a, b int) bool {
			left, right := strings.Split(paths[a], "/"), strings.Split(paths[b], "/")
			for j := 0; j < len(left) && j < len(right); j++ {
				if left[j] != right[j] {
					return left[j] < right[j]
				}
			}
			return len(left) < len(right)
		})
		for _, name := range paths {
			entry := trees[i][name]
			if strings.Contains(name, "/") {
				prefix := name[:strings.LastIndexByte(name, '/')]
				entry.Hidden = entry.Hidden || trees[i][prefix].Hidden
			}
			trees[i][name] = entry
			cfg.Hierarchies[i].Nodes = append(cfg.Hierarchies[i].Nodes, entry)
		}
	}
	return nil
}
