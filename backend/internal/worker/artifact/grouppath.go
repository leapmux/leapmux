package artifact

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
)

// windowsDrivePrefix matches a segment such as "C:" or "c:notes", which Windows
// resolves against a drive instead of the directory that contains the segment.
var windowsDrivePrefix = regexp.MustCompile(`^[A-Za-z]:`)

// ValidateGroupPath accepts a POSIX relative path inside an artifact group. A
// group archive extracts to these paths, so a path must stay below its root on
// every system.
func ValidateGroupPath(path string) error {
	if path == "" {
		return invalid("a group path must not be empty")
	}
	if utf8.RuneCountInString(path) > contracts.MaxArtifactGroupPathChars {
		return invalid("a group path must have at most %d characters", contracts.MaxArtifactGroupPathChars)
	}
	if strings.ContainsAny(path, "\\\x00") || !utf8.ValidString(path) {
		return invalid("the group path %q must use forward slashes and valid text", path)
	}
	for segment := range strings.SplitSeq(path, "/") {
		switch {
		case segment == "":
			return invalid("the group path %q must be relative and must not have an empty segment", path)
		case segment == "." || segment == "..":
			return invalid("the group path %q must not contain %q", path, segment)
		case windowsDrivePrefix.MatchString(segment):
			return invalid("the group path %q must not contain a drive letter", path)
		}
	}
	return nil
}

// ValidateGroupSegment accepts a path that specifies one direct child of a group.
func ValidateGroupSegment(segment string) error {
	if strings.Contains(segment, "/") {
		return invalid("the group path %q must be a single name without a slash", segment)
	}
	return ValidateGroupPath(segment)
}

// GroupSegmentFromName derives the name of a direct child from a file name or a
// title. The result always passes ValidateGroupSegment.
func GroupSegmentFromName(name string) string {
	segment := strings.TrimSpace(strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\':
			return '-'
		case 0, utf8.RuneError:
			return -1
		default:
			return r
		}
	}, name))
	if windowsDrivePrefix.MatchString(segment) {
		segment = segment[:1] + "-" + segment[2:]
	}
	if runes := []rune(segment); len(runes) > contracts.MaxArtifactGroupPathChars {
		segment = strings.TrimSpace(string(runes[:contracts.MaxArtifactGroupPathChars]))
	}
	if segment == "" || segment == "." || segment == ".." {
		return "artifact"
	}
	return segment
}

// GroupPathContains tells whether path lies strictly below the group at
// groupPath. The root group has an empty path. The slash keeps "app-v2" out of
// "app".
func GroupPathContains(groupPath, path string) bool {
	if groupPath == "" {
		return path != ""
	}
	return strings.HasPrefix(path, groupPath+"/")
}
