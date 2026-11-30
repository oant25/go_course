package trip_test

import (
	"testing"
	"time"

	"github.com/oant25/go_course/internal/domain/trip"
)

func TestValidatePositionAcceptsParsedBeginOfCalendar(t *testing.T) {
	t.Parallel()
	recordedAt, err := time.Parse(time.RFC3339, "0001-01-01T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	if err := trip.ValidatePosition(trip.Point{Latitude: 59.9, Longitude: 30.3}, recordedAt, now); err != nil {
		t.Fatalf("корректная дата координаты отклонена: %v", err)
	}
}
