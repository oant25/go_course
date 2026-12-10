package finish

import (
	"context"

	"github.com/google/uuid"

	"github.com/oant25/go_course/internal/domain/trip"
	tripv1 "github.com/oant25/go_course/internal/generated/trip/v1"
	"github.com/oant25/go_course/internal/grpc/tripconvert"
)

func Handle(ctx context.Context, req *tripv1.FinishTripRequest, execute func(context.Context, uuid.UUID) (trip.Trip, error)) (*tripv1.Trip, error) {
	id, err := tripconvert.UUID("trip_id", req.GetTripId())
	if err != nil {
		return nil, err
	}
	value, err := execute(ctx, id)
	if err != nil {
		return nil, err
	}
	return tripconvert.Trip(value), nil
}
