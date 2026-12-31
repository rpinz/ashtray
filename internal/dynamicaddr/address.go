// Package dynamicaddr reads native SmokePing dynamic address registrations.
package dynamicaddr

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
)

// ModTimeField associates a probe result with the registration it actually used.
const ModTimeField = "_smokeping_dynamic_mtime"

// SNMPFile returns the sibling identity file used by Perl SmokePing.
func SNMPFile(addressFile string) string {
	return strings.TrimSuffix(addressFile, ".adr") + ".snmp"
}

// Read opens the registration once, so an atomic replacement cannot mix its
// address with the new file's modification time.
func Read(path string) (string, int64, error) {
	if _, err := os.Stat(SNMPFile(path)); err == nil {
		return "", 0, errors.New("SmokePing dynamic SNMP identity validation is unsupported")
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", 0, fmt.Errorf("stat SmokePing dynamic SNMP identity: %w", err)
	}
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, errors.New("SmokePing dynamic address is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, 1025))
	if err != nil {
		return "", 0, err
	}
	address := strings.TrimSpace(string(data))
	if len(data) > 1024 || net.ParseIP(address) == nil {
		return "", 0, errors.New("invalid SmokePing dynamic address file")
	}
	return address, info.ModTime().Unix(), nil
}
