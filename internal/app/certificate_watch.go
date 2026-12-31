package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func runCertificateWatch(ctx context.Context, target smokeping.CertificateWatchTarget, output *smokeping.AlertOutput, slots chan struct{}) error {
	return runCertificateWatchWithCheck(ctx, target, output, slots, smokeping.CheckCertificate)
}

func runCertificateWatchWithCheck(
	ctx context.Context,
	target smokeping.CertificateWatchTarget,
	output *smokeping.AlertOutput,
	slots chan struct{},
	check func(context.Context, smokeping.CertificateWatchTarget, time.Time) smokeping.CertificateWatchResult,
) error {
	if output == nil || check == nil || target.Interval < time.Minute || target.Interval > 24*time.Hour {
		return errors.New("invalid certificate watch runtime configuration")
	}
	ticker := time.NewTicker(target.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case slots <- struct{}{}:
		}
		result := check(ctx, target, time.Now())
		<-slots
		if ctx.Err() != nil {
			return nil
		}
		if err := output.EmitCertificate(result, time.Now()); err != nil {
			return fmt.Errorf("persist certificate alert transition: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
