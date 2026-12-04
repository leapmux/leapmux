package developertools

import (
	"bytes"
	"context"
	"io"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

type inPlaceContents struct {
	original, desired         io.ReaderAt
	originalSize, desiredSize int64
}

func (c inPlaceContents) expected(state *pb.SetupWindowsInPlace, point *pb.SetupWindowsWriteCheckpoint) (io.Reader, error) {
	if point == nil {
		return nil, ErrReviewChanged
	}
	offset, size := point.DataOffset, point.FileSize
	if offset < 0 || size < offset {
		return nil, ErrReviewChanged
	}
	if state.RestoreBaseline == nil {
		return c.applyRange(0, size, point)
	}
	base := state.RestoreBaseline
	if _, err := c.applyRange(0, base.FileSize, base); err != nil {
		return nil, err
	}
	if offset > c.originalSize || size != max(base.FileSize, offset) &&
		(offset != c.originalSize || size != c.originalSize) {
		return nil, ErrReviewChanged
	}
	prefix := io.NewSectionReader(c.original, 0, offset)
	if offset == size {
		return prefix, nil
	}
	suffix, err := c.applyRange(offset, size, base)
	if err != nil {
		return nil, err
	}
	return io.MultiReader(prefix, suffix), nil
}

func (c inPlaceContents) applyRange(start, end int64, point *pb.SetupWindowsWriteCheckpoint) (io.Reader, error) {
	offset, size := point.DataOffset, point.FileSize
	if start < 0 || end < start || end > size || offset < 0 || offset > min(size, c.desiredSize) ||
		(size != max(c.originalSize, offset) && (offset != c.desiredSize || size != c.desiredSize)) {
		return nil, ErrReviewChanged
	}
	if end <= offset {
		return io.NewSectionReader(c.desired, start, end-start), nil
	}
	if start >= offset {
		return io.NewSectionReader(c.original, start, end-start), nil
	}
	return io.MultiReader(io.NewSectionReader(c.desired, start, offset-start), io.NewSectionReader(c.original, offset, end-offset)), nil
}

func inPlaceCheckpointMatches(ctx context.Context, actual io.ReaderAt, size int64, c inPlaceContents, state *pb.SetupWindowsInPlace, point *pb.SetupWindowsWriteCheckpoint) (bool, error) {
	if point == nil || size != point.FileSize {
		return false, nil
	}
	want, err := c.expected(state, point)
	if err != nil {
		return false, err
	}
	return equalInPlaceContents(ctx, io.NewSectionReader(actual, 0, size), want, size)
}

func equalInPlaceContents(ctx context.Context, left, want io.Reader, size int64) (bool, error) {
	var live, expected [64 << 10]byte
	for remaining := size; remaining > 0; {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		n := min(remaining, int64(len(live)))
		if _, err := io.ReadFull(left, live[:n]); err != nil {
			return false, err
		}
		if _, err := io.ReadFull(want, expected[:n]); err != nil {
			return false, err
		}
		if !bytes.Equal(live[:n], expected[:n]) {
			return false, nil
		}
		remaining -= n
	}
	return true, nil
}

func matchingInPlaceCheckpoint(ctx context.Context, actual io.ReaderAt, size int64, c inPlaceContents, state *pb.SetupWindowsInPlace) (*pb.SetupWindowsWriteCheckpoint, error) {
	for _, point := range []*pb.SetupWindowsWriteCheckpoint{state.Pending, state.Current} {
		match, err := inPlaceCheckpointMatches(ctx, actual, size, c, state, point)
		if err != nil {
			return nil, err
		}
		if match {
			return point, nil
		}
	}
	return nil, ErrReviewChanged
}

func nextInPlaceCheckpoint(current *pb.SetupWindowsWriteCheckpoint, targetSize int64) *pb.SetupWindowsWriteCheckpoint {
	const writeSize = 4 << 20
	if current.DataOffset < targetSize {
		offset := current.DataOffset + min(writeSize, targetSize-current.DataOffset)
		return &pb.SetupWindowsWriteCheckpoint{DataOffset: offset, FileSize: max(current.FileSize, offset)}
	}
	if current.FileSize != targetSize {
		return &pb.SetupWindowsWriteCheckpoint{DataOffset: targetSize, FileSize: targetSize}
	}
	return nil
}
