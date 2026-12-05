package developertools

import (
	"bytes"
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

func TestOrderedInPlaceRangeEvidence(t *testing.T) {
	const sector = 512
	oldBlock := bytes.Repeat([]byte{'o'}, sector)
	newBlock := bytes.Repeat([]byte{'n'}, sector)
	original, desired := bytes.Repeat(oldBlock, 4), bytes.Repeat(newBlock, 4)
	blocks := func(a, b, c, d []byte) []byte { return bytes.Join([][]byte{a, b, c, d}, nil) }
	contents := inPlaceContents{original: bytes.NewReader(original), desired: bytes.NewReader(desired), originalSize: int64(len(original)), desiredSize: int64(len(desired))}
	state := &pb.SetupWindowsInPlace{
		Current: &pb.SetupWindowsWriteCheckpoint{FileSize: int64(len(original))},
		Pending: &pb.SetupWindowsWriteCheckpoint{DataOffset: 3 * sector, FileSize: int64(len(original)), WriteQuantum: sector},
	}
	t.Run("ordered prefix", func(t *testing.T) {
		live := blocks(newBlock, newBlock, oldBlock, oldBlock)
		checkpoint, err := matchingInPlaceCheckpoint(t.Context(), bytes.NewReader(live), int64(len(live)), contents, state)
		require.NoError(t, err)
		require.EqualValues(t, 2*sector, checkpoint.DataOffset)
	})
	for _, tc := range []struct {
		name string
		live []byte
	}{
		{"out of order", blocks(newBlock, oldBlock, newBlock, oldBlock)},
		{"outside intended range", blocks(newBlock, newBlock, oldBlock, newBlock)},
		{"torn sector", blocks(newBlock, append(bytes.Clone(newBlock[:sector/2]), oldBlock[sector/2:]...), oldBlock, oldBlock)},
		{"unknown bytes", append([]byte{'?'}, original[1:]...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := matchingInPlaceCheckpoint(t.Context(), bytes.NewReader(tc.live), int64(len(tc.live)), contents, state)
			require.ErrorIs(t, err, ErrReviewChanged)
		})
	}
	t.Run("grew by several sectors", func(t *testing.T) {
		contents.originalSize = sector - 1
		state := &pb.SetupWindowsInPlace{
			Current: &pb.SetupWindowsWriteCheckpoint{FileSize: sector - 1},
			Pending: &pb.SetupWindowsWriteCheckpoint{DataOffset: 4 * sector, FileSize: 4 * sector, WriteQuantum: sector},
		}
		live := desired[:2*sector]
		checkpoint, err := matchingInPlaceCheckpoint(t.Context(), bytes.NewReader(live), int64(len(live)), contents, state)
		require.NoError(t, err)
		require.EqualValues(t, len(live), checkpoint.DataOffset)
		live = desired[:2*sector+1]
		_, err = matchingInPlaceCheckpoint(t.Context(), bytes.NewReader(live), int64(len(live)), contents, state)
		require.ErrorIs(t, err, ErrReviewChanged)
	})
}
