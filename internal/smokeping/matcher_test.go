package smokeping

import "testing"

func TestStatefulMatchers(t *testing.T) {
	tests := []struct {
		pattern  string
		loss     []AlertValue
		rtt      []AlertValue
		previous bool
		want     bool
	}{
		{"CheckLoss(l=>50,x=>2)", []AlertValue{{Value: 50}, {Value: 80}}, nil, false, true},
		{"CheckLoss(l=>50,x=>2)", []AlertValue{{Value: 50}, {Value: 20}}, nil, false, false},
		{"CheckLoss(l=>50,x=>2)", []AlertValue{{Unknown: true}, {Value: 20}}, nil, true, false},
		{"CheckLatency(l=>100,x=>2)", nil, []AlertValue{{Startup: true}, {Value: 150}}, false, false},
		{"CheckLatency(l=>100,x=>2)", nil, []AlertValue{{Value: 100}, {Value: 150}}, false, true},
		{"ConsecutiveLoss(pctlossraise=>25,stepsraise=>1,pctlossclear=>3,stepsclear=>3)", []AlertValue{{Value: 30}}, nil, false, true},
		{"ConsecutiveLoss(pctlossraise=>25,stepsraise=>1,pctlossclear=>3,stepsclear=>3)", []AlertValue{{Value: 0}, {Value: 0}}, nil, true, true},
		{"ConsecutiveLoss(pctlossraise=>25,stepsraise=>1,pctlossclear=>3,stepsclear=>3)", []AlertValue{{Value: 0}, {Value: 2}, {Value: 0}}, nil, true, false},
	}

	for _, tc := range tests {
		m, err := CompileMatcher(tc.pattern)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Match(tc.loss, tc.rtt, tc.previous); got != tc.want {
			t.Errorf("%s matched %v; want %v", tc.pattern, got, tc.want)
		}
	}
	for _, pattern := range []string{
		"Unknown(l=>1,x=>2)", "CheckLoss(l=>1,x=>0)", "CheckLoss(l=>1,x=>1001)",
		"CheckLatency(l=>1,x=>2,x=>3)", "CheckLoss(l=>1,x=>2,extra=>3)",
		"ConsecutiveLoss(pctlossraise=>2,stepsraise=>1,pctlossclear=>3)",
		"Median(old=>0,new=>1,diff=>1)", "Median(old=>1,new=>1000,diff=>1)",
		"Median(old=>1,new=>1,diff=>-1)", "Median(old=>1,new=>1,diff=>1,diff=>2)",
		"Avgratio(historic=>0,current=>2,comparator=>'>',percentage=>150)",
		"Medratio(historic=>1,current=>1000,comparator=>'>',percentage=>150)",
		"Avgratio(historic=>1,current=>1,comparator=>'!=',percentage=>150)",
		"Avgratio(historic=>1,current=>1,comparator=>'>',percentage=>NaN)",
		"Avgratio(historic=>1,current=>1,comparator=>'>',percentage=>150,extra=>1)",
		"ExpLoss(hist=>0,rising=>10)", "ExpLoss(hist=>1001,rising=>10)",
		"ExpLoss(hist=>3,rising=>NaN)", "ExpLoss(hist=>3,rising=>2,fast=>-1)",
		"ExpLoss(hist=>3,rising=>2,skip=>1001)", "ExpLoss(hist=>3,rising=>2,other=>1)",
	} {
		if _, err := CompileMatcher(pattern); err == nil {
			t.Errorf("accepted %q", pattern)
		}
	}
}

func TestExpLossDefaults(t *testing.T) {
	m, err := CompileMatcher("ExpLoss(hist=>4,rising=>40)")
	if err != nil {
		t.Fatal(err)
	}
	if m.Length() != 4 || m.Match([]AlertValue{{Startup: true}}, nil, false) {
		t.Fatal("an incomplete history should not trigger ExpLoss")
	}
	if !m.Match([]AlertValue{{Startup: true}, {Value: 80}, {Value: 80}}, nil, false) {
		t.Fatal("high sustained loss should trigger ExpLoss")
	}
}
