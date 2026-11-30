package create

import (
	"context"
	"fmt"

	"github.com/oant25/go_course/internal/domain/trip"
	"github.com/oant25/go_course/internal/model"
)

type Usecase struct {
	repo    repository
	tx      txManager
	clock   clock
	pending pendingRequests
	events  recorder
}

func New(repo repository, tx txManager, clock clock, pending pendingRequests, events recorder) *Usecase {
	return &Usecase{repo: repo, tx: tx, clock: clock, pending: pending, events: events}
}

func (u *Usecase) Execute(ctx context.Context, in model.SavePositionInput) (model.Position, error) {
	point := trip.Point{Latitude: in.Latitude, Longitude: in.Longitude}
	if err := trip.ValidatePosition(point, in.RecordedAt, u.clock.Now()); err != nil {
		return model.Position{}, err
	}
	var saved model.Position
	if err := u.tx.Do(ctx, func(txCtx context.Context) error {
		var err error
		saved, err = u.repo.SavePosition(txCtx, in)
		return err
	}); err != nil {
		return model.Position{}, fmt.Errorf("сохранение координаты: %w", err)
	}
	u.pending.Cancel(in.TripID)
	u.events.PositionSaved(ctx)
	return saved, nil
}
