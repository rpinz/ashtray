package command

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

func TestArguments(t *testing.T) {
	got, err := arguments(`tool "{host}" 'hello world' "" a\ b {{literal}}`, "host name")
	want := []string{"tool", "host name", "hello world", "", "a b", "{literal}"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
	for _, s := range []string{`tool "unterminated`, `tool \`, `tool {other}`, ""} {
		if _, err := arguments(s, "host"); err == nil {
			t.Errorf("expected error for %q", s)
		}
	}
}

func TestCommandProbe(t *testing.T) {
	command := filepath.Join(t.TempDir(), "output")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'host: \"%s\"\\nvalue: 42\\n' \"$1\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p := Probe{Name: "custom", Command: command + ` "{host}"`, Hosts: []string{"one", "two words"}, Interval: time.Second}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if msg.Type != "command" || msg.Source != "custom" || len(msg.Data) != 2 || msg.Data[1]["host"] != "two words" || msg.Data[1]["value"] != 42 {
		t.Fatalf("unexpected result: %#v", msg)
	}
	ctx, cancel := context.WithCancel(context.Background())
	err = p.Run(ctx, func(message.Message) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestCommandFailures(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "command")
	p := Probe{Name: "custom", Command: path, Hosts: []string{"host"}, Interval: time.Second}
	for _, script := range []string{
		"#!/bin/sh\nexit 1\n",
		"#!/bin/sh\nprintf 'scalar\\n'\n",
		"#!/bin/sh\nprintf 'key: value\\n---\\nkey: another\\n'\n",
	} {
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Once(context.Background()); err == nil {
			t.Fatalf("expected failure for %s", strings.TrimSpace(script))
		}
	}
}
