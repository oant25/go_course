//go:generate go tool mockgen -source ${GOFILE} -destination ../mocks_test.go -package grpcserver_test

package trip

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/oant25/go_course/internal/domain/trip"
	"github.com/oant25/go_course/internal/model"
)

type Creator interface {
	Execute(context.Context, model.CreateTripInput) (domain.Trip, error)
}

type Getter interface {
	Execute(context.Context, uuid.UUID) (domain.Trip, error)
}

type Finisher interface {
	Execute(context.Context, uuid.UUID) (domain.Trip, error)
}

type PositionAdder interface {
	Execute(context.Context, model.SavePositionInput) (model.Position, error)
}

type PositionLister interface {
	Execute(context.Context, uuid.UUID) ([]model.Position, error)
}
