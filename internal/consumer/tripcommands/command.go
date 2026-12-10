package tripcommands

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/oant25/go_course/internal/domain/trip"
	"github.com/oant25/go_course/internal/model"
)

type coordinates struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}

type createTripCommand struct {
	ID       uuid.UUID    `json:"command_id"`
	UserID   uuid.UUID    `json:"user_id"`
	DriverID uuid.UUID    `json:"driver_id"`
	Start    *coordinates `json:"start_point"`
	End      *coordinates `json:"end_point"`
	Price    *int64       `json:"price"`
	IssuedAt *time.Time   `json:"issued_at"`
}

func (c createTripCommand) input() (model.CreateTripInput, error) {
	if c.Price == nil {
		return model.CreateTripInput{}, errors.New("price: обязательное поле")
	}
	if c.IssuedAt == nil {
		return model.CreateTripInput{}, errors.New("issued_at: обязательное поле")
	}
	if _, offset := c.IssuedAt.Zone(); offset != 0 {
		return model.CreateTripInput{}, errors.New("issued_at: ожидается время в UTC")
	}
	start, err := c.Start.point("start_point")
	if err != nil {
		return model.CreateTripInput{}, err
	}
	end, err := c.End.point("end_point")
	if err != nil {
		return model.CreateTripInput{}, err
	}
	return model.CreateTripInput{UserID: c.UserID, DriverID: c.DriverID, Start: start, End: end, Price: *c.Price}, nil
}

func (c *coordinates) point(field string) (trip.Point, error) {
	if c == nil || c.Latitude == nil || c.Longitude == nil {
		return trip.Point{}, fmt.Errorf("%s: обязательны latitude и longitude", field)
	}
	return trip.Point{Latitude: *c.Latitude, Longitude: *c.Longitude}, nil
}
