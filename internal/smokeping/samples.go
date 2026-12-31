package smokeping

import (
	"errors"
	"math"
	"sort"

	"github.com/rpinz/ashtray/internal/message"
)

func sampleMessage(name, host string, count int, timestamp float64, values []float64) (message.Message, error) {
	row := map[string]any{"host": host, "cnt": count, "loss": float64(count-len(values)) / float64(count), "data": values}
	if len(values) != 0 {
		sorted := append([]float64(nil), values...)
		sort.Float64s(sorted)
		var total float64
		for _, value := range values {
			total += value
		}
		if math.IsInf(total, 0) {
			return message.Message{}, errors.New("probe sample times overflow")
		}
		row["min"], row["max"] = sorted[0], sorted[len(sorted)-1]
		row["avg"], row["last"], row["median"] = total/float64(len(values)), values[len(values)-1], sorted[len(sorted)/2]
	}
	return message.Message{Type: "fping", Source: name, TS: timestamp, Data: []map[string]any{row}}, nil
}
