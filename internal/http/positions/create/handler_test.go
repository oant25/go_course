package create_test

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	"github.com/oant25/go_course/internal/domain/trip"
	api "github.com/oant25/go_course/internal/generated"
	transport "github.com/oant25/go_course/internal/http"
	"github.com/oant25/go_course/internal/http/positions/create"
	"github.com/oant25/go_course/internal/model"
)

const (
	validBody      = `{"coordinates":{"latitude":59.935,"longitude":30.335},"recorded_at":"2026-08-24T12:00:05Z"}`
	recordedAtText = "2026-08-24T12:00:05Z"
)

func TestCreatePosition(t *testing.T) {
	t.Parallel()

	id := uuid.New()
	at := time.Date(2026, 8, 24, 12, 0, 5, 0, time.UTC)
	point := model.Position{ID: 42, TripID: id, Latitude: 59.935, Longitude: 30.335, RecordedAt: at}
	usecase := NewMockusecase(gomock.NewController(t))
	usecase.EXPECT().Execute(gomock.Any(), model.SavePositionInput{
		TripID: id, Latitude: point.Latitude, Longitude: point.Longitude, RecordedAt: at,
	}).Return(point, nil)

	res := postPosition(t, usecase, id.String(), validBody)
	contentType := res.Header().Get("Content-Type")
	if res.Code != http.StatusCreated || contentType != "application/json" {
		t.Fatalf("статус=%d, Content-Type=%s, тело=%s", res.Code, contentType, res.Body)
	}
	var body api.TripPosition
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Id != point.ID || body.TripId != id || body.Coordinates.Latitude != point.Latitude ||
		body.Coordinates.Longitude != point.Longitude || !body.RecordedAt.Equal(at) {
		t.Fatalf("неверная координата в ответе: %+v", body)
	}
}

func TestCreatePositionRejectsInvalidRequest(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		body string
	}{
		{"широта вне диапазона", strings.Replace(validBody, "59.935", "91", 1)},
		{"долгота вне диапазона", strings.Replace(validBody, "30.335", "-181", 1)},
		{"неверная дата", strings.Replace(validBody, recordedAtText, "не дата", 1)},
		{"нет обязательных полей", "{}"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			usecase := NewMockusecase(gomock.NewController(t))
			assertProblem(t, postPosition(t, usecase, uuid.NewString(), tt.body), http.StatusBadRequest, "invalid_request")
		})
	}
}

func TestCreatePositionMapsUsecaseErrors(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"поездка не найдена", trip.ErrTripNotFound, http.StatusNotFound, "trip_not_found"},
		{"поездка завершена", trip.ErrTripCompleted, http.StatusConflict, "trip_completed"},
		{"координата из будущего", &trip.ValidationError{Field: "recorded_at", Reason: "более минуты в будущем"}, http.StatusBadRequest, "invalid_request"},
		{"ошибка хранилища", errors.New("private_repository_detail"), http.StatusInternalServerError, "internal_error"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			usecase := NewMockusecase(gomock.NewController(t))
			usecase.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(model.Position{}, tt.err)
			res := postPosition(t, usecase, uuid.NewString(), validBody)
			assertProblem(t, res, tt.status, tt.code)
			if strings.Contains(res.Body.String(), "private_repository_detail") {
				t.Fatal("ответ раскрывает внутреннюю ошибку хранилища")
			}
		})
	}
}

func postPosition(t *testing.T, usecase *Mockusecase, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	server := transport.NewServer(nil, nil, nil, nil, nil, create.New(usecase), nil)
	router, err := transport.NewRouter(server, slog.New(slog.NewJSONHandler(io.Discard, nil)), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/trips/"+id+"/positions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	return res
}

func assertProblem(t *testing.T, res *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var body api.Problem
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if res.Code != status || int(body.Status) != status || body.Code != code || res.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("статус=%d, тело=%s. Ожидались статус %d и код %q", res.Code, res.Body, status, code)
	}
}
