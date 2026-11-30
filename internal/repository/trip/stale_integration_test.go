//go:build integration

package trip_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oant25/go_course/internal/domain/trip"
	"github.com/oant25/go_course/internal/model"
	triprepo "github.com/oant25/go_course/internal/repository/trip"
)

func TestFindStaleTripsIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	pool := positionDatabase(t, ctx)
	repo := triprepo.New(pool, testTimeout)

	now := time.Now().UTC()
	oldPosition := now.Add(-2 * time.Minute)
	withPosition := insertTripForScan(t, ctx, pool, trip.StatusActive, now.Add(-time.Hour), &oldPosition)
	withoutPosition := insertTripForScan(t, ctx, pool, trip.StatusActive, now.Add(-3*time.Minute), nil)
	insertTripForScan(t, ctx, pool, trip.StatusActive, now, nil)
	insertTripForScan(t, ctx, pool, trip.StatusActive, now.Add(-time.Hour), &now)
	insertTripForScan(t, ctx, pool, trip.StatusCompleted, now.Add(-time.Hour), nil)

	actual, err := repo.FindStale(ctx, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if want := []model.StaleTrip{withoutPosition, withPosition}; !slices.Equal(actual, want) {
		t.Fatalf("поездки для опроса: %+v, ожидается %+v", actual, want)
	}
}

func insertTripForScan(t *testing.T, ctx context.Context, pool *pgxpool.Pool, status trip.Status, startedAt time.Time, lastPositionAt *time.Time) model.StaleTrip {
	t.Helper()
	candidate := model.StaleTrip{TripID: uuid.New(), DriverID: uuid.New()}
	const insert = `INSERT INTO trips (id, user_id, driver_id, start_latitude, start_longitude,
		end_latitude, end_longitude, price, status, started_at, finished_at, last_position_at)
		VALUES ($1, gen_random_uuid(), $2, 0, 0, 0, 0, 0, $3, $4,
			CASE WHEN $3 = 'completed' THEN statement_timestamp() END, $5)`
	if _, err := pool.Exec(ctx, insert, candidate.TripID, candidate.DriverID, status, startedAt, lastPositionAt); err != nil {
		t.Fatal(err)
	}
	return candidate
}

type capturedQueryPool struct {
	*pgxpool.Pool
	query string
	args  []any
}

func (p *capturedQueryPool) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	p.query, p.args = query, args
	return p.Pool.Query(ctx, query, args...)
}

func TestStaleQueryPlanIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	pool := positionDatabase(t, ctx)
	const seed = `INSERT INTO trips (id, user_id, driver_id, start_latitude, start_longitude,
		end_latitude, end_longitude, price, status, started_at, finished_at, last_position_at)
		SELECT gen_random_uuid(), gen_random_uuid(), gen_random_uuid(), 0, 0, 0, 0, 0,
			CASE WHEN n <= 120 THEN 'active' ELSE 'completed' END,
			CASE WHEN n <= 12 OR n > 120 THEN statement_timestamp() - interval '20 minutes' ELSE statement_timestamp() END,
			CASE WHEN n > 120 THEN statement_timestamp() END,
			CASE WHEN n <= 6 THEN statement_timestamp() - interval '10 minutes' END
		FROM generate_series(1, 12000) AS n`
	if _, err := pool.Exec(ctx, seed); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ANALYZE trips`); err != nil {
		t.Fatal(err)
	}

	captured := &capturedQueryPool{Pool: pool}
	repo := triprepo.New(captured, testTimeout)
	stale, err := repo.FindStale(ctx, time.Minute)
	if err != nil || len(stale) != 12 {
		t.Fatalf("устаревших поездок: %d, ошибка: %v", len(stale), err)
	}
	rows, err := pool.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+captured.query, captured.args...)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	output := strings.Join(plan, "\n")
	t.Logf("План выборки для 12 000 поездок (120 активных, 12 устаревших):\n%s", output)
	if !strings.Contains(output, "Index Scan using trips_active_position_time_idx") {
		t.Fatalf("план не использует индекс опроса:\n%s", output)
	}
}
