package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/zekihan/portfolio-tracker/internal/db"
	"github.com/zekihan/portfolio-tracker/internal/models"
	"github.com/zekihan/portfolio-tracker/internal/price"
)

var errUnsupportedQuoteCurrency = errors.New(
	"unsupported quote currency: only TRY, USD and EUR can be valued",
)

type HoldingService struct {
	db       *sqlx.DB
	priceSvc *price.Service
}

func NewHoldingService(database *sqlx.DB, priceSvc *price.Service) *HoldingService {
	return &HoldingService{db: database, priceSvc: priceSvc}
}

func (service *HoldingService) GetAll(ctx context.Context) ([]models.Holding, error) {
	var holdings []models.Holding

	err := service.db.SelectContext(
		ctx,
		&holdings,
		"SELECT "+holdingColumns+" FROM holdings ORDER BY created_at DESC",
	)

	return holdings, wrapOperationError("GetAll", err)
}

func (service *HoldingService) GetByID(ctx context.Context, id int) (*models.Holding, error) {
	var holding models.Holding

	err := service.db.GetContext(
		ctx,
		&holding,
		"SELECT "+holdingColumns+" FROM holdings WHERE id = ?",
		id,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // Absence is a successful lookup result.
	}

	return &holding, wrapOperationError("GetByID", err)
}

func (service *HoldingService) UpdateEstPrice(ctx context.Context, id int, estPrice float64) error {
	result, err := db.ExecPortfolioMutation(ctx, service.db,
		"UPDATE holdings SET est_price = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		estPrice,
		id,
	)

	return holdingMutationResult("UpdateEstPrice", result, err)
}

