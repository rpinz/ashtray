package web

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

type textField struct {
	Name, Value string
}

type textCard struct {
	Source, Host, Name, Color, Updated string
	Groups                             []string
	Fields                             []textField
	GroupDetails                       map[string]TargetDisplay
}

func (d *Dashboard) textCards() ([]textCard, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	var cards []textCard
	for key, history := range d.records {
		last := history[len(history)-1]
		var row map[string]any
		if err := json.Unmarshal(last.raw, &row); err != nil {
			return nil, fmt.Errorf("decode stored log data: %w", err)
		}
		c := textCard{Source: key.source, Host: key.host, Updated: time.Unix(int64(last.ts), 0).UTC().Format(time.RFC3339)}
		meta := d.labels[key]
		c.Name, c.Color, c.Groups, c.GroupDetails = meta.Name, meta.Color, meta.Groups, meta.GroupDetails
		for name, value := range row {
			if name == "path" || name == "ts" {
				continue
			}
			switch value := value.(type) {
			case string:
				c.Fields = append(c.Fields, textField{Name: name, Value: value})
			case bool:
				c.Fields = append(c.Fields, textField{Name: name, Value: fmt.Sprint(value)})
			}
		}
		if len(c.Fields) == 0 {
			continue
		}
		sort.Slice(c.Fields, func(i, j int) bool { return c.Fields[i].Name < c.Fields[j].Name })
		cards = append(cards, c)
	}
	sort.Slice(cards, func(i, j int) bool {
		if cards[i].Source == cards[j].Source {
			return cards[i].Host < cards[j].Host
		}
		return cards[i].Source < cards[j].Source
	})
	return cards, nil
}
