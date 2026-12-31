package smokeping

import "testing"

func TestAcceptedDataReportsValuesWithoutMutatingUpdates(t *testing.T) {
	updates := []slaveRecord{{Path: "site/router", Time: 42, Values: []string{"1", "2"}}}
	calls := 0
	master := &Master{onAcceptedData: func(path string, stamp int64, values []string) {
		calls++
		if path != "site/router" || stamp != 42 || len(values) != 2 || values[1] != "2" {
			t.Fatalf("unexpected accepted record: %q %d %v", path, stamp, values)
		}
		values[1] = "changed"
	}}
	master.accepted(updates)
	master.accepted(updates)
	if calls != 2 || updates[0].Values[1] != "2" {
		t.Fatalf("accepted retries or data ownership changed: %d %#v", calls, updates)
	}
}
