package listpositions

import (
	"context"

	"github.com/google/uuid"

	tripv1 "github.com/oant25/go_course/internal/generated/trip/v1"
	"github.com/oant25/go_course/internal/grpc/tripconvert"
	"github.com/oant25/go_course/internal/model"
)

func Handle(ctx context.Context, req *tripv1.ListPositionsRequest, execute func(context.Context, uuid.UUID) ([]model.Position, error)) (*tripv1.ListPositionsResponse, error) {
	id, err := tripconvert.UUID("trip_id", req.GetTripId())
	if err != nil {
		return nil, err
	}
	values, err := execute(ctx, id)
	if err != nil {
		return nil, err
	}
	result := make([]*tripv1.Position, 0, len(values))
	for _, value := range values {
		result = append(result, tripconvert.Position(value))
	}
	return &tripv1.ListPositionsResponse{Positions: result}, nil
}
