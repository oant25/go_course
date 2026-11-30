//go:build integration

package trip_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oant25/go_course/internal/diagnostic"
	"github.com/oant25/go_course/internal/domain/trip"
	api "github.com/oant25/go_course/internal/generated"
	"github.com/oant25/go_course/internal/infra/postgres/transaction"
	"github.com/oant25/go_course/internal/model"
	triprepo "github.com/oant25/go_course/internal/repository/trip"
)

const (
	positionsMigration  = "00003_create_trip_positions.sql"
	staleIndexMigration = "00004_index_stale_trips.sql"
)

func positionDatabase(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()
	pool := database(t)
	applyTestMigrations(t, ctx, pool, staleIndexMigration)
	return pool
}

func TestPositionStorageIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	pool := positionDatabase(t, ctx)
	svc := newService(pool)
	created, err := svc.Create(ctx, input())
	if err != nil {
		t.Fatal(err)
	}
	id := created.Snapshot().ID
	repo := triprepo.New(pool, testTimeout)
	if empty, listErr := repo.ListPositions(ctx, id); listErr != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("маршрут новой поездки: %+v, ошибка: %v", empty, listErr)
	}
	if _, err := repo.ListPositions(ctx, uuid.New()); !errors.Is(err, trip.ErrTripNotFound) {
		t.Fatalf("маршрут отсутствующей поездки: %v", err)
	}

	fresh := time.Now().UTC().Truncate(time.Microsecond)
	old := fresh.Add(-time.Minute)
	tx := transaction.New(pool, testTimeout)
	first := savePosition(t, ctx, repo, tx, model.SavePositionInput{TripID: id, Latitude: 59.9, Longitude: 30.3, RecordedAt: fresh})
	second := savePosition(t, ctx, repo, tx, model.SavePositionInput{TripID: id, Latitude: 60, Longitude: 30, RecordedAt: old})
	third := savePosition(t, ctx, repo, tx, model.SavePositionInput{TripID: id, Latitude: 60.1, Longitude: 30.1, RecordedAt: old})
	assertLastPosition(t, ctx, pool, id, fresh)

	if _, err := svc.Finish(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Do(ctx, func(ctx context.Context) error {
		_, err := repo.SavePosition(ctx, model.SavePositionInput{TripID: id, RecordedAt: fresh})
		return err
	}); !errors.Is(err, trip.ErrTripCompleted) {
		t.Fatalf("сохранение координаты завершённой поездки: %v", err)
	}
	assertRoute(t, ctx, repo, id, []model.Position{second, third, first})
}

func assertRoute(t *testing.T, ctx context.Context, repo *triprepo.Repository, id uuid.UUID, want []model.Position) {
	t.Helper()
	route, err := repo.ListPositions(ctx, id)
	if err != nil || len(route) != len(want) {
		t.Fatalf("маршрут: %+v, ошибка: %v", route, err)
	}
	for i, point := range route {
		expected := want[i]
		if !point.RecordedAt.Equal(expected.RecordedAt) {
			t.Fatalf("время точки %d: %s, ожидается %s", i, point.RecordedAt, expected.RecordedAt)
		}
		point.RecordedAt = expected.RecordedAt
		if point != expected {
			t.Fatalf("точка %d: %+v, ожидается %+v", i, point, expected)
		}
	}
}

