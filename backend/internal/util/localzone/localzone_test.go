package localzone

import (
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The zone of the machine that runs the test has the same time as time.Local, in winter and in summer.
func TestName_IsTheZoneOfTheMachine(t *testing.T) {
	t.Parallel()
	zone, err := Name()
	if err != nil {
		t.Skip("this machine has rules without a name:", err)
	}
	location, err := time.LoadLocation(zone)
	require.NoError(t, err)
	for _, month := range []time.Month{time.January, time.July} {
		at := time.Date(2026, month, 1, 12, 0, 0, 0, time.UTC)
		_, want := at.In(time.Local).Zone()
		_, got := at.In(location).Zone()
		assert.Equal(t, want, got, zone)
	}
}
