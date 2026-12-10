package tripconvert_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/oant25/go_course/internal/domain/trip"
	"github.com/oant25/go_course/internal/grpc/tripconvert"
	"github.com/oant25/go_course/internal/model"
)

func TestTimestampConversion(t *testing.T) {
	zero := time.Time{}
	if _, err := tripconvert.Time("recorded_at", nil); err == nil {
		t.Fatal("пропущена обязательная временная метка")
	}
	at, err := tripconvert.Time("recorded_at", &timestamppb.Timestamp{})
	if err != nil || !at.Equal(time.Unix(0, 0)) {
		t.Fatalf("нулевая метка protobuf: %v, %v", at, err)
	}
	at, err = tripconvert.Time("recorded_at", timestamppb.New(zero))
	if err != nil || !at.IsZero() {
		t.Fatalf("нулевое время Go: %v, %v", at, err)
	}
	details := trip.Details{UserID: uuid.New(), DriverID: uuid.New()}
	value, err := trip.New(uuid.New(), details, zero)
	if err != nil {
		t.Fatal(err)
	}
	result := tripconvert.Trip(value)
	if result.GetStartedAt().CheckValid() != nil || !result.GetStartedAt().AsTime().IsZero() ||
		result.GetFinishedAt() != nil || result.GetLastPositionAt() != nil {
		t.Fatalf("неверные временные метки: %v", result)
	}
	state := value.Snapshot()
	state.LastPositionAt = &zero
	value, err = trip.Restore(state)
	if err != nil {
		t.Fatal(err)
	}
	if ts := tripconvert.Trip(value).GetLastPositionAt(); ts.CheckValid() != nil || !ts.AsTime().IsZero() {
		t.Fatalf("неверная необязательная метка: %v", ts)
	}
	position := tripconvert.Position(model.Position{})
	if ts := position.GetRecordedAt(); ts.CheckValid() != nil || !ts.AsTime().IsZero() {
		t.Fatalf("неверное время записи позиции: %v", ts)
	}
}
