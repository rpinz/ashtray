package smokeping

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
)

// PrepareMaintenanceControl drains the single-target sender spool before a
// pause handshake. The caller must prevent new target observations until the
// handshake and pause are complete.
func (o *SlaveOutput) PrepareMaintenanceControl(ctx context.Context) error {
	if ctx == nil {
		return errors.New("coordinated maintenance requires a context")
	}
	if err := o.ValidateMaintenanceControl(); err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := o.flush(); err != nil {
		return err
	}
	if len(o.spool.Records) != 0 {
		return errors.New("coordinated maintenance requires an acknowledged empty sender spool")
	}
	return ctx.Err()
}

// SetMaintenanceRoots installs the explicitly trusted receiver CA pool for
// both replayed sender records and future generation-tagged samples. Call
// before starting the sender so no legacy acknowledgement can race setup.
func (o *SlaveOutput) SetMaintenanceRoots(roots *x509.CertPool) error {
	if err := o.ValidateMaintenanceControl(); err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if roots != nil {
		o.client.Transport = &http.Transport{Proxy: http.ProxyFromEnvironment,
			TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	}
	o.maintenanceEnabled = true
	return nil
}

// MaintenanceStateBinding pins the sender destination, target configuration
// and secret without storing the secret in the checkpoint.
func (o *SlaveOutput) MaintenanceStateBinding() (string, error) {
	if err := o.ValidateMaintenanceControl(); err != nil {
		return "", err
	}
	data, err := json.Marshal(struct {
		Master, Sender string
		Targets        map[string]SlaveTarget
	}{o.config.MasterURL, o.config.SlaveName, o.config.Targets})
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, _ = hash.Write([]byte("ashtray-sender-maintenance-binding-v1\x00"))
	_, _ = hash.Write(data)
	_, _ = hash.Write([]byte{0})
	_, _ = hash.Write(o.secret)
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// ValidateMaintenanceControl checks the sender-side prerequisites without
// contacting the receiver or changing the spool.
func (o *SlaveOutput) ValidateMaintenanceControl() error {
	if o == nil || len(o.config.Targets) != 1 || len(o.secret) < 32 {
		return errors.New("coordinated maintenance requires a single-target sender and a 32-byte secret")
	}
	return nil
}

// EnableMaintenanceGeneration enables new observations only after the caller
// has durably authenticated and recorded the matching receiver generation.
func (o *SlaveOutput) EnableMaintenanceGeneration(generation uint64) error {
	if err := o.ValidateMaintenanceControl(); err != nil {
		return err
	}
	if generation != 1 {
		return errors.New("unsupported sender maintenance generation")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, record := range o.spool.Records {
		if record.Generation != generation {
			return errors.New("sender spool contains an earlier maintenance generation")
		}
	}
	o.maintenanceGeneration = generation
	return nil
}

// SendMaintenanceControl contacts the sender's configured HTTPS receiver using
// the same secret as its sample transport.
func (o *SlaveOutput) SendMaintenanceControl(ctx context.Context, roots *x509.CertPool,
	cfg ReceiverMaintenanceBarrierConfig, action string) error {
	if o == nil || o.config.SlaveName != cfg.Sender || len(o.config.Targets) != 1 {
		return errors.New("maintenance sender identity mismatch")
	}
	matched := false
	for _, target := range o.config.Targets {
		matched = target.Path == cfg.Target && target.Host == cfg.Host
	}
	u, err := url.Parse(o.config.MasterURL)
	if err != nil || !matched || u.Scheme != "https" || u.Path != "/smokeping" || u.RawQuery != "" ||
		u.ForceQuery || u.Fragment != "" || u.User != nil {
		return errors.New("coordinated maintenance requires an HTTPS Go receiver endpoint")
	}
	u.Path = "/smokeping/maintenance"
	return SendMaintenanceControl(ctx, roots, u.String(), cfg, o.secret, action)
}
