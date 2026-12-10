package create

import (
	"context"

	"github.com/oant25/go_course/internal/domain/trip"
	tripv1 "github.com/oant25/go_course/internal/generated/trip/v1"
	"github.com/oant25/go_course/internal/grpc/tripconvert"
	"github.com/oant25/go_course/internal/model"
)

func Handle(ctx context.Context, req *tripv1.CreateTripRequest, execute func(context.Context, model.CreateTripInput) (trip.Trip, error)) (*tripv1.Trip, error) {
	userID, err := tripconvert.UUID("user_id", req.GetUserId())
	if err != nil {
		return nil, err
	}
	driverID, err := tripconvert.UUID("driver_id", req.GetDriverId())
	if err != nil {
		return nil, err
	}
	start, err := tripconvert.Point("start_point", req.GetStartPoint())
	if err != nil {
		return nil, err
	}
	end, err := tripconvert.Point("end_point", req.GetEndPoint())
	if err != nil {
		return nil, err
	}
	value, err := execute(ctx, model.CreateTripInput{
		UserID: userID, DriverID: driverID, Start: start, End: end, Price: req.GetPrice(),
	})
	if err != nil {
		return nil, err
	}
	return tripconvert.Trip(value), nil
}
