package positionconvert

import (
	api "github.com/oant25/go_course/internal/generated"
	"github.com/oant25/go_course/internal/model"
)

func ToAPI(value model.Position) api.TripPosition {
	return api.TripPosition{
		Id:     value.ID,
		TripId: value.TripID,
		Coordinates: api.Coordinates{
			Latitude:  value.Latitude,
			Longitude: value.Longitude,
		},
		RecordedAt: value.RecordedAt.UTC(),
	}
}
