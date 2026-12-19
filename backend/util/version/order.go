package version

import (
	"regexp"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// BuildOrder describes the first build relative to the second.
type BuildOrder string

const (
	OrderUnknown BuildOrder = "unknown"
	Older        BuildOrder = "older"
	Newer        BuildOrder = "newer"
	Same         BuildOrder = "same"
)

// OrderBuilds estimates development order. Commit times cannot establish Git
// ancestry. Keep compatibility checks on CompareBuilds.
func OrderBuilds(a, b *leapmuxv1.BuildInfo) BuildOrder {
	switch CompareBuilds(a, b) {
	case BuildMatch:
		return Same
	case BuildUnknown:
		return OrderUnknown
	case BuildMismatch:
		// Only differing builds need an order.
	}
	left, right := NormalizeVersion(a.GetVersion()), NormalizeVersion(b.GetVersion())
	if left != right {
		if !fullVersion(left) || !fullVersion(right) {
			return OrderUnknown
		}
		return buildOrder(semver.Compare("v"+left, "v"+right))
	}
	hashA, dirtyA := splitCommitDirty(a.GetCommitHash())
	hashB, dirtyB := splitCommitDirty(b.GetCommitHash())
	if dirtyA || dirtyB || hashA == "" || hashB == "" {
		return OrderUnknown
	}
	if x, y := strings.TrimSpace(a.GetBranch()), strings.TrimSpace(b.GetBranch()); x != "" && y != "" && x != y {
		return OrderUnknown
	}
	t1, ok1 := commitInstant(a.GetCommitTime())
	t2, ok2 := commitInstant(b.GetCommitTime())
	if !ok1 || !ok2 {
		return OrderUnknown
	}
	return buildOrder(t1.Compare(t2))
}

// x/mod also accepts shortened versions such as v1 and v1.2.
func fullVersion(v string) bool {
	return strings.Count(v, ".") >= 2 && semver.IsValid("v"+v)
}

// Require explicit UTC offsets and the same RFC 3339 precision on both clients.
var commitTimestamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

func commitInstant(s string) (time.Time, bool) {
	if !commitTimestamp.MatchString(s) {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil
}

// Different builds can have equal precedence or identical timestamps.
func buildOrder(cmp int) BuildOrder {
	switch {
	case cmp < 0:
		return Older
	case cmp > 0:
		return Newer
	default:
		return OrderUnknown
	}
}
