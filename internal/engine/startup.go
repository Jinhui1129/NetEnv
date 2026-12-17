package engine

import (
	"context"
	"errors"
	"time"

	"netenv/internal/store"
)

// The launching process holds the environment lock. Another CLI can signal it
// in SQLite while an Engine API call (including an image pull) is blocked.
func watchStop(parent context.Context, db *store.DB, id, op string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				stop, err := db.StopRequested(id, op)
				if stop || err != nil {
					cancel()
					return
				}
			}
		}
	}()
	return ctx, func() { cancel(); <-done }
}

func startFailure(err error, stage string) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "CANCELLED"
	case errors.Is(err, MissingGuard):
		return "GUARD_MISSING"
	case errors.Is(err, ImageFailed):
		return "IMAGE_PULL_FAILED"
	case errors.Is(err, Ownership):
		return "OWNER_MISMATCH"
	case errors.Is(err, ProfileMissing):
		return "PROFILE_MISSING"
	case errors.Is(err, Cleanup):
		return "CLEANUP_INCOMPLETE"
	case errors.Is(err, Unavailable):
		return "ENGINE_UNAVAILABLE"
	case errors.Is(err, Unsafe):
		return "POLICY_UNVERIFIED"
	case errors.Is(err, Timeout):
		return stage + "_TIMEOUT"
	default:
		return stage + "_FAILED"
	}
}
