package list

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/oant25/go_course/internal/model"
)

type Usecase struct {
	repo repository
}

func New(repo repository) *Usecase {
	return &Usecase{repo: repo}
}

func (u *Usecase) Execute(ctx context.Context, id uuid.UUID) ([]model.Position, error) {
	positions, err := u.repo.ListPositions(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("получение маршрута: %w", err)
	}
	return positions, nil
}
