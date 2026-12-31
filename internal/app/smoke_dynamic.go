package app

import (
	"crypto/md5"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/rpinz/ashtray/internal/dynamicaddr"
)

// ValidateLegacyDynamicRegistration requires explicit consent for the legacy
// query-secret registration protocol before starting dynamic targets.
func ValidateLegacyDynamicRegistration(cfg Config) error {
	if len(cfg.SmokeDynamicTargets) != 0 && !cfg.AllowLegacyDynamicRegistration {
		return errors.New("dynamic targets require --allow-legacy-dynamic-registration; legacy registration exposes query secrets and uses MD5")
	}
	return nil
}

func smokeDynamicAddressHandler(next http.Handler, cfg Config) http.Handler {
	if len(cfg.SmokeDynamicTargets) == 0 {
		return next
	}
	locks := make(map[string]*sync.Mutex, len(cfg.SmokeDynamicTargets))
	for target := range cfg.SmokeDynamicTargets {
		locks[target] = &sync.Mutex{}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetParam, secret := r.URL.Query().Get("target"), r.URL.Query().Get("secret")
		if targetParam == "" || secret == "" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		target := strings.ReplaceAll(targetParam, ".", "/")
		expected, ok := cfg.SmokeDynamicTargets[target]
		sum := md5.Sum([]byte(secret))
		actual := base64.RawStdEncoding.EncodeToString(sum[:])
		if !ok || subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) != 1 {
			http.NotFound(w, r)
			return
		}
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = strings.Trim(r.RemoteAddr, "[]")
		}
		address := net.ParseIP(host)
		if address == nil {
			http.Error(w, "invalid client address", http.StatusBadRequest)
			return
		}
		addressFile := filepath.Join(cfg.SmokeDynamicDir, filepath.FromSlash(target)+".adr")
		locks[target].Lock()
		defer locks[target].Unlock()
		if err := writeSmokeDynamicAddress(addressFile, address.String()); err != nil {
			http.Error(w, "failed to update dynamic address", http.StatusInternalServerError)
			return
		}
		if err := os.Remove(dynamicaddr.SNMPFile(addressFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			http.Error(w, "failed to clear unsupported dynamic identity", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
}

func writeSmokeDynamicAddress(path, address string) error {
	if data, err := os.ReadFile(path); err == nil {
		current := strings.TrimSuffix(strings.SplitN(string(data), "\n", 2)[0], "\r")
		if current == address {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read previous dynamic address: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create dynamic address directory: %w", err)
	}
	file, err := os.CreateTemp(dir, ".dynamic-address-*")
	if err != nil {
		return fmt.Errorf("create dynamic address temp file: %w", err)
	}
	temp := file.Name()
	defer os.Remove(temp)
	if err := file.Chmod(0644); err != nil {
		_ = file.Close()
		return fmt.Errorf("set dynamic address permissions: %w", err)
	}
	if _, err := file.WriteString(address + "\n"); err != nil {
		_ = file.Close()
		return fmt.Errorf("write dynamic address: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync dynamic address: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close dynamic address: %w", err)
	}
	if err := os.Rename(temp, path); err != nil {
		return fmt.Errorf("replace dynamic address: %w", err)
	}
	return nil
}
