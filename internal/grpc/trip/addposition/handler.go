package addposition

import (
	"context"

	tripv1 "github.com/oant25/go_course/internal/generated/trip/v1"
	"github.com/oant25/go_course/internal/grpc/tripconvert"
	"github.com/oant25/go_course/internal/model"
)

func Handle(ctx context.Context, req *tripv1.AddPositionRequest, execute func(context.Context, model.SavePositionInput) (model.Position, error)) (*tripv1.Position, error) {
	id, err := tripconvert.UUID("trip_id", req.GetTripId())
	if err != nil {
		return nil, err
	}
	point, err := tripconvert.Point("coordinates", req.GetCoordinates())
	if err != nil {
		return nil, err
	}
	at, err := tripconvert.Time("recorded_at", req.GetRecordedAt())
	if err != nil {
		return nil, err
	}
	value, err := execute(ctx, model.SavePositionInput{
		TripID: id, Latitude: point.Latitude, Longitude: point.Longitude, RecordedAt: at,
	})
	if err != nil {
		return nil, err
	}
	return tripconvert.Position(value), nil
}
