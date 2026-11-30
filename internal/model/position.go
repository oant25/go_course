package model

import (
	"time"

	"github.com/google/uuid"
)

type SavePositionInput struct {
	TripID              uuid.UUID
	Latitude, Longitude float64
	RecordedAt          time.Time
}

type Position struct {
	ID                  int64
	TripID              uuid.UUID
	Latitude, Longitude float64
	RecordedAt          time.Time
}

type StaleTrip struct {
	TripID, DriverID uuid.UUID
}
