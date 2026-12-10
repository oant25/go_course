//go:build integration

package trip_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oant25/go_course/internal/domain/trip"
	"github.com/oant25/go_course/internal/model"
)

const commandsMigration = "00005_create_processed_commands.sql"

func TestConcurrentCommandDeliveryIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	pool := database(t)
	applyTestMigrations(t, ctx, pool, commandsMigration)
	svc := newService(pool)
	cmd, in := uuid.New(), input()

	type outcome struct {
		duplicate bool
		err       error
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	var workers sync.WaitGroup
	for range 2 {
		workers.Go(func() {
			<-start
			duplicate, err := svc.create.ExecuteCommand(ctx, cmd, in)
			results <- outcome{duplicate, err}
		})
	}
	close(start)
	workers.Wait()
	close(results)

	duplicate := 0
	for result := range results {
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.duplicate {
			duplicate++
		}
	}
	if duplicate != 1 {
		t.Fatalf("ожидается один дубликат, получено %d", duplicate)
	}
	tripID := assertSingleCommandTrip(t, ctx, pool, cmd, in)
	if _, err := svc.Finish(ctx, tripID); err != nil {
		t.Fatal(err)
	}
	if dupe, err := svc.create.ExecuteCommand(ctx, cmd, in); !dupe || err != nil {
		t.Fatalf("повтор после завершения поездки: дубликат %v, ошибка %v", dupe, err)
	}
	if actualID := assertSingleCommandTrip(t, ctx, pool, cmd, in); actualID != tripID {
		t.Fatalf("повтор изменил связь команды с поездкой на %s", actualID)
	}
}

func assertSingleCommandTrip(t *testing.T, ctx context.Context, pool *pgxpool.Pool, cmd uuid.UUID, in model.CreateTripInput) uuid.UUID {
	t.Helper()
	const query = `
		SELECT t.id, (SELECT count(*) FROM trips WHERE driver_id = $2),
		       (SELECT count(*) FROM trip_status_history WHERE trip_id = t.id AND to_status = 'active')
		FROM processed_commands c JOIN trips t ON t.id = c.trip_id
		WHERE c.command_id = $1 AND t.driver_id = $2 AND t.price = $3`
	var id uuid.UUID
	var trips, created int
	if err := pool.QueryRow(ctx, query, cmd, in.DriverID, in.Price).Scan(&id, &trips, &created); err != nil {
		t.Fatal(err)
	}
	if id == uuid.Nil || trips != 1 || created != 1 {
		t.Fatalf("поездка %s, число поездок %d, записей о создании %d", id, trips, created)
	}
	return id
}

func TestCommandFailureRollsBackReservationIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	pool := database(t)
	applyTestMigrations(t, ctx, pool, commandsMigration)
	svc := newService(pool)
	cmd, in := uuid.New(), input()
	active, err := svc.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}

	if duplicate, err := svc.create.ExecuteCommand(ctx, cmd, in); duplicate || !errors.Is(err, trip.ErrDriverBusy) {
		t.Fatalf("занятый водитель: дубликат %v, ошибка %v", duplicate, err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM processed_commands WHERE command_id = $1)", cmd).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("маркер команды сохранился после отката")
	}

	if _, err := svc.Finish(ctx, active.Snapshot().ID); err != nil {
		t.Fatal(err)
	}
	if duplicate, err := svc.create.ExecuteCommand(ctx, cmd, in); duplicate || err != nil {
		t.Fatalf("повтор после отката: дубликат %v, ошибка %v", duplicate, err)
	}
	var tripID uuid.UUID
	if err := pool.QueryRow(ctx, "SELECT trip_id FROM processed_commands WHERE command_id = $1", cmd).Scan(&tripID); err != nil {
		t.Fatal(err)
	}
	if tripID == active.Snapshot().ID {
		t.Fatal("команда сослалась на исходную поездку водителя")
	}
}
