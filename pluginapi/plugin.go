// Package pluginapi defines the interface for dynamically loaded Go plugins.
package pluginapi

import "context"

// Version identifies the extension contract supported by this host.
const Version = 1

// Message is the JSON-compatible format exchanged by probes and outputs.
type Message struct {
	Type   string           `json:"type"`
	Source string           `json:"source"`
	TS     float64          `json:"ts"`
	Data   []map[string]any `json:"data"`
}

// Probe runs until its context is cancelled or an error occurs.
type Probe interface {
	Run(context.Context, func(Message) error) error
}

// Output must support concurrent Emit calls and release resources in Close.
type Output interface {
	Emit(Message) error
	Close() error
}
