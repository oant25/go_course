package trip

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/oant25/go_course/internal/diagnostic"
	"github.com/oant25/go_course/internal/model"
)

const lastActivitySQL = "COALESCE(last_position_at, started_at)"

func (r *Repository) FindStale(ctx context.Context, staleAfter time.Duration) ([]model.StaleTrip, error) {
	ctx, cancel := context.WithTimeout(ctx, r.queryTimeout)
	defer cancel()

	interval := pgtype.Interval{Microseconds: staleAfter.Microseconds(), Valid: true}
	query, args, err := psql.Select("id", "driver_id").From(tripsTable).
		Where("status = 'active'").
		Where(lastActivitySQL+" < statement_timestamp() - ?::interval", interval).
		OrderBy(lastActivitySQL, "id").ToSql()
	if err != nil {
		return nil, fmt.Errorf("построение выборки поездок для опроса: %w", err)
	}
	rows, err := r.executor(ctx).Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("выборка поездок для опроса: %w", diagnostic.WithQuery(err, query))
	}
	trips, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.StaleTrip, error) {
		var candidate model.StaleTrip
		err := row.Scan(&candidate.TripID, &candidate.DriverID)
		return candidate, err
	})
	if err != nil {
		return nil, fmt.Errorf("чтение поездок для опроса: %w", diagnostic.WithQuery(err, query))
	}
	return trips, nil
}
