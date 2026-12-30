package handlers

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/zekihan/portfolio-tracker/internal/db"
	"github.com/zekihan/portfolio-tracker/internal/price"
	"github.com/zekihan/portfolio-tracker/internal/services"
)

func TestRefreshWarmsDisplayRatesForCacheOnlyReads(t *testing.T) {
	t.Chdir("../..")

	for _, scenario := range []struct {
		name, query string
		hasHolding  bool
		wantCalls   int64
	}{
		{"empty", "", false, 1},
		{"empty in euros", "?currency=EUR", false, 2},
		{"lira cash in euros", "?currency=EUR", true, 2},
		{"lira cash", "", true, 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			database, err := db.Open(filepath.Join(t.TempDir(), "portfolio.db"))
			if err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { _ = database.Close() })

			if scenario.hasHolding {
				_, err = database.ExecContext(t.Context(), `INSERT INTO holdings
 (name, asset_type, base_currency, quantity, manual_price, price_provider)
 VALUES ('Test cash', 'Cash', 'TRY', 20, 1, 'Manual')`)
				if err != nil {
					t.Fatal(err)
				}
			}

			var calls atomic.Int64

			registry := price.NewRegistry()
			registry.Register(&boundaryGetter{name: "Frankfurter", calls: &calls})
			prices := price.NewService(database, registry)

			t.Cleanup(func() { _ = prices.Close() })

			holdings := services.NewHoldingService(database, prices)
			router := New(
				holdings,
				services.NewSnapshotService(database, prices, holdings),
				services.NewSettingsService(database),
				prices,
			).SetupRoutes()

			request := httptest.NewRequestWithContext(
				t.Context(), http.MethodPost, "/api/sources/refresh"+scenario.query, nil,
			)
			request.Header.Set("X-Portfolio-Action", "1")
			request.Header.Set(portfolioGenerationHeader, "0")

			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)

			if response.Code != http.StatusOK {
				t.Fatalf("refresh returned %d", response.Code)
			}

			for _, path := range []string{"/", "/holdings"} {
				response = httptest.NewRecorder()
				router.ServeHTTP(response, httptest.NewRequestWithContext(
					t.Context(), http.MethodGet, path+scenario.query, nil,
				))

				if response.Code != http.StatusOK {
					t.Errorf("GET %s after refresh returned %d", path+scenario.query, response.Code)
				}
			}

			if calls.Load() != scenario.wantCalls {
				t.Errorf("FX calls = %d, want %d", calls.Load(), scenario.wantCalls)
			}

			saved, err := db.GetSettingContext(t.Context(), database, "display_currency")
			if err != nil || saved != "TRY" {
				t.Fatalf("saved currency = %q, err = %v", saved, err)
			}
		})
	}
}
