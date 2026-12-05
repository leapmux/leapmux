package developertools

import (
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBackupComparisonValidatesAllStartupMarkers(t *testing.T) {
	const private = "# unrelated local setting"
	block := profileBegin + "\nold\n" + profileEnd + "\n"
	for _, tc := range []struct {
		name, before, after string
		invalid             bool
	}{
		{"edited", block, profileBegin + "\nnew\n" + profileEnd + "\n", false},
		{"second block", block, block + block, true},
		{"unclosed", "", profileBegin + "\n", true},
		{"stray end", "", profileEnd + "\n", true},
		{"invalid encoding", "", "\xff", true},
		{"invalid backup", profileBegin + "\n", block, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			before, path := filepath.Join(root, "backup"), filepath.Join(root, "profile")
			original := private + "\n" + tc.before
			require.NoError(t, os.WriteFile(before, []byte(original), 0o600))
			require.NoError(t, os.WriteFile(path, []byte(private+"\n"+tc.after), 0o600))
			change, err := compareBackupFile(t.Context(), "fixture", &pb.SetupResultItem{Key: profileKey("profile")}, &pb.SetupJournalStep{Path: path, BeforeDigest: blockDigest(original)}, before)
			if tc.invalid {
				require.Error(t, err)
				assert.NotContains(t, err.Error(), private)
				require.Nil(t, change)
				return
			}
			require.NoError(t, err)
			assert.Contains(t, change.review.Diff, "-old")
			assert.Contains(t, change.review.Diff, "+new")
			assert.NotContains(t, change.review.Diff, private)
		})
	}
}
