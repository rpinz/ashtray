package smokeping

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSenderMaintenanceDoesNotDiscardUnacknowledgedSpool(t *testing.T) {
	o := &SlaveOutput{
		ctx: context.Background(),
		config: SlaveConfig{SlaveName: "agent1", MasterURL: "http://127.0.0.1:1/smokeping",
			Targets: map[string]SlaveTarget{"target": {Path: "site/router", Host: "host", Pings: 1}}},
		secret: []byte(strings.Repeat("x", 32)),
		client: &http.Client{Timeout: time.Second},
		spool:  slaveSpool{Records: []slaveRecord{{Path: "site/router", Host: "host", Time: 100, Values: []string{"U", "1", "U", "U"}}}},
	}
	if err := o.PrepareMaintenanceControl(context.Background()); err == nil {
		t.Fatal("accepted a sender with unacknowledged spool data")
	}
	if len(o.spool.Records) != 1 || o.spool.Records[0].Time != 100 {
		t.Fatal("pause preparation discarded an unacknowledged observation")
	}
}
