package trip

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/oant25/go_course/internal/diagnostic"
	"github.com/oant25/go_course/internal/infra/postgres/transaction"
)

func (r *Repository) ReserveCommand(ctx context.Context, commandID, tripID uuid.UUID) (bool, error) {
	tx, ok := transaction.FromContext(ctx)
	if !ok {
		return false, errors.New("резервирование команды требует транзакцию")
	}
	ctx, cancel := context.WithTimeout(ctx, r.queryTimeout)
	defer cancel()
	const query = `
		INSERT INTO processed_commands (command_id, trip_id)
		VALUES ($1, $2) ON CONFLICT (command_id) DO NOTHING`
	result, err := tx.Exec(ctx, query, commandID, tripID)
	if err != nil {
		return false, fmt.Errorf("запись обработанной команды: %w", diagnostic.WithQuery(err, query))
	}
	return result.RowsAffected() == 1, nil
}
