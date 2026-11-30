package trip

import "time"

const positionFutureTolerance = time.Minute

func ValidatePosition(point Point, recordedAt, now time.Time) error {
	if err := point.validate("coordinates"); err != nil {
		return err
	}
	if recordedAt.After(now.Add(positionFutureTolerance)) {
		return &ValidationError{Field: "recorded_at", Reason: "укажите время не более чем на минуту позже текущего"}
	}
	return nil
}
