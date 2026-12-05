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
	point, err := orderedInPlacePrefix(ctx, actual, size, c, state)
	if err != nil {
		return nil, err
	}
	match, err := inPlaceCheckpointMatches(ctx, actual, size, c, state, point)
	if err != nil {
		return nil, err
	}
	if !match {
		return nil, ErrReviewChanged
	}
	return point, nil
}

// A single ordered range can leave only a contiguous prefix of completed
// sector writes. Bytes outside the range are checked by the full matcher.
func orderedInPlacePrefix(ctx context.Context, actual io.ReaderAt, size int64, c inPlaceContents, state *pb.SetupWindowsInPlace) (*pb.SetupWindowsWriteCheckpoint, error) {
	before, pending := state.Current, state.Pending
	q := int64(pending.GetWriteQuantum())
	if !validInPlaceQuantum(q) || before == nil || pending.DataOffset <= before.DataOffset ||
		pending.DataOffset-before.DataOffset > inPlaceWriteRange || size < before.FileSize || size > pending.FileSize ||
		pending.FileSize != max(before.FileSize, pending.DataOffset) {
		return nil, nil
	}
	if size > before.FileSize {
		if size < pending.DataOffset && size%q != 0 {
			return nil, nil
		}
		return &pb.SetupWindowsWriteCheckpoint{DataOffset: size, FileSize: size}, nil
	}
	begin, end := before.DataOffset, min(size, pending.DataOffset)
	var previous io.Reader
	target := c.desired
	if state.RestoreBaseline != nil {
		var err error
		previous, err = c.applyRange(begin, end, state.RestoreBaseline)
		if err != nil {
			return nil, err
		}
		target = c.original
	} else {
		previous = io.NewSectionReader(c.original, begin, end-begin)
	}
	buf := make([]byte, 3*int(q))
	live, old, next := buf[:q], buf[q:2*q], buf[2*q:]
	prefix := begin
	for offset := begin; offset < end; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		boundary := nextInPlaceWriteOffset(offset, pending.DataOffset, q)
		n := min(end, boundary) - offset
		if _, err := io.ReadFull(io.NewSectionReader(actual, offset, n), live[:n]); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(previous, old[:n]); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(io.NewSectionReader(target, offset, n), next[:n]); err != nil {
			return nil, err
		}
		if prefix == offset && offset+n == boundary && bytes.Equal(live[:n], next[:n]) {
			prefix = boundary
		} else if !bytes.Equal(live[:n], old[:n]) {
			return nil, nil
		}
		offset += n
	}
	return &pb.SetupWindowsWriteCheckpoint{DataOffset: prefix, FileSize: size}, nil
}

const inPlaceWriteRange = 4 << 20

func validInPlaceQuantum(q int64) bool {
	return q >= 512 && q <= 64<<10 && q&(q-1) == 0
}

func nextInPlaceWriteOffset(offset, end, quantum int64) int64 {
	if quantum == 0 {
		return end
	}
	return offset + min(end-offset, quantum-offset%quantum)
}

func nextInPlaceCheckpoint(current *pb.SetupWindowsWriteCheckpoint, targetSize int64) *pb.SetupWindowsWriteCheckpoint {
	if current.DataOffset < targetSize {
		offset := current.DataOffset + min(inPlaceWriteRange, targetSize-current.DataOffset)
		return &pb.SetupWindowsWriteCheckpoint{DataOffset: offset, FileSize: max(current.FileSize, offset)}
	}
	if current.FileSize != targetSize {
		return &pb.SetupWindowsWriteCheckpoint{DataOffset: targetSize, FileSize: targetSize}
	}
	return nil
}
