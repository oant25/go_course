package create

import (
	"context"
	"fmt"

	api "github.com/oant25/go_course/internal/generated"
	"github.com/oant25/go_course/internal/http/domainerror"
	"github.com/oant25/go_course/internal/http/positionconvert"
	"github.com/oant25/go_course/internal/model"
)

type Handler struct{ usecase usecase }

func New(usecase usecase) *Handler { return &Handler{usecase: usecase} }

func (h *Handler) CreateTripPosition(ctx context.Context, req api.CreateTripPositionRequestObject) (api.CreateTripPositionResponseObject, error) {
	if req.Body == nil {
		return nil, domainerror.ErrInvalidRequest
	}
	position, err := h.usecase.Execute(ctx, model.SavePositionInput{
		TripID:     req.TripId,
		Latitude:   req.Body.Coordinates.Latitude,
		Longitude:  req.Body.Coordinates.Longitude,
		RecordedAt: req.Body.RecordedAt,
	})
	if err != nil {
		return nil, fmt.Errorf("сохранение координаты: %w", err)
	}
	return api.CreateTripPosition201JSONResponse(positionconvert.ToAPI(position)), nil
}
