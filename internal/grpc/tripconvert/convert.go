package tripconvert

import (
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/oant25/go_course/internal/domain/trip"
	tripv1 "github.com/oant25/go_course/internal/generated/trip/v1"
	"github.com/oant25/go_course/internal/model"
)

func UUID(field, raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, &trip.ValidationError{Field: field, Reason: "ожидается UUID"}
	}
	return id, nil
}

func Point(field string, value *tripv1.Coordinates) (trip.Point, error) {
	if value == nil {
		return trip.Point{}, &trip.ValidationError{Field: field, Reason: "обязательное поле"}
	}
	return trip.Point{Latitude: value.GetLatitude(), Longitude: value.GetLongitude()}, nil
}

func Time(field string, value *timestamppb.Timestamp) (time.Time, error) {
	if err := value.CheckValid(); err != nil {
		return time.Time{}, &trip.ValidationError{Field: field, Reason: "ожидается допустимая временная метка"}
	}
	return value.AsTime(), nil
}

func Trip(value trip.Trip) *tripv1.Trip {
	state := value.Snapshot()
	var status tripv1.TripStatus
	switch state.Status {
	case trip.StatusActive:
		status = tripv1.TripStatus_TRIP_STATUS_ACTIVE
	case trip.StatusCompleted:
		status = tripv1.TripStatus_TRIP_STATUS_COMPLETED
	}
	return &tripv1.Trip{
		Id: state.ID.String(), UserId: state.UserID.String(), DriverId: state.DriverID.String(),
		Price: state.Price, Status: status,
		StartPoint: &tripv1.Coordinates{Latitude: state.Start.Latitude, Longitude: state.Start.Longitude},
		EndPoint:   &tripv1.Coordinates{Latitude: state.End.Latitude, Longitude: state.End.Longitude},
		StartedAt:  timestamppb.New(state.StartedAt), FinishedAt: optionalTime(state.FinishedAt),
		LastPositionAt: optionalTime(state.LastPositionAt),
	}
}

func Position(value model.Position) *tripv1.Position {
	return &tripv1.Position{
		Id: value.ID, TripId: value.TripID.String(),
		Coordinates: &tripv1.Coordinates{Latitude: value.Latitude, Longitude: value.Longitude},
		RecordedAt:  timestamppb.New(value.RecordedAt),
	}
}

func optionalTime(value *time.Time) *timestamppb.Timestamp {
	if value == nil {
		return nil
	}
	return timestamppb.New(*value)
}
