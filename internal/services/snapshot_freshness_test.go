package services

import (
	"context"
	"testing"
	"time"

	"github.com/zekihan/portfolio-tracker/internal/db"
	"github.com/zekihan/portfolio-tracker/internal/models"
	"github.com/zekihan/portfolio-tracker/internal/price"
)

type hourlyQuoteGetter struct{ name string }

func (getter hourlyQuoteGetter) Name() string       { return getter.name }
func (getter hourlyQuoteGetter) Type() string       { return "Stock/ETF" }
func (getter hourlyQuoteGetter) TTL() time.Duration { return 15 * time.Minute }

func (getter hourlyQuoteGetter) GetPrice(
	_ context.Context,
	instrument string,
) (models.Price, error) {
	quote := models.Price{Source: getter.name, Currency: "TRY"}

	switch instrument {
	case "USD", "USDTRY=X":
		quote.Value = 45
	case "EUR", "EURTRY=X":
		quote.Value = 54
	default:
		quote.Value, quote.Currency = 12, "USD"
	}

	return quote, nil
}

func TestScheduledSnapshotRefreshesExpiredQuotesBeforeSaving(t *testing.T) {
	t.Parallel()
	database := valuationDatabase(t)

	_, err := database.ExecContext(t.Context(), `INSERT INTO snapshot_runs (slot,owner,acquired_at)
VALUES (1,'hourly',0);
INSERT INTO holdings (name,asset_type,quantity,price_provider,instrument_id,base_currency)
VALUES ('Example stock','Stock',2,'Example market','ABC','USD');
INSERT INTO price_cache (provider,instrument_id,price,currency,source,expires_at)
VALUES ('Example market','ABC',10,'USD','fixture',CURRENT_TIMESTAMP);
UPDATE price_cache SET fetched_at=datetime('now','-1 hour'), expires_at=datetime('now','-45 minutes')`)
	if err != nil {
		t.Fatal(err)
	}

	registry := price.NewRegistry()
	registry.Register(hourlyQuoteGetter{name: "Frankfurter"})
	registry.Register(hourlyQuoteGetter{name: "Example market"})
	prices := price.NewService(database, registry)

	t.Cleanup(func() { _ = prices.Close() })

	snapshots := NewSnapshotService(database, prices, NewHoldingService(database, prices))

	err = snapshots.CreateSnapshot(db.WithSnapshotClaim(t.Context(), 1, "hourly"))
	if err != nil {
		t.Fatal(err)
	}

	saved, err := snapshots.GetSnapshots(t.Context(), 1, 0, 1)
	if err != nil || len(saved) != 1 {
		t.Fatalf("saved %d snapshots, %v", len(saved), err)
	}

	assertFreshHourlySnapshot(t, &saved[0])

	history, err := snapshots.GetHoldingHistory(t.Context(), 1, 1)
	if err != nil || len(history) != 1 || history[0].ValueEUR == nil || *history[0].ValueEUR != 20 {
		t.Fatalf("hourly EUR holding history = %+v, %v", history, err)
	}
}

func assertFreshHourlySnapshot(t *testing.T, point *models.Snapshot) {
	t.Helper()

	if point.TotalValueTRY != 1080 || point.TotalValueUSD != 24 || point.USDTRYRate != 45 ||
		point.TotalValueEUR == nil || *point.TotalValueEUR != 20 ||
		point.EURTRYRate == nil || *point.EURTRYRate != 54 ||
		point.StaleCount != 0 || point.FailedCount != 0 {
		t.Fatalf("hourly snapshot used prior quotes or omitted EUR: %+v", point)
	}
}
