package push

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const (
	pushPath        = "/api/v1/push"
	requestPosition = "REQUEST_POSITION"
)

type Client struct {
	client    *http.Client
	transport *http.Transport
	endpoint  string
}

type HTTPError struct {
	StatusCode int
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("Push Service ответил HTTP %d", e.StatusCode)
}

func (e *HTTPError) HTTPStatusCode() int { return e.StatusCode }

type TransportError struct {
	cause error
}

func (e *TransportError) Error() string { return "сбой транспорта Push Service" }
func (e *TransportError) Unwrap() error { return e.cause }

type pushRequest struct {
	RequestID   string            `json:"request_id"`
	RecipientID uuid.UUID         `json:"recipient_id"`
	Kind        string            `json:"kind"`
	Data        map[string]string `json:"data"`
}

func New(baseURL string, timeout time.Duration, traces trace.TracerProvider) *Client {
	transport := &http.Transport{}
	instrumented := otelhttp.NewTransport(transport,
		otelhttp.WithTracerProvider(traces),
		otelhttp.WithMeterProvider(noop.NewMeterProvider()),
		otelhttp.WithPropagators(propagation.TraceContext{}),
	)
	return &Client{
		client:    &http.Client{Timeout: timeout, Transport: instrumented, CheckRedirect: refuseRedirect},
		transport: transport,
		endpoint:  strings.TrimRight(baseURL, "/") + pushPath,
	}
}

func refuseRedirect(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }

func (c *Client) RequestPosition(ctx context.Context, driverID, tripID uuid.UUID) error {
	id, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("создание идентификатора команды: %w", err)
	}
	payload := pushRequest{RequestID: id.String(), RecipientID: driverID, Kind: requestPosition, Data: map[string]string{"trip_id": tripID.String()}}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("кодирование команды: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return &TransportError{cause: err}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return &TransportError{cause: err}
	}
	defer func() { _ = resp.Body.Close() }()
	_, readErr := io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusAccepted {
		return &HTTPError{StatusCode: resp.StatusCode}
	}
	if readErr != nil {
		return &TransportError{cause: readErr}
	}
	return nil
}

func (c *Client) Close() { c.transport.CloseIdleConnections() }
