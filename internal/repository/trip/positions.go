package trip

import (
	"context"
	"errors"
	"fmt"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/oant25/go_course/internal/diagnostic"
	"github.com/oant25/go_course/internal/domain/trip"
	"github.com/oant25/go_course/internal/infra/postgres/transaction"
	"github.com/oant25/go_course/internal/model"
)

func (r *Repository) SavePosition(ctx context.Context, input model.SavePositionInput) (model.Position, error) {
	tx, ok := transaction.FromContext(ctx)
	if !ok {
		return model.Position{}, errors.New("сохранение координаты требует транзакцию")
	}
	ctx, cancel := context.WithTimeout(ctx, r.queryTimeout)
	defer cancel()

	if err := lockActiveTrip(ctx, tx, input.TripID); err != nil {
		return model.Position{}, err
	}

	position, err := insertPosition(ctx, tx, input)
	if err != nil {
		return model.Position{}, err
	}

	query, args, err := psql.Update(tripsTable).
		Set(lastPositionColumn, sq.Expr("GREATEST(last_position_at, ?)", position.RecordedAt)).
		Where(sq.Eq{"id": input.TripID}).ToSql()
	if err != nil {
		return model.Position{}, fmt.Errorf("построение запроса обновления времени координаты: %w", err)
	}
	if _, err := tx.Exec(ctx, query, args...); err != nil {
		return model.Position{}, fmt.Errorf("обновление времени последней координаты: %w", diagnostic.WithQuery(err, query))
	}
	return position, nil
}

func insertPosition(ctx context.Context, tx pgx.Tx, input model.SavePositionInput) (model.Position, error) {
	query, args, err := psql.Insert("trip_positions").
		Columns("trip_id", "latitude", "longitude", "recorded_at").
		Values(input.TripID, input.Latitude, input.Longitude, input.RecordedAt).
		Suffix("RETURNING id, recorded_at").ToSql()
	if err != nil {
		return model.Position{}, fmt.Errorf("построение запроса добавления координаты: %w", err)
	}
	position := model.Position{TripID: input.TripID, Latitude: input.Latitude, Longitude: input.Longitude}
	if err := tx.QueryRow(ctx, query, args...).Scan(&position.ID, &position.RecordedAt); err != nil {
		return model.Position{}, fmt.Errorf("добавление координаты: %w", diagnostic.WithQuery(err, query))
	}
	return position, nil
}

func lockActiveTrip(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	query, args, err := psql.Select(statusColumn).From(tripsTable).Where(sq.Eq{"id": id}).Suffix("FOR UPDATE").ToSql()
	if err != nil {
		return fmt.Errorf("построение запроса статуса поездки: %w", err)
	}
	var status trip.Status
	err = tx.QueryRow(ctx, query, args...).Scan(&status)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return trip.ErrTripNotFound
	case err != nil:
		return fmt.Errorf("чтение статуса поездки: %w", diagnostic.WithQuery(err, query))
	case status == trip.StatusCompleted:
		return trip.ErrTripCompleted
	case status != trip.StatusActive:
		return trip.ErrInvalidState
	default:
		return nil
	}
}

func (r *Repository) ListPositions(ctx context.Context, id uuid.UUID) ([]model.Position, error) {
	ctx, cancel := context.WithTimeout(ctx, r.queryTimeout)
	defer cancel()

	query, args, err := psql.Select("p.id", "p.latitude", "p.longitude", "p.recorded_at").
		From(tripsTable+" t").LeftJoin("trip_positions p ON p.trip_id = t.id").
		Where(sq.Eq{"t.id": id}).OrderBy("p.recorded_at", "p.id").ToSql()
	if err != nil {
		return nil, fmt.Errorf("построение запроса маршрута: %w", err)
	}
	rows, err := r.executor(ctx).Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("чтение маршрута: %w", diagnostic.WithQuery(err, query))
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("чтение координат маршрута: %w", diagnostic.WithQuery(err, query))
		}
		return nil, trip.ErrTripNotFound
	}

	positions := []model.Position{}
	for {
		position, exists, err := scanPosition(rows, id)
		if err != nil {
			return nil, fmt.Errorf("чтение координат маршрута: %w", diagnostic.WithQuery(err, query))
		}
		if exists {
			positions = append(positions, position)
		}
		if !rows.Next() {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("чтение координат маршрута: %w", diagnostic.WithQuery(err, query))
	}
	return positions, nil
}

func scanPosition(row pgx.Row, tripID uuid.UUID) (model.Position, bool, error) {
	var id *int64
	var latitude, longitude *float64
	var recordedAt *time.Time
	if err := row.Scan(&id, &latitude, &longitude, &recordedAt); err != nil {
		return model.Position{}, false, err
	}
	if id == nil {
		return model.Position{}, false, nil
	}
	return model.Position{
		ID: *id, TripID: tripID, Latitude: *latitude, Longitude: *longitude, RecordedAt: *recordedAt,
	}, true, nil
}