func (service *HoldingService) UpdateManualPrice(ctx context.Context, id int, quote float64) error {
	result, err := db.ExecPortfolioMutation(
		ctx, service.db,
		`UPDATE holdings SET manual_price = ?, manual_price_at = CURRENT_TIMESTAMP,
updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		quote,
		id,
	)

	return holdingMutationResult("UpdateManualPrice", result, err)
}

func (service *HoldingService) ClearManualPrice(ctx context.Context, id int) error {
	result, err := db.ExecPortfolioMutation(
		ctx,
		service.db,
		"UPDATE holdings SET manual_price = 0, manual_price_at = NULL, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		id,
	)

	return holdingMutationResult("ClearManualPrice", result, err)
}

func (service *HoldingService) Delete(ctx context.Context, id int) error {
	result, err := db.ExecPortfolioMutation(
		ctx,
		service.db,
		"DELETE FROM holdings WHERE id = ?",
		id,
	)

	return holdingMutationResult("Delete", result, err)
}

func (service *HoldingService) GetWithPrices(
	ctx context.Context,
	displayCurrency string,
) ([]models.HoldingWithPrice, error) {
	return service.getWithPrices(ctx, displayCurrency, valuationBudget)
}

var errNonFiniteDashboardTotals = errors.New("non-finite dashboard totals")

func areFiniteValues(values ...float64) bool {
	for _, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return false
		}
	}

	return true
}

//nolint:gocognit,gocyclo // Currency totals, allocations, completeness and FX quality are independent.
func (service *HoldingService) GetDashboardData(
	ctx context.Context,
	displayCurrency string,
) (*models.DashboardData, error) {
	holdings, fxQuote, eurQuote, err := service.getValuations(
		ctx,
		valuationBudget,
		displayCurrency,
		currentAndEstimatedValues,
	)
	if err != nil {
		return nil, err
	}

	eurUsed := displayCurrency == restoreCurrencyEUR

	var totalTRY, totalUSD, totalEUR, estTotalTRY, estTotalUSD, estTotalEUR float64

	staleCount, failedCount, coverageCount, valuedCount, estimatedValuedCount := 0, 0, 0, 0, 0
	allocType := make(map[string]float64)
	allocBasket := make(map[string]float64)
	allocLoc := make(map[string]float64)
	allocCurr := make(map[string]float64)

	for index := range holdings {
		holding := holdings[index]
		eurUsed = eurUsed || currentAndEstimatedValues.holdingNeedsEUR(&holding)
		// A zero position has a known contribution even when its unit quote is unavailable.
		if holding.ValuationAvailable || holding.Quantity == 0 {
			valuedCount++
		}
		// Currency-specific totals must not depend on the allocation display currency.
		totalTRY += holding.NormTotalTRY
		totalUSD += holding.NormTotalUSD
		totalEUR += holding.NormTotalEUR
		estTotalTRY += holding.NormEstTotalTRY
		estTotalUSD += holding.NormEstTotalUSD
		estTotalEUR += holding.NormEstTotalEUR

		if holding.IsStale {
			staleCount++
		}

		if holding.IsFailed {
			failedCount++
		}

		if holding.EstPrice > 0 {
			coverageCount++
		}

		if holding.EstimatedValuationAvailable {
			estimatedValuedCount++
		}

		// Allocations based on current value.
		val := holding.NormTotalTRY

		switch displayCurrency {
		case "USD":
			val = holding.NormTotalUSD
		case restoreCurrencyEUR:
			val = holding.NormTotalEUR
		}

		if val > 0 {
			allocType[string(holding.AssetType)] += val

			basket := holding.Basket
			if basket == "" {
				basket = "Unassigned"
			}

			allocBasket[basket] += val

			location := holding.Location
			if location == "" {
				location = "Unassigned"
			}

			allocLoc[location] += val

			allocCurr[holding.BaseCurrency] += val
		}
	}

	if !areFiniteValues(totalTRY, totalUSD, totalEUR, estTotalTRY, estTotalUSD, estTotalEUR) {
		return nil, errNonFiniteDashboardTotals
	}

	providerHealth, err := service.priceSvc.GetProviderHealthContext(ctx)
	if err != nil {
		return nil, wrapOperationError("GetDashboardData", err)
	}

	fxFetchedAt := fxQuote.FetchedAt
	if eurUsed {
		fxFetchedAt = oldestFXTime(fxFetchedAt, eurQuote.FetchedAt)
	}

	return &models.DashboardData{
		ValuationComplete:          valuedCount == len(holdings),
		EstimatedValuationComplete: estimatedValuedCount == len(holdings),
		EstimatedValuedCount:       estimatedValuedCount,
		ValuedCount:                valuedCount,
		UnvaluedCount:              len(holdings) - valuedCount,
		CurrentValueEUR:            totalEUR,
		EstimatedValueEUR:          estTotalEUR,
		EURTRYRate:                 eurQuote.Value,
		EURAvailable:               eurQuote.Value > 0,
		CurrentValueTRY:            totalTRY,
		CurrentValueUSD:            totalUSD,
		EstimatedValueTRY:          estTotalTRY,
		EstimatedValueUSD:          estTotalUSD,
		USDTRYRate:                 fxQuote.Value,
		FXIsStale:                  fxQuote.IsStale || (eurUsed && eurQuote.IsStale),
		FXIsFailed:                 fxQuote.IsFailed || (eurUsed && eurQuote.IsFailed),
		FXFetchedAt:                fxFetchedAt,
		StaleCount:                 staleCount,
		FailedCount:                failedCount,
		CoverageCount:              coverageCount,
		TotalHoldings:              len(holdings),
		LastUpdated:                time.Now().UTC(),
		AllocationByType:           allocType,
		AllocationByBasket:         allocBasket,
		AllocationByLoc:            allocLoc,
		AllocationByCurr:           allocCurr,
		ProviderHealth:             providerHealth,
	}, nil
}

func (service *HoldingService) GetUniqueBaskets(ctx context.Context) ([]string, error) {
	var baskets []string

	err := service.db.SelectContext(
		ctx,
		&baskets,
		"SELECT DISTINCT basket FROM holdings WHERE basket != '' ORDER BY basket",
	)

	return baskets, wrapOperationError("GetUniqueBaskets", err)
}

func (service *HoldingService) GetUniqueLocations(ctx context.Context) ([]string, error) {
	var locations []string

	err := service.db.SelectContext(
		ctx,
		&locations,
		"SELECT DISTINCT location FROM holdings WHERE location != '' ORDER BY location",
	)

	return locations, wrapOperationError("GetUniqueLocations", err)
}

var errNonFiniteSnapshotTotals = errors.New("non-finite snapshot totals")

type SnapshotService struct {
	db         *sqlx.DB
	priceSvc   *price.Service
	holdingSvc *HoldingService
}

func NewSnapshotService(
	database *sqlx.DB,
	priceSvc *price.Service,
	holdingSvc *HoldingService,
) *SnapshotService {
	return &SnapshotService{db: database, priceSvc: priceSvc, holdingSvc: holdingSvc}
}

//nolint:gocyclo // Snapshot completeness and quote-quality metadata have independent validation paths.
func (service *SnapshotService) CreateSnapshot(ctx context.Context) error {
	// Capture the epoch before reading holdings. No transaction is held while
	// providers perform network I/O; persistence checks this epoch atomically.
	var generation int64

	err := service.db.GetContext(ctx, &generation,
		"SELECT generation FROM snapshot_state WHERE id = 1")
	if err != nil {
		return wrapOperationError("CreateSnapshot", err)
	}

	// A later lookup (including optional FX) must not adopt the replacement
	// portfolio's generation and refill its cache with work from this snapshot.
	if _, bound := db.PortfolioGeneration(ctx); !bound {
		ctx = db.WithPortfolioGeneration(ctx, generation)
	}

	if _, owner := db.SnapshotClaim(ctx); owner != "" {
		// The hourly interval exceeds the quote TTL. Give expired quotes one
		// shared wait window, leaving time to value the rest of the portfolio.
		ctx = price.WithSnapshotRefreshDeadline(ctx, time.Now().Add(valuationBudget/2))
	}

	// History records current positions, so target estimates must not introduce
	// FX requirements, quality flags, or normalization failures.
	holdings, fxQuote, eurQuote, err := service.holdingSvc.getValuations(
		ctx,
		valuationBudget,
		"",
		currentValuesOnly,
	)
	if err != nil {
		return err
	}

	unvalued := 0

	for index := range holdings {
		if !holdings[index].ValuationAvailable && holdings[index].Quantity != 0 {
			unvalued++
		}
	}

	if unvalued > 0 {
		return &IncompleteValuationError{UnvaluedCount: unvalued, TotalHoldings: len(holdings)}
	}

	var totalTRY, totalUSD, totalEUR float64

	staleCount, failedCount := 0, 0

	snapshotHoldings := make([]map[string]any, 0, len(holdings))
	for index := range holdings {
		holding := holdings[index]
		valTRY := holding.NormTotalTRY
		valUSD := holding.NormTotalUSD
		totalTRY += valTRY
		totalUSD += valUSD
		totalEUR += holding.NormTotalEUR

		// Quote quality only affects aggregate history when the position contributes value.
		if holding.Quantity != 0 && holding.IsStale {
			staleCount++
		}

		if holding.Quantity != 0 && holding.IsFailed {
			failedCount++
		}

		snapshotHolding := map[string]any{
			"id":                  holding.ID,
			"name":                holding.Name,
			"quantity":            holding.Quantity,
			"value_try":           valTRY,
			"value_usd":           valUSD,
			"is_stale":            holding.IsStale,
			"is_failed":           holding.IsFailed,
			"valuation_available": true,
		}
		if eurQuote.Value > 0 && !eurQuote.IsStale && !eurQuote.IsFailed {
			snapshotHolding["value_eur"] = holding.NormTotalEUR
		}
		// Keep a known zero total without inventing an unavailable unit quote.
		if holding.ValuationAvailable {
			snapshotHolding["price"] = holding.CurrentPrice
			snapshotHolding["currency"] = holding.CurrentCurrency
		}

		snapshotHoldings = append(snapshotHoldings, snapshotHolding)
	}

	if math.IsNaN(totalTRY) || math.IsInf(totalTRY, 0) ||
		math.IsNaN(totalUSD) || math.IsInf(totalUSD, 0) ||
		math.IsNaN(totalEUR) || math.IsInf(totalEUR, 0) {
		return errNonFiniteSnapshotTotals
	}

	holdingsJSON, err := json.Marshal(snapshotHoldings)
	if err != nil {
		return wrapOperationError("CreateSnapshot", err)
	}

	var snapshotEUR, snapshotEURRate *float64
	if eurQuote.Value > 0 && !eurQuote.IsStale && !eurQuote.IsFailed {
		snapshotEUR, snapshotEURRate = &totalEUR, &eurQuote.Value
	}

	return service.persistSnapshot(ctx, generation, &models.Snapshot{
		TotalValueEUR: snapshotEUR, EURTRYRate: snapshotEURRate,
		TotalValueTRY: totalTRY, TotalValueUSD: totalUSD, USDTRYRate: fxQuote.Value,
		StaleCount: staleCount, FailedCount: failedCount, HoldingsJSON: string(holdingsJSON),
	})
}

const snapshotColumns = `id, timestamp, created_at, holdings_json, total_value_try, total_value_usd,
 usd_try_rate, total_value_eur, eur_try_rate, stale_count, failed_count`

// Compare fixed-width UTC timestamps. SQLite's date functions only retain
// milliseconds, so convert the whole seconds and pad the original fraction
// separately. The driver also accepts unpadded hours, comma fractions and
// legacy Go timestamps with a numeric offset followed by a zone label.
const snapshotTimeCTE = `WITH snapshot_times AS (
 SELECT ` + snapshotColumns + `,
 CASE WHEN substr(timestamp, 13, 1) = ':' THEN substr(timestamp, 1, 11) || '0' || substr(timestamp, 12)
      ELSE timestamp END AS stamp FROM snapshots
), snapshot_parts AS (
 SELECT ` + snapshotColumns + `, stamp, instr(substr(stamp, 12), ' ') + 11 AS zone_at,
 CASE WHEN substr(stamp, 20, 1) IN ('.', ',') THEN substr(stamp, 21, 9) ELSE '' END AS fraction
 FROM snapshot_times
), ordered_snapshots AS (
 SELECT ` + snapshotColumns + `,
 datetime(substr(stamp, 1, 19) || CASE
   WHEN zone_at > 11 THEN substr(stamp, zone_at + 1, 3) || ':' || substr(stamp, zone_at + 4, 2)
   WHEN length(stamp) > 19 AND substr(stamp, -6, 1) IN ('+', '-') THEN substr(stamp, -6)
   ELSE '' END) || '.' ||
 substr(substr(fraction, 1, length(fraction) - length(ltrim(fraction, '0123456789'))) ||
        '000000000', 1, 9) AS instant FROM snapshot_parts
) `

func snapshotCutoff(days int) string {
	return time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02 15:04:05.000000000")
}

func (service *SnapshotService) GetSnapshots(
	ctx context.Context,
	limit, offset, days int,
) ([]models.Snapshot, error) {
	var snapshots []models.Snapshot

	err := service.db.SelectContext(
		ctx,
		&snapshots,
		snapshotTimeCTE+`SELECT `+snapshotColumns+`
FROM ordered_snapshots WHERE (? = 0 OR instant >= ?)
         ORDER BY instant DESC, id DESC LIMIT ? OFFSET ?`,
		days,
		snapshotCutoff(days),
		limit,
		offset,
	)

	return snapshots, wrapOperationError("GetSnapshots", err)
}

func (service *SnapshotService) GetSnapshotsForChart(
	ctx context.Context,
	days int,
) ([]ChartPoint, error) {
	var snapshots []models.Snapshot

	err := service.db.SelectContext(
		ctx,
		&snapshots,
		snapshotTimeCTE+`SELECT timestamp, total_value_try, total_value_usd,
usd_try_rate, total_value_eur, eur_try_rate, stale_count, failed_count
FROM ordered_snapshots WHERE instant >= ? ORDER BY instant, id`,
		snapshotCutoff(days),
	)
	if err != nil {
		return nil, wrapOperationError("GetSnapshotsForChart", err)
	}

	points := make([]ChartPoint, 0, len(snapshots))
	for index := range snapshots {
		snap := &snapshots[index]
		points = append(points, ChartPoint{
			Timestamp:   snap.Timestamp,
			ValueTRY:    snap.TotalValueTRY,
			ValueUSD:    snap.TotalValueUSD,
			ValueEUR:    snap.TotalValueEUR,
			EURTRYRate:  snap.EURTRYRate,
			USDTRYRate:  snap.USDTRYRate,
			StaleCount:  snap.StaleCount,
			FailedCount: snap.FailedCount,
		})
	}

	return points, nil
}

func (service *SnapshotService) GetHoldingHistory(
	ctx context.Context,
	holdingID, days int,
) ([]HoldingHistoryPoint, error) {
	rows, err := service.db.QueryxContext(ctx,
		snapshotTimeCTE+`SELECT timestamp, holdings_json FROM ordered_snapshots
WHERE instant >= ? ORDER BY instant, id`, snapshotCutoff(days))
	if err != nil {
		return nil, wrapOperationError("GetHoldingHistory", err)
	}
	defer func() { _ = rows.Close() }()

	points := make([]HoldingHistoryPoint, 0)

	for rows.Next() {
		var (
			timestamp    time.Time
			holdingsJSON string
		)

		err = rows.Scan(&timestamp, &holdingsJSON)
		if err != nil {
			return nil, wrapOperationError("GetHoldingHistory", err)
		}

		point, found, decodeErr := findHoldingHistoryPoint(ctx, timestamp, holdingsJSON, holdingID)
		if decodeErr != nil {
			return nil, wrapOperationError("GetHoldingHistory", decodeErr)
		}

		if found {
			points = append(points, point)
		}
	}

	err = rows.Err()
	if err != nil {
		return nil, wrapOperationError("GetHoldingHistory", err)
	}

	return points, nil
}

type ChartPoint struct {
	ValueEUR    *float64  `json:"value_eur"`
	EURTRYRate  *float64  `json:"eur_try_rate"`
	Timestamp   time.Time `json:"timestamp"`
	ValueTRY    float64   `json:"value_try"`
	ValueUSD    float64   `json:"value_usd"`
	USDTRYRate  float64   `json:"usd_try_rate"`
	StaleCount  int       `json:"stale_count"`
	FailedCount int       `json:"failed_count"`
}

type HoldingHistoryPoint struct {
	ValueEUR           *float64  `json:"value_eur"`
	Timestamp          time.Time `json:"timestamp"`
	ValuationAvailable bool      `json:"valuation_available"`
	IsStale            bool      `json:"is_stale"`
	IsFailed           bool      `json:"is_failed"`
	ValueTRY           float64   `json:"value_try"`
	ValueUSD           float64   `json:"value_usd"`
}

func (service *SnapshotService) persistSnapshot(
	ctx context.Context,
	generation int64,
	snapshot *models.Snapshot,
) error {
	tx, err := service.db.BeginTxx(ctx, nil)
	if err != nil {
		return wrapOperationError("CreateSnapshot", err)
	}
	defer func() {
		//nolint:errcheck // Rollback after commit is harmless.
		_ = tx.Rollback()
	}()

	slot, owner := db.SnapshotClaim(ctx)

	result, err := tx.ExecContext(ctx, `
                INSERT INTO snapshots (timestamp, total_value_try, total_value_usd,
usd_try_rate, total_value_eur, eur_try_rate, stale_count, failed_count, holdings_json)
		SELECT CURRENT_TIMESTAMP, ?, ?, ?, ?, ?, ?, ?, ?
		FROM snapshot_state WHERE id = 1 AND generation = ?
		AND (? = '' OR EXISTS (SELECT 1 FROM snapshot_runs
			WHERE slot = ? AND owner = ? AND completed = 0))
	`,
		snapshot.TotalValueTRY,
		snapshot.TotalValueUSD,
		snapshot.USDTRYRate,
		snapshot.TotalValueEUR,
		snapshot.EURTRYRate,
		snapshot.StaleCount,
		snapshot.FailedCount,
		snapshot.HoldingsJSON,
		generation, owner, slot, owner,
	)
	if err != nil {
		return wrapOperationError("CreateSnapshot", err)
	}

	count, err := result.RowsAffected()
	if err != nil {
		return wrapOperationError("CreateSnapshot", err)
	}

	if count != 1 {
		return db.ErrSnapshotSuperseded
	}

	if owner != "" {
		_, err = tx.ExecContext(ctx,
			"UPDATE snapshot_runs SET completed = 1 WHERE slot = ? AND owner = ?", slot, owner)
		if err != nil {
			return wrapOperationError("CreateSnapshot", err)
		}
	}

	return wrapOperationError("CreateSnapshot", tx.Commit())
}

type SettingsService struct {
	db *sqlx.DB
}

func NewSettingsService(database *sqlx.DB) *SettingsService {
	return &SettingsService{db: database}
}

func (service *SettingsService) GetAll(ctx context.Context) (models.Settings, error) {
	var settings models.Settings

	currency, err := db.GetSettingContext(ctx, service.db, "display_currency")
	if err != nil {
		return settings, wrapOperationError("GetAll", err)
	}

	settings.DisplayCurrency = currency
	if settings.DisplayCurrency == "" {
		settings.DisplayCurrency = "TRY"
	}

	mode, err := db.GetSettingContext(ctx, service.db, "dark_mode")
	if err != nil {
		return settings, wrapOperationError("GetAll", err)
	}

	settings.DarkMode = mode
	if settings.DarkMode == "" {
		settings.DarkMode = "system"
	}

	refreshStr, err := db.GetSettingContext(ctx, service.db, "refresh_interval")
	if err != nil {
		return settings, wrapOperationError("GetAll", err)
	}

	settings.RefreshInterval = 60

	interval, parseErr := strconv.Atoi(refreshStr)
	if parseErr == nil && interval >= 10 && interval <= 3600 {
		settings.RefreshInterval = interval
	}

	return settings, nil
}

func (service *SettingsService) SetDisplayCurrency(ctx context.Context, currency string) error {
	return wrapOperationError(
		"SetDisplayCurrency",
		db.SetSettingContext(ctx, service.db, "display_currency", currency),
	)
}

func (service *SettingsService) SetDarkMode(ctx context.Context, mode string) error {
	return wrapOperationError(
		"SetDarkMode",
		db.SetSettingContext(ctx, service.db, "dark_mode", mode),
	)
}

func (service *SettingsService) SetRefreshInterval(ctx context.Context, interval int) error {
	return wrapOperationError(
		"SetRefreshInterval",
		db.SetSettingContext(ctx, service.db, "refresh_interval", strconv.Itoa(interval)),
	)
}

var errManualPriceMustBeFiniteAndNonnegative = errors.New(
	"manual price must be finite and nonnegative",
)

func (service *HoldingService) normalizeCurrentHolding(
	holding *models.HoldingWithPrice,
	rate float64,
	eurRates ...float64,
) error {
	var eurRate float64
	if len(eurRates) > 0 {
		eurRate = eurRates[0]
	}

	holding.NormPriceTRY, holding.NormPriceUSD, holding.NormPriceEUR = 0, 0, 0
	holding.NormTotalTRY, holding.NormTotalUSD, holding.NormTotalEUR = 0, 0, 0

	holding.EURValuationAvailable = holding.ValuationAvailable && eurRate > 0
	if holding.ValuationAvailable {
		holding.NormPriceTRY, holding.NormPriceUSD, holding.NormPriceEUR = service.normalizePrice(
			holding.CurrentPrice,
			holding.CurrentCurrency,
			rate,
			eurRate,
		)
		holding.NormTotalTRY = holding.Quantity * holding.NormPriceTRY
		holding.NormTotalUSD = holding.Quantity * holding.NormPriceUSD
		holding.NormTotalEUR = holding.Quantity * holding.NormPriceEUR
	}

	if !areFiniteValues(
		holding.NormPriceTRY, holding.NormPriceUSD, holding.NormPriceEUR,
		holding.NormTotalTRY, holding.NormTotalUSD, holding.NormTotalEUR,
	) {
		return errNonFiniteHoldingValue
	}

	return nil
}

func (service *HoldingService) normalizeHolding(
	holding *models.HoldingWithPrice,
	rate float64,
	eurRates ...float64,
) error {
	err := service.normalizeCurrentHolding(holding, rate, eurRates...)
	if err != nil {
		return err
	}

	var eurRate float64
	if len(eurRates) > 0 {
		eurRate = eurRates[0]
	}

	// Zero and NULL estimates are both unset in the existing storage/input contract.
	// Reuse normalized current totals so fallbacks retain the actual quote currency.
	holding.NormEstTotalTRY = holding.NormTotalTRY
	holding.NormEstTotalUSD = holding.NormTotalUSD
	holding.NormEstTotalEUR = holding.NormTotalEUR

	holding.EstimatedValuationAvailable = holding.ValuationAvailable || holding.Quantity == 0
	if holding.EstPrice > 0 {
		holding.EstimatedValuationAvailable = holding.Quantity == 0 ||
			holding.BaseCurrency != restoreCurrencyEUR || eurRate > 0
		estTRY, estUSD, estEUR := service.normalizePrice(
			holding.EstPrice,
			holding.BaseCurrency,
			rate,
			eurRate,
		)
		holding.NormEstTotalTRY = holding.Quantity * estTRY
		holding.NormEstTotalUSD = holding.Quantity * estUSD
		holding.NormEstTotalEUR = holding.Quantity * estEUR
	}

	if !areFiniteValues(holding.NormEstTotalTRY, holding.NormEstTotalUSD, holding.NormEstTotalEUR) {
		return errNonFiniteHoldingValue
	}

	return nil
}

func (service *HoldingService) normalizePrice(
	quote float64,
	currency string,
	usdTryRate, eurTryRate float64,
) (float64, float64, float64) {
	var try, usd, eur float64

	switch currency {
	case "TRY":
		try = quote
		if usdTryRate > 0 {
			usd = quote / usdTryRate
		}
	case restoreCurrencyEUR:
		if eurTryRate > 0 {
			eur = quote

			try = quote * eurTryRate
			if usdTryRate > 0 {
				usd = try / usdTryRate
			}
		}
	case "USD":
		usd = quote
		if usdTryRate > 0 {
			try = quote * usdTryRate
		}
	}

	if eurTryRate > 0 && currency != restoreCurrencyEUR {
		eur = try / eurTryRate
	}

	return try, usd, eur
}
