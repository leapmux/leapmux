package version

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

type buildComparisonCorpus struct {
	Cases []struct {
		Name            string
		A, B            json.RawMessage
		Relation, Order string
	}
}

func corpusBuild(t *testing.T, raw json.RawMessage) *leapmuxv1.BuildInfo {
	t.Helper()
	if string(raw) == "null" {
		return nil
	}
	var build leapmuxv1.BuildInfo
	require.NoError(t, protojson.Unmarshal(raw, &build))
	return &build
}

func TestCompareBuilds_Conformance(t *testing.T) {
	t.Parallel()

	corpusPath := testutil.RepoPath(t, "testdata", "build_comparison_conformance.json")
	raw, err := os.ReadFile(corpusPath)
	require.NoError(t, err)

	var corpus buildComparisonCorpus
	require.NoError(t, json.Unmarshal(raw, &corpus))
	require.NotEmpty(t, corpus.Cases)

	relationByName := map[string]BuildRelation{
		"unknown":  BuildUnknown,
		"match":    BuildMatch,
		"mismatch": BuildMismatch,
	}

	for _, tc := range corpus.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			a, b := corpusBuild(t, tc.A), corpusBuild(t, tc.B)
			want, ok := relationByName[tc.Relation]
			require.True(t, ok, "unknown relation %q", tc.Relation)
			assert.Equal(t, want, CompareBuilds(a, b))
			assert.Equal(t, tc.Order, string(OrderBuilds(a, b)))
			reverse := map[string]string{"older": "newer", "newer": "older", "same": "same", "unknown": "unknown"}
			assert.Equal(t, reverse[tc.Order], string(OrderBuilds(b, a)))
		})
	}
}

func TestParseBanner(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		banner     string
		wantVer    string
		wantCommit string
	}{
		{
			name:   "empty",
			banner: "",
		},
		{
			name:       "canonical dev banner with commit and timestamp",
			banner:     "0.0.1-dev · f9a8603 · Mon, 12/14/2026, 8:18:24 PM KST",
			wantVer:    "0.0.1-dev",
			wantCommit: "f9a8603",
		},
		{
			name:       "canonical dev banner with all-decimal short commit hash",
			banner:     "0.0.1-dev · 8472910 · Mon, 12/14/2026, 8:18:24 PM KST",
			wantVer:    "0.0.1-dev",
			wantCommit: "8472910",
		},
		{
			name:       "canonical dev banner without commit",
			banner:     "0.0.1-dev · Wed, 12/16/2026, 5:46:03 PM KST",
			wantVer:    "0.0.1-dev",
			wantCommit: "",
		},
		{
			name:       "legacy cli prefix with v",
			banner:     "cli: leapmux v1.2.3",
			wantVer:    "1.2.3",
			wantCommit: "",
		},
		{
			name:       "short 4-digit year segment is not treated as commit",
			banner:     "0.0.1-dev · 2026",
			wantVer:    "0.0.1-dev",
			wantCommit: "",
		},
		{
			name:       "non-hex branch segment is not treated as commit",
			banner:     "0.0.1-dev · feature/foo · Wed, 12/16/2026, 5:46:03 PM KST",
			wantVer:    "0.0.1-dev",
			wantCommit: "",
		},
		{
			name:       "dirty dev commit hash is extracted",
			banner:     "0.0.1-dev · 98b623b4c-dirty · Thu, 12/17/2026, 4:40:00 AM KST",
			wantVer:    "0.0.1-dev",
			wantCommit: "98b623b4c-dirty",
		},
		{
			name:       "bare -dirty suffix without hex hash is ignored",
			banner:     "0.0.1-dev · -dirty · Thu, 12/17/2026, 4:40:00 AM KST",
			wantVer:    "0.0.1-dev",
			wantCommit: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotVer, gotCommit := ParseBanner(tc.banner)
			assert.Equal(t, tc.wantVer, gotVer)
			assert.Equal(t, tc.wantCommit, gotCommit)
		})
	}
}

func TestCommitsMatch(t *testing.T) {
	t.Parallel()

	assert.False(t, CommitsMatch("", ""))
	assert.False(t, CommitsMatch("-dirty", "-dirty"))
	assert.True(t, CommitsMatch("98b623b", "98b623b4c768ca5dddb66fbbc2f903768ae10978"))
	assert.True(t, CommitsMatch("98B623B4C", "98b623b"))
	assert.False(t, CommitsMatch("98b623b4c", "98b623b4c-dirty"))
	assert.True(t, CommitsMatch("98b623b-dirty", "98b623b4c-dirty"))
	assert.False(t, CommitsMatch("98b623", "98b623b"))
	assert.True(t, CommitsMatch("custom-tag", "custom-tag"))
	assert.False(t, CommitsMatch("custom-tag", "custom-tag-2"))
}
