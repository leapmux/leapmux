// Package version exposes the build-time identity of the running
// binary and a canonical string form used by the startup banner,
// the `leapmux version` CLI, the worker/hub RPC responses, and the
// frontend AboutDialog. Keeping the format in one place prevents
// drift between those surfaces.
package version

import (
	"runtime/debug"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const vcsShortHashLen = 9

// Value is the build-time version string, set via ldflags or at startup.
var Value = "dev"

// CommitHash is the git commit hash at build time, set via ldflags or Go VCS
// build info fallback.
var CommitHash string

// CommitTime is the commit timestamp of the HEAD commit, set via ldflags or Go
// VCS build info fallback.
var CommitTime string

// BuildTime is the build timestamp, set via ldflags.
var BuildTime string

// Branch is the git ref (branch name, or tag name when HEAD is on a
// tag) at build time, set via ldflags. Empty when HEAD is detached
// outside any named ref.
var Branch string

// IsDirty reports whether the binary was built from a modified Git working
// tree. applyVCSBuildInfo sets it from Go's vcs.modified build setting, and
// Identity.Normalized also treats a "-dirty" suffix on CommitHash as dirty.
var IsDirty bool

func init() {
	if info, ok := debug.ReadBuildInfo(); ok {
		applyVCSBuildInfo(info)
	}
}

func applyVCSBuildInfo(info *debug.BuildInfo) {
	if info == nil {
		return
	}
	var revision, vcsTime, modified string
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = strings.TrimSpace(setting.Value)
		case "vcs.time":
			vcsTime = strings.TrimSpace(setting.Value)
		case "vcs.modified":
			modified = strings.TrimSpace(setting.Value)
		}
	}
	if modified == "true" {
		IsDirty = true
	}
	if strings.TrimSpace(CommitHash) == "" && revision != "" {
		if len(revision) > vcsShortHashLen {
			revision = revision[:vcsShortHashLen]
		}
		if modified == "true" {
			revision += "-dirty"
		}
		CommitHash = revision
	}
	if strings.TrimSpace(CommitTime) == "" && vcsTime != "" {
		CommitTime = vcsTime
	}
}

// BuildInfoProto returns the running binary's build identity as the one
// message every surface reports it in: the hub's system information, a
// worker's system information, and the desktop app's startup information.
// A fresh message on every call, so a caller may keep or change it.
func BuildInfoProto() *leapmuxv1.BuildInfo {
	return &leapmuxv1.BuildInfo{
		Version:    Value,
		CommitHash: CommitHash,
		CommitTime: CommitTime,
		BuildTime:  BuildTime,
		Branch:     Branch,
	}
}

// Format returns the canonical single-line identity string, e.g.
//
//	0.0.1-dev · 9c81b87 · feature/foo · Thu, 4/23/2026, 11:45:00 PM KST
//
// Fields are joined with " · " and each is included conditionally:
//
//   - Value is always present (falls back to "dev").
//   - CommitHash is included when set.
//   - Branch is omitted on "main" or when empty (detached HEAD, tag
//     builds, ad-hoc checkouts). When present and non-main it's
//     shown verbatim so dev builds advertise their feature branch.
//     Release vs. unreleased is encoded by Value's "-dev" suffix.
//   - BuildTime is formatted in the local timezone when set.
func Format() string {
	return FormatBuild(BuildInfoProto())
}

// FormatBuild is Format for a build that any binary reported, such as a worker's
// system information. A field that the report leaves empty is omitted, the
// version included, and a nil build formats as "".
func FormatBuild(b *leapmuxv1.BuildInfo) string {
	parts := make([]string, 0, 4)
	if version := b.GetVersion(); version != "" {
		parts = append(parts, version)
	}
	if commit := b.GetCommitHash(); commit != "" {
		parts = append(parts, commit)
	}
	if branch := b.GetBranch(); branch != "" && branch != "main" {
		parts = append(parts, branch)
	}
	if buildTime := b.GetBuildTime(); buildTime != "" {
		parts = append(parts, FormatLocalTimestamp(buildTime))
	}
	return strings.Join(parts, " · ")
}

