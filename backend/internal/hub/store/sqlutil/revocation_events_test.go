package sqlutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestBuildRevocationEventsInsert(t *testing.T) {
	t.Parallel()

	assert.Equal(t,
		"INSERT INTO revocation_events (id, kind, subject_id, user_id, user_auth_generation, policy_generation) VALUES (?,?,?,?,?,?)",
		BuildRevocationEventsInsert(1, false),
	)
	assert.Equal(t,
		"INSERT INTO revocation_events (id, kind, subject_id, user_id, user_auth_generation, policy_generation) VALUES (?,?,?,?,?,?),(?,?,?,?,?,?)",
		BuildRevocationEventsInsert(2, false),
	)
	assert.Equal(t,
		"INSERT INTO revocation_events (id, kind, subject_id, user_id, user_auth_generation, policy_generation) VALUES ($1,$2,$3,$4,$5,$6)",
		BuildRevocationEventsInsert(1, true),
	)
	assert.Equal(t,
		"INSERT INTO revocation_events (id, kind, subject_id, user_id, user_auth_generation, policy_generation) VALUES ($1,$2,$3,$4,$5,$6),($7,$8,$9,$10,$11,$12)",
		BuildRevocationEventsInsert(2, true),
	)
}