func savePosition(t *testing.T, ctx context.Context, repo *triprepo.Repository, tx *transaction.Manager, in model.SavePositionInput) model.Position {
	t.Helper()
	var position model.Position
	if err := tx.Do(ctx, func(ctx context.Context) error {
		var err error
		position, err = repo.SavePosition(ctx, in)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if position.ID <= 0 || position.TripID != in.TripID || position.Latitude != in.Latitude || position.Longitude != in.Longitude || !position.RecordedAt.Equal(in.RecordedAt) {
		t.Fatalf("неверная сохранённая координата: %+v", position)
	}
	return position
}

func assertLastPosition(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id uuid.UUID, want time.Time) {
	t.Helper()
	var last time.Time
	if err := pool.QueryRow(ctx, `SELECT last_position_at FROM trips WHERE id = $1`, id).Scan(&last); err != nil {
		t.Fatal(err)
	}
	if !last.Equal(want) {
		t.Fatalf("last_position_at = %s, ожидается %s", last, want)
	}
}

func TestPositionRollbackIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	pool := positionDatabase(t, ctx)
	svc := newService(pool)
	created, err := svc.Create(ctx, input())
	if err != nil {
		t.Fatal(err)
	}
	id := created.Snapshot().ID
	if _, err := pool.Exec(ctx, `ALTER TABLE trips ADD CONSTRAINT force_position_update_failure CHECK (last_position_at IS NULL)`); err != nil {
		t.Fatal(err)
	}

	repo := triprepo.New(pool, testTimeout)
	tx := transaction.New(pool, testTimeout)
	err = tx.Do(ctx, func(ctx context.Context) error {
		_, err := repo.SavePosition(ctx, model.SavePositionInput{TripID: id, RecordedAt: time.Now().UTC()})
		return err
	})
	var constraintErr *pgconn.PgError
	if !errors.As(err, &constraintErr) || constraintErr.ConstraintName != "force_position_update_failure" {
		t.Fatalf("ожидалась ошибка обновления времени координаты, получено %v", err)
	}
	var loggedQuery string
	for _, field := range diagnostic.Attributes(err) {
		if field.Key == "db_query" {
			loggedQuery = field.Value.String()
		}
	}
	if loggedQuery != "UPDATE trips SET last_position_at = GREATEST(last_position_at, $1) WHERE id = $2" {
		t.Fatalf("неверный шаблон запроса в диагностике: %q", loggedQuery)
	}
	assertRoute(t, ctx, repo, id, nil)
	var last *time.Time
	if err := pool.QueryRow(ctx, `SELECT last_position_at FROM trips WHERE id = $1`, id).Scan(&last); err != nil {
		t.Fatal(err)
	}
	if last != nil {
		t.Fatalf("время координаты установлено после отката: %s", last)
	}
}

func TestTripResponseIncludesLastPositionIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	pool := database(t)
	svc := newService(pool)
	router, err := newRouter(pool, svc)
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.Create(ctx, input())
	if err != nil {
		t.Fatal(err)
	}
	id := created.Snapshot().ID
	path := "/api/v1/trips/" + id.String()
	before := requestTrip(t, ctx, router, http.MethodGet, path)
	if !before.LastPositionAt.IsNull() {
		t.Fatalf("до первой координаты last_position_at должен быть null, получено %+v", before.LastPositionAt)
	}

	repo := triprepo.New(pool, testTimeout)
	tx := transaction.New(pool, testTimeout)
	fresh := time.Now().UTC().Truncate(time.Microsecond)
	savePosition(t, ctx, repo, tx, model.SavePositionInput{TripID: id, RecordedAt: fresh})
	savePosition(t, ctx, repo, tx, model.SavePositionInput{TripID: id, RecordedAt: fresh.Add(-time.Minute)})
	active := requestTrip(t, ctx, router, http.MethodGet, path)
	completed := requestTrip(t, ctx, router, http.MethodPost, path+"/finish")
	for _, result := range []api.Trip{active, completed} {
		last, err := result.LastPositionAt.Get()
		if err != nil || !last.Equal(fresh) {
			t.Fatalf("для статуса %s last_position_at = %v, ошибка %v, ожидается %v", result.Status, last, err, fresh)
		}
	}
}

func requestTrip(t *testing.T, ctx context.Context, router http.Handler, method, path string) api.Trip {
	t.Helper()
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequestWithContext(ctx, method, path, nil))
	if response.Code != http.StatusOK {
		t.Fatalf("%s %s: статус %d, тело %s", method, path, response.Code, response.Body)
	}
	var result api.Trip
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}
