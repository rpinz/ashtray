//go:build !linux && !darwin && !dragonfly && !freebsd && !netbsd && !openbsd

package app

import (
	"errors"
	"os"
)

func openIncidentTraceConfig(string) (*os.File, error) {
	return nil, errors.New("incident trace config loading is not supported on this platform")
}

func validateIncidentTraceConfigFile(*os.File) error {
	return errors.New("incident trace config loading is not supported on this platform")
}
