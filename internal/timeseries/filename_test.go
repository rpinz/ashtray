package timeseries

import (
	"encoding/json"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
)

func TestFilenamePythonBooleanAndNone(t *testing.T) {
	filename, err := Filename("{source}-{active}-{inactive}-{missing}-{id}", "value",
		message.Message{Source: "probe"},
		map[string]any{"active": true, "inactive": false, "missing": nil, "id": json.Number("9007199254740993")})
	if err != nil || filename != "probe-True-False-None-9007199254740993" {
		t.Fatalf("unexpected filename %q: %v", filename, err)
	}
}
