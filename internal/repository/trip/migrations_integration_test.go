//go:build integration

package trip_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrationRoundTripIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	pool := positionDatabase(t, ctx)
	applyTestMigrations(t, ctx, pool, commandsMigration)
	names := []string{"00001_create_trips.sql", "00002_create_trip_status_history.sql", positionsMigration, staleIndexMigration, commandsMigration}
	up := make([]string, 0, len(names))
	down := make([]string, 0, len(names))
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		before, after, ok := strings.Cut(string(data), "-- +goose Down")
		if !ok {
			t.Fatalf("в миграции %s отсутствует раздел Down", name)
		}
		up = append(up, before)
		down = append(down, after)
	}
	for i := len(down) - 1; i >= 0; i-- {
		if _, err := pool.Exec(ctx, down[i]); err != nil {
			t.Fatalf("откат миграции %s: %v", names[i], err)
		}
	}
	var remaining int
	const countTables = "SELECT count(*) FROM pg_tables WHERE schemaname=current_schema() AND tablename IN ('trips','trip_status_history','trip_positions','processed_commands')"
	if err := pool.QueryRow(ctx, countTables).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("таблиц после отката: %d", remaining)
	}
	for i, sql := range up {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("применение миграции %s: %v", names[i], err)
		}
	}
	if err := pool.QueryRow(ctx, countTables).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 4 {
		t.Fatalf("таблиц после применения миграций: %d", remaining)
	}
	if _, err := newService(pool).Create(ctx, input()); err != nil {
		t.Fatalf("создание поездки после повторного применения миграций: %v", err)
	}
}
