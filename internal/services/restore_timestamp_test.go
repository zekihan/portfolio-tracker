package services

import (
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestRestoreCommaFractionTimestampsRemainVisible(t *testing.T) {
	t.Parallel()

	for name, timestamp := range map[string]string{
		"ISO":       "2099-01-02T12:34:56,123456789+03:00",
		"legacy Go": "2099-01-02 12:34:56,123456789 +0300 TRT",
		"morning":   "2099-01-02 9:34:56,123456789",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			source := openTestDB(t, "source.db")
			target := openTestDB(t, "target.db")
			seedRestoreValidationData(t, source, "Imported")

			_, err := source.db.ExecContext(
				t.Context(),
				"UPDATE snapshots SET timestamp = ?",
				timestamp,
			)
			if err != nil {
				t.Fatal(err)
			}

			path := filepath.Join(t.TempDir(), "backup.db")

			err = source.Backup(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}

			err = target.restoreForTest(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}

			// Restore accepts these Go-readable fractional seconds. Keep the original
			// text and nanoseconds while making the row visible in every history query.
			var stored string

			err = target.db.GetContext(
				t.Context(),
				&stored,
				"SELECT CAST(timestamp AS TEXT) FROM snapshots",
			)
			if err != nil || stored != timestamp {
				t.Fatalf("stored timestamp = %q, %v; want %q", stored, err, timestamp)
			}

			assertRestoredTimestampHistory(t, target)
		})
	}
}

func TestHistoryCutoffAtUTCMidnight(t *testing.T) {
	t.Parallel()
	source := openTestDB(t, "history.db")

	_, err := source.db.ExecContext(t.Context(), `INSERT INTO snapshots
 (timestamp, total_value_try, total_value_usd, usd_try_rate, holdings_json) VALUES
 ('2099-01-02T1:59:59.999999999+02:00', 2, 1, 2, '[]'),
 ('2099-01-01 19:00:00 -0500 EST', 2, 1, 2, '[]'),
 ('2099-01-02', 2, 1, 2, '[]'),
 ('2099-01-02 03:00:00,1+03:00', 2, 1, 2, '[]'),
 ('2099-01-02T00:00:00.000000001Z', 2, 1, 2, '[]')`)
	if err != nil {
		t.Fatal(err)
	}

	var ids []int

	err = source.db.SelectContext(t.Context(), &ids,
		snapshotTimeCTE+"SELECT id FROM ordered_snapshots WHERE instant >= ? ORDER BY instant, id",
		"2099-01-02 00:00:00.000000000")
	if err != nil || !slices.Equal(ids, []int{2, 3, 5, 4}) {
		t.Fatalf("history IDs at midnight = %v, %v", ids, err)
	}
}

func TestRestorePreservesSubmillisecondHistoryOrder(t *testing.T) {
	t.Parallel()
	source := openTestDB(t, "source.db")
	target := openTestDB(t, "target.db")
	seedRestoreValidationData(t, source, "Imported")

	_, err := source.db.ExecContext(t.Context(), `UPDATE snapshots SET timestamp =
'2099-01-02T01:00:00.123456789+01:00';
INSERT INTO snapshots (timestamp, total_value_try, total_value_usd, usd_try_rate, holdings_json)
SELECT '2099-01-01 19:00:00,123456788 -0500 EST', total_value_try, total_value_usd, usd_try_rate,
holdings_json FROM snapshots WHERE id = 1`)
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "backup.db")

	err = source.Backup(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}

	err = target.restoreForTest(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}

	service := NewSnapshotService(target.db, nil, nil)

	for offset, wantID := range []int{1, 2} {
		rows, pageErr := service.GetSnapshots(t.Context(), 1, offset, 1)
		if pageErr != nil || len(rows) != 1 || rows[0].ID != wantID {
			t.Errorf("offset %d: want snapshot %d, got %+v, %v", offset, wantID, rows, pageErr)
		}
	}

	chart, err := service.GetSnapshotsForChart(t.Context(), 1)
	if err != nil || len(chart) != 2 || !chart[0].Timestamp.Before(chart[1].Timestamp) {
		t.Errorf("chart out of order: %+v, %v", chart, err)
	}

	history, err := service.GetHoldingHistory(t.Context(), 1, 1)
	if err != nil || len(history) != 2 || !history[0].Timestamp.Before(history[1].Timestamp) {
		t.Errorf("holding history out of order: %+v, %v", history, err)
	}
}

func assertRestoredTimestampHistory(t *testing.T, target *SettingsService) {
	t.Helper()

	service := NewSnapshotService(target.db, nil, nil)
	want := time.Date(2099, time.January, 2, 9, 34, 56, 123456789, time.UTC)

	for _, days := range []int{0, 1} {
		snapshots, queryErr := service.GetSnapshots(t.Context(), 10, 0, days)
		if queryErr != nil || len(snapshots) != 1 {
			t.Errorf(
				"GetSnapshots(days=%d) = %d rows, %v; want 1",
				days,
				len(snapshots),
				queryErr,
			)
		} else if !snapshots[0].Timestamp.Equal(want) {
			t.Errorf("timestamp = %v; want %v", snapshots[0].Timestamp, want)
		}
	}

	chart, err := service.GetSnapshotsForChart(t.Context(), 1)
	if err != nil || len(chart) != 1 {
		t.Errorf("chart = %d points, %v; want 1", len(chart), err)
	}

	history, err := service.GetHoldingHistory(t.Context(), 1, 1)
	if err != nil || len(history) != 1 {
		t.Errorf("holding history = %d points, %v; want 1", len(history), err)
	}
}
