package web

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"io"
	"net/http"
	"os"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// DashboardAuth holds the hashes of one dashboard user's credentials.
type DashboardAuth struct {
	user, password [sha256.Size]byte
}

// LoadDashboardAuth reads an owner-only file containing one username:password pair.
func LoadDashboardAuth(path string) (*DashboardAuth, error) {
	return loadBasicAuth("dashboard", path)
}

// LoadMetricsAuth reads one owner-only metrics username:password pair.
func LoadMetricsAuth(path string) (*DashboardAuth, error) {
	return loadBasicAuth("metrics", path)
}

func loadBasicAuth(scope, path string) (*DashboardAuth, error) {
	if path == "" {
		return nil, nil
	}
	data, err := readProtectedFile(path, scope+" auth", 4096, true)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimSuffix(data, []byte("\n"))
	data = bytes.TrimSuffix(data, []byte("\r"))
	user, password, ok := bytes.Cut(data, []byte(":"))
	if !ok || len(user) == 0 || len(password) == 0 || !utf8.Valid(data) || bytes.IndexFunc(data, unicode.IsControl) >= 0 {
		return nil, fmt.Errorf("%s auth file must contain one nonempty username:password pair", scope)
	}
	return &DashboardAuth{user: sha256.Sum256(user), password: sha256.Sum256(password)}, nil
}

func readProtectedFile(path, kind string, limit int64, ownerOnly bool) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s file: %w", kind, err)
	}
	file := os.NewFile(uintptr(fd), kind)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat %s file: %w", kind, err)
	}
	mask := os.FileMode(0022)
	if ownerOnly {
		mask = 0077
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&mask != 0 {
		return nil, fmt.Errorf("%s file has unsafe type or permissions", kind)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s file: %w", kind, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s file exceeds %d bytes", kind, limit)
	}
	return data, nil
}

// Protect wraps a dashboard handler; it does not provide transport encryption.
func (a *DashboardAuth) Protect(next http.Handler) http.Handler {
	return a.protect(next, "Ashtray dashboard")
}

// ProtectMetrics wraps the metrics endpoint with optional basic authentication.
func (a *DashboardAuth) ProtectMetrics(next http.Handler) http.Handler {
	return a.protect(next, "Ashtray metrics")
}

func (a *DashboardAuth) protect(next http.Handler, realm string) http.Handler {
	if a == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Add("Vary", "Authorization")
		username, password, ok := r.BasicAuth()
		userHash, passwordHash := sha256.Sum256([]byte(username)), sha256.Sum256([]byte(password))
		match := subtle.ConstantTimeCompare(userHash[:], a.user[:]) & subtle.ConstantTimeCompare(passwordHash[:], a.password[:])
		if !ok || match != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="`+realm+`", charset="UTF-8"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
