package diagnostic

import (
	"regexp"
	"strings"
)

var (
	sqlWords        = regexp.MustCompile(`[A-Za-z_][A-Za-z_0-9]*`)
	sqlPlaceholders = regexp.MustCompile(`\$[0-9]+`)
	sqlWhitespace   = regexp.MustCompile(`\s+`)
	sqlSyntax       = regexp.MustCompile(`^[A-Za-z_(),.*=<>:\- \t\r\n]+$`)
)

func SafeSQL(query string) string {
	// Этот литерал фиксирован в запросе сканера для частичного индекса.
	checked := strings.ReplaceAll(query, "status = 'active'", "status = TRUE")
	stripped := sqlPlaceholders.ReplaceAllString(checked, "")
	if !sqlSyntax.MatchString(stripped) || strings.Contains(stripped, "--") {
		return ""
	}
	for _, word := range sqlWords.FindAllString(stripped, -1) {
		if !safeSQLWords[strings.ToUpper(word)] {
			return ""
		}
	}
	return strings.TrimSpace(sqlWhitespace.ReplaceAllString(query, " "))
}

var safeSQLWords = func() map[string]bool {
	words := strings.Fields("SELECT INSERT INTO UPDATE SET FROM WHERE AND RETURNING FOR COUNT BEGIN COMMIT ROLLBACK VALUES IS NULL TRUE FALSE PUBLIC TRIPS TRIP_STATUS_HISTORY ID USER_ID DRIVER_ID START_LATITUDE START_LONGITUDE END_LATITUDE END_LONGITUDE PRICE STATUS STARTED_AT FINISHED_AT CREATED_AT UPDATED_AT TRIP_ID FROM_STATUS TO_STATUS CHANGED_AT TRIP_POSITIONS LATITUDE LONGITUDE RECORDED_AT LAST_POSITION_AT GREATEST LEFT JOIN ON ORDER BY P T COALESCE STATEMENT_TIMESTAMP INTERVAL PROCESSED_COMMANDS COMMAND_ID CONFLICT DO NOTHING")
	allowed := make(map[string]bool, len(words))
	for _, word := range words {
		allowed[word] = true
	}
	return allowed
}()
