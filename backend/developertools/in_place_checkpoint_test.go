package developertools

import (
	"strings"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInPlaceCheckpointEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, original, desired, live string
		current, pending, rollback    *pb.SetupWindowsWriteCheckpoint
		match                         *pb.SetupWindowsWriteCheckpoint
	}{
		{name: "pre-write bytes", original: "abcdefgh", desired: "xyz", live: "abcdefgh",
			current: testWriteCheckpoint(0, 8), pending: testWriteCheckpoint(3, 8), match: testWriteCheckpoint(0, 8)},
		{name: "post-write before checkpoint", original: "abcdefgh", desired: "xyz", live: "xyzdefgh",
			current: testWriteCheckpoint(0, 8), pending: testWriteCheckpoint(3, 8), match: testWriteCheckpoint(3, 8)},
		{name: "torn write", original: "abcdefgh", desired: "xyz", live: "xbcdefgh",
			current: testWriteCheckpoint(0, 8), pending: testWriteCheckpoint(3, 8)},
		{name: "competing editor bytes", original: "abcdefgh", desired: "xyz", live: "xyzdefg!",
			current: testWriteCheckpoint(0, 8), pending: testWriteCheckpoint(3, 8)},
		{name: "truncate finished", original: "abcdefgh", desired: "xyz", live: "xyz",
			current: testWriteCheckpoint(3, 8), pending: testWriteCheckpoint(3, 3), match: testWriteCheckpoint(3, 3)},
		{name: "zero-byte truncate", original: "abc", desired: "", live: "",
			current: testWriteCheckpoint(0, 3), pending: testWriteCheckpoint(0, 0), match: testWriteCheckpoint(0, 0)},
		{name: "grow from empty", original: "", desired: "abc", live: "ab",
			current: testWriteCheckpoint(0, 0), pending: testWriteCheckpoint(2, 2), match: testWriteCheckpoint(2, 2)},
		{name: "rollback after incomplete Apply", original: "abcdefgh", desired: "xyz", live: "abzdefgh",
			current: testWriteCheckpoint(0, 8), pending: testWriteCheckpoint(2, 8), rollback: testWriteCheckpoint(3, 8), match: testWriteCheckpoint(2, 8)},
		{name: "rollback re-extends a shortened file", original: "abcdefgh", desired: "xyz", live: "abcdef",
			current: testWriteCheckpoint(0, 3), pending: testWriteCheckpoint(6, 6), rollback: testWriteCheckpoint(3, 3), match: testWriteCheckpoint(6, 6)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			contents := inPlaceContents{original: strings.NewReader(tc.original), desired: strings.NewReader(tc.desired),
				originalSize: int64(len(tc.original)), desiredSize: int64(len(tc.desired))}
			state := &pb.SetupWindowsInPlace{Current: tc.current, Pending: tc.pending, RestoreBaseline: tc.rollback}
			actual, err := matchingInPlaceCheckpoint(t.Context(), strings.NewReader(tc.live), int64(len(tc.live)), contents, state)
			if tc.match == nil {
				require.ErrorIs(t, err, ErrReviewChanged)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.match.DataOffset, actual.DataOffset)
			assert.Equal(t, tc.match.FileSize, actual.FileSize)
		})
	}
}

func testWriteCheckpoint(offset, size int64) *pb.SetupWindowsWriteCheckpoint {
	return &pb.SetupWindowsWriteCheckpoint{DataOffset: offset, FileSize: size}
}

func TestNextInPlaceCheckpoint(t *testing.T) {
	for _, tc := range []struct {
		name       string
		current    *pb.SetupWindowsWriteCheckpoint
		targetSize int64
		want       *pb.SetupWindowsWriteCheckpoint
	}{
		{name: "no mutation for empty content", current: testWriteCheckpoint(0, 0)},
		{name: "write before shrinking", current: testWriteCheckpoint(0, 8), targetSize: 3, want: testWriteCheckpoint(3, 8)},
		{name: "truncate after writing", current: testWriteCheckpoint(3, 8), targetSize: 3, want: testWriteCheckpoint(3, 3)},
		{name: "truncate to zero", current: testWriteCheckpoint(0, 8), want: testWriteCheckpoint(0, 0)},
		{name: "extend by one write", current: testWriteCheckpoint(0, 1), targetSize: 3, want: testWriteCheckpoint(3, 3)},
		{name: "split a large write", current: testWriteCheckpoint(0, 1), targetSize: (4 << 20) + 1, want: testWriteCheckpoint(4<<20, 4<<20)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := nextInPlaceCheckpoint(tc.current, tc.targetSize)
			if tc.want == nil {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tc.want.DataOffset, got.DataOffset)
			assert.Equal(t, tc.want.FileSize, got.FileSize)
		})
	}
}
