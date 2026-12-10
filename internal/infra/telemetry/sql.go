package telemetry

import (
	"regexp"
	"strings"

	"github.com/oant25/go_course/internal/diagnostic"
)

var sqlWords = regexp.MustCompile(`[A-Za-z_][A-Za-z_0-9]*`)

func SQLMetadata(query string) (operation, collection string) {
	words := sqlWords.FindAllString(query, -1)
	if len(words) == 0 {
		return "UNKNOWN", ""
	}
	operation = strings.ToUpper(words[0])
	marker := ""
	switch operation {
	case "SELECT":
		marker = "FROM"
	case "INSERT":
		marker = "INTO"
	case "UPDATE":
		marker = "UPDATE"
	case "BEGIN", "COMMIT", "ROLLBACK":
		return operation, ""
	default:
		return "UNKNOWN", ""
	}
	for i, word := range words {
		if strings.ToUpper(word) != marker || i+1 >= len(words) {
			continue
		}
		candidate := strings.ToLower(words[i+1])
		if candidate == "public" && i+2 < len(words) {
			candidate = strings.ToLower(words[i+2])
		}
		switch candidate {
		case "trips", "trip_status_history", "trip_positions", "processed_commands":
			return operation, candidate
		}
		return operation, ""
	}
	return operation, ""
}

func SafeSQL(query string) string { return diagnostic.SafeSQL(query) }
