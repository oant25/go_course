package list

import (
	"context"
	"fmt"

	api "github.com/oant25/go_course/internal/generated"
	"github.com/oant25/go_course/internal/http/positionconvert"
)

type Handler struct{ usecase usecase }

func New(usecase usecase) *Handler { return &Handler{usecase: usecase} }

func (h *Handler) ListTripPositions(ctx context.Context, req api.ListTripPositionsRequestObject) (api.ListTripPositionsResponseObject, error) {
	positions, err := h.usecase.Execute(ctx, req.TripId)
	if err != nil {
		return nil, fmt.Errorf("получение маршрута: %w", err)
	}
	body := make([]api.TripPosition, 0, len(positions))
	for _, value := range positions {
		body = append(body, positionconvert.ToAPI(value))
	}
	return api.ListTripPositions200JSONResponse{Positions: body}, nil
}
