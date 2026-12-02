package main

import (
	"context"
	"log/slog"
	"time"
)

// expiredSecrets deletes the secrets past their expiry.
type expiredSecrets interface {
	// DeleteExpired deletes every secret that expires at or before now and
	// returns how many it deleted.
	DeleteExpired(ctx context.Context, now time.Time) (int64, error)
}

// cleanupExpiredSecrets is the sample's scheduled cleanup: it deletes the
// expired secrets and logs how many.
func cleanupExpiredSecrets(store expiredSecrets) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		n, err := store.DeleteExpired(ctx, time.Now())
		if err != nil {
			return err
		}
		slog.InfoContext(ctx, "expired secrets deleted", "count", n)
		return nil
	}
}
