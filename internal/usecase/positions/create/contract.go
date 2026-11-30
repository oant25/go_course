//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test

package create

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/oant25/go_course/internal/model"
)

type repository interface {
	SavePosition(context.Context, model.SavePositionInput) (model.Position, error)
}

type txManager interface {
	Do(context.Context, func(context.Context) error) error
}

type clock interface {
	Now() time.Time
}

type pendingRequests interface {
	Cancel(uuid.UUID)
}

type recorder interface {
	PositionSaved(context.Context)
}
