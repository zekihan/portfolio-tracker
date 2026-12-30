package price

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zekihan/portfolio-tracker/internal/models"
)

func TestSnapshotRefreshSharesOneWaitWindow(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		deadline := time.Now().Add(time.Second)
		ctx := WithSnapshotRefreshDeadline(t.Context(), deadline)
		cached := &models.PriceCacheEntry{Price: 10, Currency: "TRY"}
		flight := &priceFlight{done: make(chan struct{})}

		for range 2 {
			quote, err := refreshingQuote(ctx, flight, cached, nil)
			if err != nil || quote.Value != 10 || !quote.IsStale || quote.IsFailed {
				t.Fatalf("pending quote = %+v, %v", quote, err)
			}

			if !time.Now().Equal(deadline) {
				t.Fatalf("wait ended at %v, want shared deadline %v", time.Now(), deadline)
			}
		}
	})
}

func TestSnapshotRefreshStopsWaitingOnCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(
		WithSnapshotRefreshDeadline(t.Context(), time.Now().Add(time.Minute)),
	)
	cancel()

	flight := &priceFlight{done: make(chan struct{})}

	_, err := refreshingQuote(ctx, flight, &models.PriceCacheEntry{Price: 10}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled snapshot wait = %v", err)
	}
}

func TestSnapshotRefreshCanUseFreshFallback(t *testing.T) {
	t.Parallel()

	primary := &regressionFXGetter{name: "Frankfurter", ttl: time.Minute, fail: true}
	fallback := &regressionFXGetter{name: "Yahoo Finance", ttl: time.Minute}
	service := newRefreshTestService(t, primary, fallback)
	seedRecoveryFX(t, service, primary.Name(), "USD", 30, time.Hour)
	ctx := WithSnapshotRefreshDeadline(t.Context(), time.Now().Add(time.Second))

	quote, err := service.GetUSDTTRYQuote(ctx)
	if err != nil || quote.Value != 40 || quote.Source != fallback.Name() || quote.IsFailed ||
		quote.IsStale {
		t.Fatalf("FX after primary failure = %+v, %v", quote, err)
	}
}

func TestSnapshotRefreshKeepsCachedRateOnWriteFailure(t *testing.T) {
	t.Parallel()

	primary := &regressionFXGetter{name: "Frankfurter", ttl: time.Minute}
	service := newRefreshTestService(t, primary)
	seedRecoveryFX(t, service, primary.Name(), "USD", 30, time.Hour)

	_, err := service.db.ExecContext(t.Context(), `CREATE TRIGGER reject_cache_write
 BEFORE UPDATE ON price_cache BEGIN SELECT RAISE(ABORT, 'cache write rejected'); END`)
	if err != nil {
		t.Fatal(err)
	}

	ctx := WithSnapshotRefreshDeadline(t.Context(), time.Now().Add(time.Second))

	quote, err := service.GetUSDTTRYQuote(ctx)
	if err != nil || quote.Value != 30 || !quote.IsStale || !quote.IsFailed || quote.Error == nil {
		t.Fatalf("expected the last rate with failure metadata, got %+v, %v", quote, err)
	}
}

func TestSnapshotRefreshCannotReuseSupersededQuote(t *testing.T) {
	t.Parallel()
	ctx := WithSnapshotRefreshDeadline(t.Context(), time.Now().Add(time.Minute))
	flight := &priceFlight{done: make(chan struct{}), err: errQuoteSuperseded}
	close(flight.done)

	quote, err := refreshingQuote(ctx, flight, &models.PriceCacheEntry{Price: 10}, nil)
	if !errors.Is(err, errQuoteSuperseded) || quote.Value != 0 {
		t.Fatalf("superseded refresh returned %+v, %v", quote, err)
	}
}
