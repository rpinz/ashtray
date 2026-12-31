package smokeping

import (
	"strings"
	"testing"
)

func TestFilterTargets(t *testing.T) {
	input := strings.Replace(minimalConfig, "+ site1\nmenu = Site 1", "+ site1\nhost = site.example\nmenu = Site 1", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		filters []string
		want    []string
	}{
		{[]string{"/site1/"}, []string{"site1/router", "site1/nested/server"}},
		{[]string{"!/site1/"}, []string{"site1", "site2/router"}},
		{[]string{"/site1/router$", "/site2/"}, []string{"site1/router", "site2/router"}},
		{[]string{"!/site1", "!/site2"}, []string{"site1", "site1/router", "site1/nested/server", "site2/router"}},
	} {
		got, err := FilterTargets(cfg, tc.filters)
		if err != nil || len(got.Targets) != len(tc.want) {
			t.Fatalf("filters %v: %#v %v", tc.filters, got.Targets, err)
		}
		for i, path := range tc.want {
			if got.Targets[i].Path != path {
				t.Errorf("filters %v: got %q want %q", tc.filters, got.Targets[i].Path, path)
			}
		}
	}
	got, err := FilterTargets(cfg, []string{"/site1/router$"})
	if err != nil || len(got.TargetNodes) != 2 || got.TargetNodes[0].Measured {
		t.Fatalf("filtered measured parent should remain an unlinked group: %#v %v", got.TargetNodes, err)
	}
	for _, filters := range [][]string{{""}, {"["}, {"/missing"}} {
		if _, err := FilterTargets(cfg, filters); err == nil {
			t.Errorf("accepted filters %v", filters)
		}
	}
}
