package list_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	"github.com/oant25/go_course/internal/domain/trip"
	"github.com/oant25/go_course/internal/model"
	"github.com/oant25/go_course/internal/usecase/positions/list"
)

func TestListPositions(t *testing.T) {
	repo := NewMockrepository(gomock.NewController(t))
	u := list.New(repo)
	id := uuid.New()
	saved := model.Position{ID: 42, TripID: id}
	repo.EXPECT().ListPositions(t.Context(), id).Return([]model.Position{saved}, nil)
	got, err := u.Execute(t.Context(), id)
	if err != nil || len(got) != 1 || got[0] != saved {
		t.Fatalf("получено %+v, ошибка %v", got, err)
	}
	missing := uuid.New()
	repo.EXPECT().ListPositions(t.Context(), missing).Return(nil, trip.ErrTripNotFound)
	if _, err := u.Execute(t.Context(), missing); !errors.Is(err, trip.ErrTripNotFound) {
		t.Fatalf("не сохранилась причина ошибки: %v", err)
	}
}
