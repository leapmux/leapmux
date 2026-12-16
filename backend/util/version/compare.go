package version

import (
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// BuildRelation classifies how two LeapMux builds compare.
type BuildRelation int

const (
	// BuildUnknown reports that compatibility cannot be determined from the
	// available metadata (for example, an empty version or two untagged local
	// dev builds with no commit hash).
	BuildUnknown BuildRelation = iota
	// BuildMatch reports that both builds represent the same release version
	// or the same tagged dev commit.
	BuildMatch
	// BuildMismatch reports that the two builds differ in release version,
	// dev vs. release kind, dev version string, or dev commit identity.
	BuildMismatch
)

// IsDevVersion reports whether ver represents an unreleased development build
// ("dev" or ending in "-dev", ignoring any leading "v" and surrounding space).
func IsDevVersion(ver string) bool {
	norm := NormalizeVersion(ver)
	return norm == "dev" || strings.HasSuffix(norm, "-dev")
}

// NormalizeVersion trims whitespace and a leading "v" from a version string.
func NormalizeVersion(ver string) string {
	return strings.TrimPrefix(strings.TrimSpace(ver), "v")
}

// CompareBuilds compares two BuildInfo messages using the shared LeapMux rules:
//   - Empty version on either side yields BuildUnknown.
//   - Release vs. release compares normalized version strings.
//   - Dev vs. release always yields BuildMismatch.
//   - Dev vs. dev compares normalized version strings first (differing dev
//     version strings yield BuildMismatch), then compares CommitHash when
//     either side sets it: matching hashes yield BuildMatch, differing hashes
//     or one-set/one-empty yield BuildMismatch, and two empty hashes yield
//     BuildUnknown so multi-machine local dev builds without embedded Git
//     metadata do not trigger false positives.
func CompareBuilds(a, b *leapmuxv1.BuildInfo) BuildRelation {
	verA := NormalizeVersion(a.GetVersion())
	verB := NormalizeVersion(b.GetVersion())
	if verA == "" || verB == "" {
		return BuildUnknown
	}
	devA := IsDevVersion(verA)
	devB := IsDevVersion(verB)
	if devA != devB {
		return BuildMismatch
	}
	if verA != verB {
		return BuildMismatch
	}
	if !devA {
		return BuildMatch
	}
	commitA := strings.TrimSpace(a.GetCommitHash())
	commitB := strings.TrimSpace(b.GetCommitHash())
	if commitA == "" && commitB == "" {
		return BuildUnknown
	}
	if CommitsMatch(commitA, commitB) {
		return BuildMatch
	}
	return BuildMismatch
}

const minPrefixCommitLen = 7

// CommitsMatch reports whether two dev commit identifiers refer to the same
// commit and working-tree cleanliness state. Two valid hex commit hashes
// (7..40 chars, ignoring an optional "-dirty" suffix) match when both have the
// same dirty state and one is a case-insensitive prefix of the other.
func CommitsMatch(a, b string) bool {
	hashA, dirtyA := splitCommitDirty(a)
	hashB, dirtyB := splitCommitDirty(b)
	if hashA == "" || hashB == "" || dirtyA != dirtyB {
		return false
	}
	if hashA == hashB {
		return true
	}
	if isHexCommitHash(hashA) && isHexCommitHash(hashB) {
		return strings.HasPrefix(hashA, hashB) || strings.HasPrefix(hashB, hashA)
	}
	return false
}

func splitCommitDirty(s string) (hash string, dirty bool) {
	norm := strings.ToLower(strings.TrimSpace(s))
	if before, ok := strings.CutSuffix(norm, "-dirty"); ok {
		return before, true
	}
	return norm, false
}

func isHexCommitHash(s string) bool {
	if len(s) < minPrefixCommitLen || len(s) > 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ParseBanner extracts the normalized version token and optional commit hash
// from a `leapmux version` banner line. It handles both canonical Format lines
// ("0.0.1-dev · f9a8603 · ...") and legacy prefixed lines ("cli: leapmux v1.2.3").
func ParseBanner(banner string) (ver, commit string) {
	line := strings.TrimSpace(banner)
	if line == "" {
		return "", ""
	}
	segments := strings.Split(line, "·")
	firstFields := strings.Fields(segments[0])
	for _, f := range firstFields {
		lower := strings.ToLower(f)
		if lower == "cli:" || lower == "leapmux" || lower == "version" {
			continue
		}
		tok := NormalizeVersion(f)
		if tok != "" {
			ver = tok
			break
		}
	}
	if ver == "" {
		return "", ""
	}
	if len(segments) >= 2 {
		candidate := strings.TrimSpace(segments[1])
		if isLikelyCommitHash(candidate) {
			commit = candidate
		}
	}
	return ver, commit
}

func isLikelyCommitHash(s string) bool {
	hash, _ := splitCommitDirty(s)
	return isHexCommitHash(hash)
}
