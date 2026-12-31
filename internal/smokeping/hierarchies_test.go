package smokeping

import (
	"strings"
	"testing"
)

func TestAlternateHierarchies(t *testing.T) {
	input := strings.Replace(minimalConfig, "*** Targets ***", "*** Presentation ***\n+ hierarchies\n++ owner\ntitle = Owner\n++ location\ntitle = Location\n*** Targets ***", 1)
	input = strings.Replace(input, "+ site1\nmenu = Site 1", "+ site1\nmenu = Site 1\nhide = yes", 1)
	input = strings.Replace(input, "menu = Router", "menu = Router\nparents = owner:/Group location:/\nhide = no", 1)
	input = strings.Replace(input, "host = 192.0.2.1", "host = 192.0.2.1\nparents = owner:/Group/Nested", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Targets) != 3 || len(cfg.Hierarchies) != 2 || len(cfg.Hierarchies[0].Nodes) != 4 ||
		cfg.Hierarchies[0].Nodes[0].Path != "Group" ||
		cfg.Hierarchies[0].Nodes[2].RealPath != "site1/nested/server" ||
		cfg.Hierarchies[0].Nodes[3].RealPath != "site1/router" ||
		cfg.Hierarchies[0].Nodes[3].Hidden || cfg.Hierarchies[1].Nodes[0].RealPath != "site1/router" {
		t.Fatalf("unexpected alternate hierarchy: %+v", cfg.Hierarchies)
	}
	filtered, err := FilterTargets(cfg, []string{"/site1/router$"})
	if err != nil || len(filtered.Targets) != 1 || len(filtered.Hierarchies[0].Nodes) != 2 ||
		len(cfg.Hierarchies[0].Nodes) != 4 || filtered.Hierarchies[0].Nodes[1].RealPath != "site1/router" {
		t.Fatalf("filtered alternate hierarchy: %+v, %v", filtered.Hierarchies, err)
	}
}

func TestAlternateHierarchyRejectsInvalidReferences(t *testing.T) {
	prefix := "*** Presentation ***\n+ hierarchies\n++ owner\ntitle = Owner\n"
	for _, parent := range []string{"unknown:/G", "owner:G", "owner:/G//A", "owner:/../A", "owner:/G  owner:/B", "owner:/G/"} {
		input := prefix + strings.Replace(minimalConfig, "menu = Router", "menu = Router\nparents = "+parent, 1)
		if _, err := Parse(strings.NewReader(input)); err == nil {
			t.Errorf("accepted alternate parent %q", parent)
		}
	}
	input := prefix + strings.ReplaceAll(minimalConfig, "host = router.example.net", "host = router.example.net\nparents = owner:/G")
	if _, err := Parse(strings.NewReader(input)); err == nil || !strings.Contains(err.Error(), "links multiple targets") {
		t.Fatalf("ambiguous collision not rejected: %v", err)
	}
	input = "*** Presentation ***\n+ hierarchies\n++ owner\n" + minimalConfig
	if _, err := Parse(strings.NewReader(input)); err == nil {
		t.Fatal("accepted hierarchy without title")
	}
}

func TestAlternateHierarchyDepthFirstOrder(t *testing.T) {
	input := "*** Presentation ***\n+ hierarchies\n++ owner\ntitle = Owner\n" +
		strings.Replace(minimalConfig, "menu = Router", "menu = Router\nparents = owner:/A", 1)
	input = strings.Replace(input, "host = 192.0.2.1", "host = 192.0.2.1\nparents = owner:/A-Other", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	nodes := cfg.Hierarchies[0].Nodes
	if len(nodes) != 4 || nodes[0].Path != "A" || nodes[1].Path != "A/router" ||
		nodes[2].Path != "A-Other" || nodes[3].Path != "A-Other/server" {
		t.Fatalf("tree traversal was not depth-first: %+v", nodes)
	}
}

func TestAlternateHierarchyHiddenLinkedAncestor(t *testing.T) {
	input := "*** Presentation ***\n+ hierarchies\n++ owner\ntitle = Owner\n" +
		strings.Replace(minimalConfig, "+ site1\nmenu = Site 1", "+ site1\nmenu = Site 1\nhide = yes\nparents = owner:/", 1)
	input = strings.Replace(input, "menu = Router", "menu = Router\nparents = owner:/site1\nhide = no", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	nodes := cfg.Hierarchies[0].Nodes
	if len(nodes) != 2 || nodes[0].RealPath != "site1" || !nodes[0].Hidden ||
		nodes[1].RealPath != "site1/router" || !nodes[1].Hidden {
		t.Fatalf("hidden alternate ancestor did not hide child: %+v", nodes)
	}
}