// FormatLocalTimestamp converts an RFC3339 timestamp to the
// human-readable local form shown in banners and About dialogs. On
// parse failure the input is returned unchanged so we never lose
// information.
func FormatLocalTimestamp(iso string) string {
	if iso == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return iso
	}
	local := t.Local()
	zone, _ := local.Zone()
	if zone == "" {
		zone = local.Format("-07:00")
	}
	return local.Format("Mon, 1/2/2006, 3:04:05 PM") + " " + zone
}

// Identity holds the source-level build identity of a LeapMux binary.
// Unlike Format, it excludes BuildTime so two binaries compiled from the same
// source tree (such as the Desktop sidecar and the bundled CLI) match even
// when compiled at different times.
type Identity struct {
	Version    string `json:"version"`
	CommitHash string `json:"commit_hash,omitempty"`
	CommitTime string `json:"commit_time,omitempty"`
	Branch     string `json:"branch,omitempty"`
	IsDirty    bool   `json:"is_dirty"`
}

// CurrentIdentity returns the normalized source-level build identity of this
// running binary.
func CurrentIdentity() Identity {
	return IdentityFor(BuildInfoProto(), IsDirty)
}

// IdentityFor derives a normalized source-level build identity from a BuildInfo
// message and an explicit dirty flag.
func IdentityFor(b *leapmuxv1.BuildInfo, isDirty bool) Identity {
	return Identity{
		Version:    b.GetVersion(),
		CommitHash: b.GetCommitHash(),
		CommitTime: b.GetCommitTime(),
		Branch:     b.GetBranch(),
		IsDirty:    isDirty,
	}.Normalized()
}

// Normalized returns a copy of id with canonicalized fields:
//   - Version trimmed and stripped of any leading "v".
//   - CommitHash lowercased and stripped of any "-dirty" suffix (folded into IsDirty).
//   - CommitTime normalized to RFC 3339 UTC when parseable.
//   - Branch trimmed, with "main" normalized to empty to match detached/local builds.
func (id Identity) Normalized() Identity {
	hash, hashDirty := splitCommitDirty(id.CommitHash)
	return Identity{
		Version:    NormalizeVersion(id.Version),
		CommitHash: hash,
		CommitTime: normalizeCommitTime(id.CommitTime),
		Branch:     normalizeBranch(id.Branch),
		IsDirty:    id.IsDirty || hashDirty,
	}
}

// SameSource reports whether id and other describe the same source build.
// Both sides must have a non-empty Version. CommitTime compares normalized UTC
// instants, Branch normalizes "main" to empty, IsDirty must agree, and
// non-empty CommitHash values match via CommitsMatch (supporting short/long
// hex prefixes of the same commit).
//
// The name Matches is impossible here: internal/audit takes each call of a
// method with that name for a comparison of user identities.
func (id Identity) SameSource(other Identity) bool {
	a := id.Normalized()
	b := other.Normalized()
	if a.Version == "" || b.Version == "" || a.Version != b.Version {
		return false
	}
	if a.IsDirty != b.IsDirty {
		return false
	}
	if a.Branch != b.Branch {
		return false
	}
	if a.CommitTime != b.CommitTime {
		return false
	}
	if a.CommitHash == "" && b.CommitHash == "" {
		return true
	}
	return CommitsMatch(a.CommitHash, b.CommitHash)
}

// String returns an unambiguous single-line representation of the normalized
// identity for persistence (such as devtools state.LastVersion).
func (id Identity) String() string {
	n := id.Normalized()
	dirty := "false"
	if n.IsDirty {
		dirty = "true"
	}
	return "version=" + escapeIdentityField(n.Version) +
		"; commit=" + escapeIdentityField(n.CommitHash) +
		"; commit_time=" + escapeIdentityField(n.CommitTime) +
		"; branch=" + escapeIdentityField(n.Branch) +
		"; dirty=" + dirty
}

func normalizeCommitTime(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return trimmed
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func normalizeBranch(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "main" {
		return ""
	}
	return trimmed
}

var identityFieldEscaper = strings.NewReplacer(
	"%", "%25",
	";", "%3B",
	"\r", "%0D",
	"\n", "%0A",
)

func escapeIdentityField(s string) string {
	return identityFieldEscaper.Replace(s)
}
