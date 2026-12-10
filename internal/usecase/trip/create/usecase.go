package create

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/oant25/go_course/internal/domain/trip"
	"github.com/oant25/go_course/internal/model"
)

type Usecase struct {
	events recorder
	repo   tripRepository
	tx     txManager
	clock  clock
	ids    idGenerator
	inbox  commandInbox
}

func New(repo tripRepository, tx txManager, clock clock, ids idGenerator, events recorder) *Usecase {
	return &Usecase{repo: repo, tx: tx, clock: clock, ids: ids, events: events}
}

func NewWithInbox(repo commandRepository, tx txManager, clock clock, ids idGenerator, events recorder) *Usecase {
	u := New(repo, tx, clock, ids, events)
	u.inbox = repo
	return u
}

func (u *Usecase) Execute(ctx context.Context, in model.CreateTripInput) (trip.Trip, error) {
	created, _, err := u.execute(ctx, in, uuid.Nil)
	return created, err
}

func (u *Usecase) ExecuteCommand(ctx context.Context, commandID uuid.UUID, in model.CreateTripInput) (bool, error) {
	if commandID == uuid.Nil {
		return false, &trip.ValidationError{Field: "command_id", Reason: "ожидается непустой UUID"}
	}
	if u.inbox == nil {
		return false, errors.New("хранилище обработанных команд не настроено")
	}
	_, duplicate, err := u.execute(ctx, in, commandID)
	return duplicate, err
}

func (u *Usecase) execute(ctx context.Context, in model.CreateTripInput, commandID uuid.UUID) (trip.Trip, bool, error) {
	details := trip.Details{UserID: in.UserID, DriverID: in.DriverID, Start: in.Start, End: in.End, Price: in.Price}
	if err := details.Validate(); err != nil {
		return trip.Trip{}, false, fmt.Errorf("validate create input: %w", err)
	}
	now := u.clock.Now().UTC()
	value, err := trip.New(u.ids.New(), details, now)
	if err != nil {
		return trip.Trip{}, false, fmt.Errorf("construct trip: %w", err)
	}
	var created trip.Trip
	var duplicate bool
	if err := u.tx.Do(ctx, func(txCtx context.Context) error {
		if commandID != uuid.Nil {
			inserted, err := u.inbox.ReserveCommand(txCtx, commandID, value.Snapshot().ID)
			if err != nil {
				return fmt.Errorf("резервирование команды: %w", err)
			}
			if !inserted {
				duplicate = true
				return nil
			}
		}
		var err error
		created, err = u.repo.Create(txCtx, value)
		if err != nil {
			return fmt.Errorf("insert trip: %w", err)
		}
		if err := u.repo.AddStatusChange(txCtx, created.Snapshot().ID, nil, trip.StatusActive, now); err != nil {
			return fmt.Errorf("record trip creation: %w", err)
		}
		return nil
	}); err != nil {
		return trip.Trip{}, false, fmt.Errorf("create trip transaction: %w", err)
	}
	if duplicate {
		return trip.Trip{}, true, nil
	}
	u.events.TripCreated(ctx, created.Snapshot().ID)
	return created, false, nil
}
