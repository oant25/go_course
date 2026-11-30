//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}

package positions

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/oant25/go_course/internal/model"
)

type (
	staleReader interface {
		FindStale(ctx context.Context, staleAfter time.Duration) ([]model.StaleTrip, error)
	}
	pushSender interface {
		RequestPosition(ctx context.Context, driverID, tripID uuid.UUID) error
	}
	ticker interface {
		Ticks() <-chan time.Time
		Stop()
	}
)
