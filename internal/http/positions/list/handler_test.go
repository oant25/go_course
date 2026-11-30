package list_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	"github.com/oant25/go_course/internal/domain/trip"
	api "github.com/oant25/go_course/internal/generated"
	transport "github.com/oant25/go_course/internal/http"
	"github.com/oant25/go_course/internal/http/positions/list"
	"github.com/oant25/go_course/internal/model"
)

func TestListPositions(t *testing.T) {
	t.Parallel()

	id := uuid.New()
	at := time.Date(2026, 8, 24, 12, 0, 5, 0, time.UTC)
	for _, tt := range []struct {
		name   string
		points []model.Position
	}{
		{"пустой маршрут", nil},
		{"маршрут с точками", []model.Position{
			{ID: 4, TripID: id, Latitude: 59, Longitude: 30, RecordedAt: at},
			{ID: 7, TripID: id, Latitude: 60, Longitude: 31, RecordedAt: at},
			{ID: 1, TripID: id, Latitude: 61, Longitude: 32, RecordedAt: at.Add(time.Second)},
		}},
		{"маршрут длиннее лимита буфера", longRoute(id, at)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			usecase := NewMockusecase(gomock.NewController(t))
			usecase.EXPECT().Execute(gomock.Any(), id).Return(tt.points, nil)

			res := getPositions(t, usecase, id)
			if res.Code != http.StatusOK || res.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("статус=%d, тело=%s", res.Code, res.Body)
			}
			var body api.TripPositionsResponse
			if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Positions == nil || len(body.Positions) != len(tt.points) {
				t.Fatalf("неверный массив точек: %s", res.Body)
			}
			for i, point := range tt.points {
				got := body.Positions[i]
				if got.Id != point.ID || got.TripId != id || !got.RecordedAt.Equal(point.RecordedAt) ||
					got.Coordinates.Latitude != point.Latitude || got.Coordinates.Longitude != point.Longitude {
					t.Fatalf("точка %d: получено %+v, ожидается %+v", i, got, point)
				}
			}
		})
	}
}

func TestListPositionsMissingTrip(t *testing.T) {
	t.Parallel()

	id := uuid.New()
	usecase := NewMockusecase(gomock.NewController(t))
	usecase.EXPECT().Execute(gomock.Any(), id).Return(nil, trip.ErrTripNotFound)
	res := getPositions(t, usecase, id)
	var body api.Problem
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if res.Code != http.StatusNotFound || body.Status != http.StatusNotFound || body.Code != "trip_not_found" ||
		res.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("статус=%d, тело=%s. Ожидались 404 и trip_not_found", res.Code, res.Body)
	}
}

func getPositions(t *testing.T, usecase *Mockusecase, id uuid.UUID) *httptest.ResponseRecorder {
	t.Helper()
	server := transport.NewServer(nil, nil, nil, nil, nil, nil, list.New(usecase))
	router, err := transport.NewRouter(server, slog.New(slog.NewJSONHandler(io.Discard, nil)), 1024)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/trips/"+id.String()+"/positions", nil)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	return res
}

func longRoute(id uuid.UUID, at time.Time) []model.Position {
	points := make([]model.Position, 20)
	for i := range points {
		points[i] = model.Position{ID: int64(i + 1), TripID: id, Latitude: 59, Longitude: 30, RecordedAt: at}
	}
	return points
}
