package smokeping

import (
	"errors"
	"math"
	"strconv"

	"github.com/rpinz/ashtray/internal/message"
)

// RemoteAlertMessage converts the loss and median fields independently of the
// individual reply slots, which are not used by SmokePing alert matchers.
func RemoteAlertMessage(source, host string, timestamp int64, values []string) (message.Message, error) {
	pings := len(values) - 3
	if source == "" || host == "" || timestamp <= 0 || pings < 1 || pings > 1000 {
		return message.Message{}, errors.New("invalid remote alert sample")
	}
	row := map[string]any{"host": host}
	if values[1] != "U" {
		loss, err := strconv.Atoi(values[1])
		if err != nil || loss < 0 || loss > pings {
			return message.Message{}, errors.New("invalid remote alert loss")
		}
		row["loss"] = float64(loss) / float64(pings)
	}
	if values[2] != "U" {
		median, err := strconv.ParseFloat(values[2], 64)
		median *= 1000
		if err != nil || math.IsNaN(median) || math.IsInf(median, 0) || median < 0 {
			return message.Message{}, errors.New("invalid remote alert median")
		}
		row["median"] = median
	}
	return message.Message{Type: "fping", Source: source, TS: float64(timestamp), Data: []map[string]any{row}}, nil
}
