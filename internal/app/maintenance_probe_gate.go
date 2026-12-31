package app

import (
	"context"
	"errors"
	"fmt"

	probeutil "github.com/rpinz/ashtray/internal/probe"
)

type maintenanceProbeGateKey struct{}

// withMaintenanceProbeGate installs a per-target pre-measurement gate for the
// serial and fork runners. ErrSkipCycle skips only the named target.
func withMaintenanceProbeGate(ctx context.Context, gate func(context.Context, string) error) context.Context {
	if gate == nil {
		return ctx
	}
	return context.WithValue(ctx, maintenanceProbeGateKey{}, gate)
}

func checkMaintenanceProbeGate(ctx context.Context, name string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	gate, ok := ctx.Value(maintenanceProbeGateKey{}).(func(context.Context, string) error)
	if !ok || gate == nil {
		return false, nil
	}
	err := gate(ctx, name)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return false, ctxErr
	}
	if errors.Is(err, probeutil.ErrSkipCycle) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("probe %q maintenance gate: %w", name, err)
	}
	return false, nil
}
