package smokeping

import "testing"

func TestRemoteAlertMessage(t *testing.T) {
	msg, err := RemoteAlertMessage("p~agent", "host", 123, []string{"U", "0", "U", "0"})
	if err != nil || msg.Data[0]["loss"] != 0.0 || msg.Data[0]["median"] != nil {
		t.Fatalf("unknown median: %+v (%v)", msg, err)
	}
	msg, err = RemoteAlertMessage("p~agent", "host", 123, []string{"U", "U", "0.025", "U"})
	if err != nil || msg.Data[0]["loss"] != nil || msg.Data[0]["median"] != 25.0 {
		t.Fatalf("unknown loss: %+v (%v)", msg, err)
	}
	for _, values := range [][]string{
		nil, {"U", "2", "U", "U"}, {"U", "0", "1e308", "0"},
	} {
		if _, err := RemoteAlertMessage("p~agent", "host", 123, values); err == nil {
			t.Fatalf("accepted invalid alert sample %q", values)
		}
	}
}
