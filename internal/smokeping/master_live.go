package smokeping

import (
	"errors"
	"math"
	"strconv"

	"github.com/rpinz/ashtray/internal/message"
)

// LiveMessage translates a protocol-2 update into a dashboard sample.
func LiveMessage(source, host string, timestamp int64, values []string) (message.Message, error) {
	pings := len(values) - 3
	if source == "" || host == "" || timestamp <= 0 || pings < 1 || pings > 1000 || values[1] == "U" {
		return message.Message{}, errors.New("remote sample has no usable loss")
	}
	loss, err := strconv.Atoi(values[1])
	if err != nil || loss < 0 || loss > pings {
		return message.Message{}, errors.New("invalid remote sample loss")
	}
	samples := make([]float64, 0, pings-loss)
	var sum float64
	for _, raw := range values[3:] {
		if raw == "U" {
			continue
		}
		value, err := strconv.ParseFloat(raw, 64)
		value *= 1000
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			return message.Message{}, errors.New("invalid remote ping")
		}
		sum += value
		if math.IsInf(sum, 0) {
			return message.Message{}, errors.New("remote ping sum overflow")
		}
		samples = append(samples, value)
	}
	if len(samples) != pings-loss {
		return message.Message{}, errors.New("remote sample loss does not match replies")
	}
	row := map[string]any{"host": host, "cnt": pings, "loss": float64(loss) / float64(pings), "data": samples, "smoke_remote": true}
	var minimum, maximum float64
	if len(samples) != 0 {
		minimum, maximum = samples[0], samples[0]
		for _, sample := range samples[1:] {
			minimum, maximum = math.Min(minimum, sample), math.Max(maximum, sample)
		}
		row["min"], row["max"], row["avg"] = minimum, maximum, sum/float64(len(samples))
	}
	if values[2] != "U" {
		median, err := strconv.ParseFloat(values[2], 64)
		median *= 1000
		if err != nil || math.IsNaN(median) || math.IsInf(median, 0) || len(samples) == 0 || median < minimum || median > maximum {
			return message.Message{}, errors.New("invalid remote median")
		}
		row["median"] = median
	}
	return message.Message{Type: "fping", Source: source, TS: float64(timestamp), Data: []map[string]any{row}}, nil
}
