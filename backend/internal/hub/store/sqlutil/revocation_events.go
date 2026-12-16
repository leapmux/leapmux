package sqlutil

import (
	"fmt"
	"strings"
)

// RevocationEventsInsertChunkSize caps rows per multi-row INSERT into
// revocation_events (6 bind parameters per row = 3,000 params/chunk, well
// within SQLite, PostgreSQL, and MySQL parameter limits).
const RevocationEventsInsertChunkSize = 500

// BuildRevocationEventsInsert builds a multi-row INSERT statement for count
// rows in revocation_events. Set numberedPlaceholders to true for PostgreSQL
// ($1..$N) and false for SQLite and MySQL (?).
func BuildRevocationEventsInsert(count int, numberedPlaceholders bool) string {
	var b strings.Builder
	b.WriteString("INSERT INTO revocation_events (id, kind, subject_id, user_id, user_auth_generation, policy_generation) VALUES ")
	for i := range count {
		if i > 0 {
			b.WriteByte(',')
		}
		if numberedPlaceholders {
			base := i * 6
			fmt.Fprintf(&b, "($%d,$%d,$%d,$%d,$%d,$%d)", base+1, base+2, base+3, base+4, base+5, base+6)
		} else {
			b.WriteString("(?,?,?,?,?,?)")
		}
	}
	return b.String()
}
