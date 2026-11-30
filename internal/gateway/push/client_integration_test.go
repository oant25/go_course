//go:build integration

package push_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/oant25/go_course/internal/gateway/push"
)

func TestRequestPosition(t *testing.T) {
	driverID, tripID := uuid.New(), uuid.New()
	for _, status := range []int{http.StatusAccepted, http.StatusBadRequest, http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		seen := make(chan request, 2)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			item := request{method: r.Method, path: r.URL.Path, contentType: r.Header.Get("Content-Type")}
			item.err = json.NewDecoder(r.Body).Decode(&item.payload)
			seen <- item
			w.WriteHeader(status)
		}))
		client := push.New(server.URL, time.Second, noop.NewTracerProvider())
		err := client.RequestPosition(t.Context(), driverID, tripID)
		client.Close()
		server.Close()
		if len(seen) != 1 {
			t.Fatalf("ожидался один HTTP-вызов, получено %d", len(seen))
		}
		got := <-seen
		checkRequest(t, got, driverID, tripID)
		if status == http.StatusAccepted {
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		var statusErr *push.HTTPError
		if !errors.As(err, &statusErr) || statusErr.StatusCode != status {
			t.Fatalf("ожидалась ошибка HTTP %d, получено %v", status, err)
		}
	}
}

type request struct {
	payload struct {
		RequestID string            `json:"request_id"`
		Recipient uuid.UUID         `json:"recipient_id"`
		Kind      string            `json:"kind"`
		Data      map[string]string `json:"data"`
	}
	method, path, contentType string
	err                       error
}

func checkRequest(t *testing.T, got request, driverID, tripID uuid.UUID) {
	t.Helper()
	if got.err != nil || got.method != http.MethodPost || got.path != "/api/v1/push" || got.contentType != "application/json" {
		t.Fatalf("некорректный запрос: %+v", got)
	}
	if id, err := uuid.Parse(got.payload.RequestID); err != nil || id == uuid.Nil {
		t.Fatalf("некорректный request_id: %q", got.payload.RequestID)
	}
	if got.payload.Recipient != driverID || got.payload.Kind != "REQUEST_POSITION" || got.payload.Data["trip_id"] != tripID.String() {
		t.Fatalf("некорректная команда: %+v", got.payload)
	}
}

func TestCancelledRequestReturnsTransportError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	client := push.New("http://push.invalid", time.Second, noop.NewTracerProvider())
	t.Cleanup(client.Close)
	err := client.RequestPosition(ctx, uuid.New(), uuid.New())
	var transport *push.TransportError
	if !errors.As(err, &transport) || !errors.Is(err, context.Canceled) {
		t.Fatalf("ожидалась отмена HTTP-вызова, получено %v", err)
	}
}
