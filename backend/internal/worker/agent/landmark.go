package agent

import (
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// EffectiveLandmarkKind returns stored, or LANDMARK_KIND_FAILED_ROW for a row with
// no stored kind whose completion is MESSAGE_COMPLETION_ERROR.
func EffectiveLandmarkKind(stored leapmuxv1.LandmarkKind, completion leapmuxv1.MessageCompletion) leapmuxv1.LandmarkKind {
	if stored != leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED {
		return stored
	}
	if completion == leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR {
		return leapmuxv1.LandmarkKind_LANDMARK_KIND_FAILED_ROW
	}
	return leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED
}

// StorableLandmarkKind reports whether kind is UNSPECIFIED or one of the kinds
// that messages.landmark_kind admits (USER_MESSAGE to AGENT_ERROR).
func StorableLandmarkKind(kind leapmuxv1.LandmarkKind) bool {
	return kind == leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED ||
		(kind >= leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE &&
			kind <= leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR)
}

// ValidateNotificationLandmarkKind returns an error when a notification write
// specifies a caller-supplied landmark kind. The service derives every
// notification landmark kind (agent error, subagent report, compaction) from
// the payload and the provider plugin's Classify method.
func ValidateNotificationLandmarkKind(kind leapmuxv1.LandmarkKind) error {
	if kind == leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED {
		return nil
	}
	return fmt.Errorf("notification content cannot carry landmark kind %d", kind)
}
