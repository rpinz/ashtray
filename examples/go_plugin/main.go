// Example Go probe and output plugin. Build with -buildmode=plugin.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/rpinz/ashtray/pluginapi"
)

var AshtrayPluginAPIVersion = pluginapi.Version

type sampleProbe struct {
	name, host string
}

func NewProbe(config map[string]any) (pluginapi.Probe, error) {
	name, _ := config["name"].(string)
	host, _ := config["host"].(string)
	if name == "" || host == "" {
		return nil, errors.New("sample probe requires name and host")
	}
	return &sampleProbe{name: name, host: host}, nil
}

func (p *sampleProbe) Run(ctx context.Context, emit func(pluginapi.Message) error) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		msg := pluginapi.Message{Type: "fping", Source: p.name, TS: float64(time.Now().Unix()), Data: []map[string]any{
			{"host": p.host, "loss": 1.0, "cnt": 1, "data": []float64{}},
		}}
		if err := emit(msg); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

type sampleOutput struct {
	mu   sync.Mutex
	file *os.File
}

func NewOutput(_ context.Context, config map[string]any) (pluginapi.Output, error) {
	path, _ := config["path"].(string)
	if path == "" {
		return nil, errors.New("sample output requires path")
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	return &sampleOutput{file: file}, nil
}

func (o *sampleOutput) Emit(msg pluginapi.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return json.NewEncoder(o.file).Encode(msg)
}

func (o *sampleOutput) Close() error {
	return o.file.Close()
}

func main() {}
