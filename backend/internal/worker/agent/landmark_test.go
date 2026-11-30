package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestEffectiveLandmarkKind(t *testing.T) {
	t.Parallel()

	completions := []leapmuxv1.MessageCompletion{
		leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_UNSPECIFIED,
		leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_COMPLETE,
		leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_INTERRUPTED,
		leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR,
		leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_FINISHED,
	}

	for kind := leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE; kind <= leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR; kind++ {
		for _, completion := range completions {
			assert.Equal(t, kind, EffectiveLandmarkKind(kind, completion))
		}
	}

	assert.Equal(t,
		leapmuxv1.LandmarkKind_LANDMARK_KIND_FAILED_ROW,
		EffectiveLandmarkKind(leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR),
	)

	for _, completion := range completions {
		if completion == leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR {
			continue
		}
		assert.Equal(t,
			leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED,
			EffectiveLandmarkKind(leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED, completion),
		)
	}
}

func TestStorableLandmarkKind(t *testing.T) {
	t.Parallel()

	for ordinal := int32(0); ordinal <= 6; ordinal++ {
		assert.True(t, StorableLandmarkKind(leapmuxv1.LandmarkKind(ordinal)), "ordinal %d must be storable", ordinal)
	}
	for _, ordinal := range []int32{-1, 7, 8} {
		assert.False(t, StorableLandmarkKind(leapmuxv1.LandmarkKind(ordinal)), "ordinal %d must not be storable", ordinal)
	}
}

func TestValidateNotificationLandmarkKind(t *testing.T) {
	t.Parallel()

	assert.NoError(t, ValidateNotificationLandmarkKind(leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED))

	for _, kind := range []leapmuxv1.LandmarkKind{
		leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE,
		leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE,
		leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END,
		leapmuxv1.LandmarkKind_LANDMARK_KIND_SUBAGENT_REPORT,
		leapmuxv1.LandmarkKind_LANDMARK_KIND_COMPACTION,
		leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR,
		leapmuxv1.LandmarkKind_LANDMARK_KIND_FAILED_ROW,
		leapmuxv1.LandmarkKind(-1),
		leapmuxv1.LandmarkKind(99),
	} {
		assert.Error(t, ValidateNotificationLandmarkKind(kind), "kind %d must be rejected on notification content", kind)
	}
}
