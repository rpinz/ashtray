package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// PreflightProbes checks configured probe executables and required local inputs.
func PreflightProbes(ctx context.Context, cfg Config) error {
	for _, p := range cfg.Probes {
		if _, err := exec.LookPath(p.Command); err != nil {
			return fmt.Errorf("probe %q: fping executable: %w", p.Name, err)
		}
	}
	for _, p := range cfg.SmokeDNSProbes {
		if _, err := exec.LookPath(p.Command); err != nil {
			return fmt.Errorf("probe %q: dig executable: %w", p.Name, err)
		}
	}
	for _, p := range cfg.SmokeQstatProbes {
		if _, err := exec.LookPath(p.Command); err != nil {
			return fmt.Errorf("probe %q: qstat executable: %w", p.Name, err)
		}
	}
	for _, p := range cfg.SmokeSipSakProbes {
		if _, err := exec.LookPath(p.Command); err != nil {
			return fmt.Errorf("probe %q: sipsak executable: %w", p.Name, err)
		}
	}
	checkedIRTT := make(map[string]bool)
	for _, p := range cfg.SmokeIRTTProbes {
		if _, err := exec.LookPath(p.Command); err != nil {
			return fmt.Errorf("probe %q: irtt executable: %w", p.Name, err)
		}
		if !checkedIRTT[p.Command] {
			if err := p.CheckVersion(ctx); err != nil {
				return fmt.Errorf("probe %q: %w", p.Name, err)
			}
			checkedIRTT[p.Command] = true
		}
	}
	for _, p := range cfg.SmokeNFSProbes {
		if _, err := exec.LookPath(p.Command); err != nil {
			return fmt.Errorf("probe %q: nfsping executable: %w", p.Name, err)
		}
	}
	for _, p := range cfg.SmokeCurlProbes {
		if _, err := exec.LookPath(p.Command); err != nil {
			return fmt.Errorf("probe %q: curl executable: %w", p.Name, err)
		}
	}
	for _, p := range cfg.SmokeTCPProbes {
		if _, err := exec.LookPath(p.Command); err != nil {
			return fmt.Errorf("probe %q: TCPPing executable: %w", p.Name, err)
		}
	}
	for _, p := range cfg.SmokeTraceroutePingProbes {
		if _, err := exec.LookPath(p.Command); err != nil {
			return fmt.Errorf("probe %q: traceroute executable: %w", p.Name, err)
		}
	}
	for _, p := range cfg.SmokeEchoPingProbes {
		if _, err := exec.LookPath(p.Command); err != nil {
			return fmt.Errorf("probe %q: echoping executable: %w", p.Name, err)
		}
	}
	checkedSSH := make(map[string]string)
	for _, p := range cfg.SmokeSSHProbes {
		if _, err := exec.LookPath(p.Command); err != nil {
			return fmt.Errorf("probe %q: ssh-keyscan executable: %w", p.Name, err)
		}
		if p.InitHost != "" {
			if previous, ok := checkedSSH[p.Command]; ok {
				if previous != p.InitHost {
					return fmt.Errorf("probe %q: inconsistent SSH initialization host", p.Name)
				}
				continue
			}
			if err := p.CheckInitHost(ctx); err != nil {
				return fmt.Errorf("probe %q: %w", p.Name, err)
			}
			checkedSSH[p.Command] = p.InitHost
		}
	}
	for _, p := range cfg.MTRProbes {
		for _, command := range []string{p.Command, p.Traceroute} {
			if _, err := exec.LookPath(command); err != nil {
				return fmt.Errorf("probe %q: executable %q: %w", p.Name, command, err)
			}
		}
	}
	for _, p := range cfg.CommandProbes {
		if err := p.CheckExecutables(); err != nil {
			return fmt.Errorf("probe %q: %w", p.Name, err)
		}
	}
	for _, p := range cfg.LogProbes {
		path := p.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(p.BaseDir, path)
		}
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("probe %q: log file: %w", p.Name, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("probe %q: log path is not a regular file", p.Name)
		}
	}
	return nil
}
