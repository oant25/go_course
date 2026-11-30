package create_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	"github.com/oant25/go_course/internal/domain/trip"
	"github.com/oant25/go_course/internal/model"
	save "github.com/oant25/go_course/internal/usecase/positions/create"
)

func TestSavePosition(t *testing.T) {
	now := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	for _, commitFails := range []bool{false, true} {
		ctrl := gomock.NewController(t)
		repo := NewMockrepository(ctrl)
		tx := NewMocktxManager(ctrl)
		clock := NewMockclock(ctrl)
		pending := NewMockpendingRequests(ctrl)
		recorder := NewMockrecorder(ctrl)
		ctx := t.Context()
		in := model.SavePositionInput{TripID: uuid.New(), Latitude: 59.9, Longitude: 30.3, RecordedAt: now.Add(time.Minute)}
		saved := model.Position{ID: 42, TripID: in.TripID, Latitude: in.Latitude, Longitude: in.Longitude, RecordedAt: in.RecordedAt}
		commitErr := errors.New("сбой фиксации")
		clock.EXPECT().Now().Return(now)
		tx.EXPECT().Do(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, write func(context.Context) error) error {
			if err := write(ctx); err != nil {
				return err
			}
			if commitFails {
				return commitErr
			}
			return nil
		})
		writeCall := repo.EXPECT().SavePosition(ctx, in).Return(saved, nil)
		if !commitFails {
			gomock.InOrder(writeCall, pending.EXPECT().Cancel(in.TripID), recorder.EXPECT().PositionSaved(ctx))
		}
		got, err := save.New(repo, tx, clock, pending, recorder).Execute(ctx, in)
		if commitFails {
			if !errors.Is(err, commitErr) || got != (model.Position{}) {
				t.Fatalf("после сбоя фиксации получено %+v, ошибка %v", got, err)
			}
			continue
		}
		if err != nil || got != saved {
			t.Fatalf("получено %+v, ошибка %v, ожидалось %+v", got, err, saved)
		}
	}
}

func TestSaveRejectsFuturePosition(t *testing.T) {
	clock := NewMockclock(gomock.NewController(t))
	now := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	clock.EXPECT().Now().Return(now)
	_, err := save.New(nil, nil, clock, nil, nil).Execute(t.Context(), model.SavePositionInput{
		TripID: uuid.New(), RecordedAt: now.Add(time.Minute + time.Nanosecond),
	})
	var invalid *trip.ValidationError
	if !errors.As(err, &invalid) || invalid.Field != "recorded_at" {
		t.Fatalf("ожидалась ошибка валидации recorded_at, получено %v", err)
	}
}
