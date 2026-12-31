// Package extensions loads user-provided Go plugins.
package extensions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"plugin"
	"reflect"
	"regexp"

	"github.com/rpinz/ashtray/pluginapi"
)

var validType = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type Instance struct {
	Name, Type string
	Config     map[string]any
}

func Resolve(kind string, paths []string) (string, error) {
	if !validType.MatchString(kind) {
		return "", fmt.Errorf("invalid Go plugin type %q", kind)
	}
	for _, path := range paths {
		filename := filepath.Join(path, kind+".so")
		info, err := os.Stat(filename)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("inspect plugin %q: %w", filename, err)
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("plugin %q is not a regular file", filename)
		}
		return filename, nil
	}
	return "", fmt.Errorf("Go plugin %q not found in configured search paths", kind)
}

func load(kind string, paths []string) (*plugin.Plugin, error) {
	filename, err := Resolve(kind, paths)
	if err != nil {
		return nil, err
	}
	p, err := plugin.Open(filename)
	if err != nil {
		return nil, fmt.Errorf("load plugin %q: %w", filename, err)
	}
	symbol, err := p.Lookup("AshtrayPluginAPIVersion")
	if err != nil {
		return nil, fmt.Errorf("plugin %q has no AshtrayPluginAPIVersion: %w", filename, err)
	}
	version, ok := symbol.(*int)
	if !ok || *version != pluginapi.Version {
		return nil, fmt.Errorf("plugin %q requires API version %d", filename, pluginapi.Version)
	}
	return p, nil
}

func NewProbe(instance Instance, paths []string) (pluginapi.Probe, error) {
	p, err := load(instance.Type, paths)
	if err != nil {
		return nil, err
	}
	symbol, err := p.Lookup("NewProbe")
	if err != nil {
		return nil, fmt.Errorf("plugin %q has no NewProbe: %w", instance.Type, err)
	}
	constructor, ok := symbol.(func(map[string]any) (pluginapi.Probe, error))
	if !ok {
		return nil, fmt.Errorf("plugin %q has incompatible NewProbe signature", instance.Type)
	}
	probe, err := constructor(instance.Config)
	if err != nil {
		return nil, err
	}
	if isNil(probe) {
		return nil, fmt.Errorf("plugin %q returned a nil probe", instance.Type)
	}
	return probe, nil
}

func NewOutput(ctx context.Context, instance Instance, paths []string) (pluginapi.Output, error) {
	p, err := load(instance.Type, paths)
	if err != nil {
		return nil, err
	}
	symbol, err := p.Lookup("NewOutput")
	if err != nil {
		return nil, fmt.Errorf("plugin %q has no NewOutput: %w", instance.Type, err)
	}
	constructor, ok := symbol.(func(context.Context, map[string]any) (pluginapi.Output, error))
	if !ok {
		return nil, fmt.Errorf("plugin %q has incompatible NewOutput signature", instance.Type)
	}
	output, err := constructor(ctx, instance.Config)
	if err != nil {
		return nil, err
	}
	if isNil(output) {
		return nil, fmt.Errorf("plugin %q returned a nil output", instance.Type)
	}
	return output, nil
}

func isNil(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}
