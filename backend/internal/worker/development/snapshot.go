package development

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/transfer"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/atomicfile"
	"google.golang.org/protobuf/proto"
)

func freshness(ctx context.Context, s *pb.PreviewIntegrationResponse) string {
	tmp, err := os.MkdirTemp("", "leapmux-check-*")
	if err != nil {
		return "unknown"
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	cmp, err := inspect(ctx, tmp, s.Inputs, "", true)
	if err != nil {
		return "unknown"
	}
	if cmp.result.Base != s.Base || len(s.Checkouts) != len(cmp.result.Checkouts) {
		return "stale"
	}
	for i, row := range s.Checkouts {
		current := cmp.result.Checkouts[i]
		if s.Inputs.Committed {
			if row.Path != current.Path || row.Branch != current.Branch || row.Head != current.Head {
				return "stale"
			}
		} else if !proto.Equal(row, current) {
			return "stale"
		}
	}
	return "current"
}

func (g gitSpace) manifest(ctx context.Context, candidate string, inputs *pb.WorktreeInputs) (*pb.InspectIntegrationResponse, error) {
	data, err := g.git(ctx, nil, "ls-tree", "-rlz", candidate)
	if err != nil {
		return nil, err
	}
	manifest := &pb.InspectIntegrationResponse{}
	include := map[string]bool{}
	for _, file := range inputs.IncludeUntracked {
		include[file] = true
	}
	remaining := transfer.MaxBytes
	for _, entry := range gitutil.SplitNUL([]byte(data)) {
		header, path, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(header)
		if !ok || !utf8.ValidString(path) || len(fields) != 4 || fields[1] != "blob" || !filepath.IsLocal(path) {
			return nil, errors.New("unsupported submodule or invalid candidate path")
		}
		size, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil || size < 0 || size > remaining {
			return nil, errors.New("candidate exceeds size limit")
		}
		remaining -= size
		reason := "tracked"
		if include[path] {
			reason = "explicitly included"
		}
		manifest.Files = append(manifest.Files, &pb.CandidateFile{Path: path, Size: size, Reason: reason})
	}
	return manifest, nil
}

type packWriter struct {
	file *os.File
	size int64
}

func (w *packWriter) Write(b []byte) (int, error) {
	if int64(len(b)) > transfer.MaxBytes-w.size {
		return 0, errors.New("candidate pack too large")
	}
	n, err := w.file.Write(b)
	w.size += int64(n)
	return n, err
}

func (m *Manager) PreviewIntegration(ctx context.Context, c channel.Caller, r *pb.PreviewIntegrationRequest, budget int64) (*pb.PreviewIntegrationResponse, error) {
	in := r.Inputs
	if in == nil || in.Base == "" || len(in.Selectors) == 0 || in.Committed && in.Working || !in.Working && len(in.IncludeUntracked) > 0 {
		return nil, errors.New("provide base, ordered worktrees and one input mode")
	}
	dir, err := m.storage(c)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(dir, "capture-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	cmp, err := inspect(ctx, tmp, in, "", true)
	if err != nil {
		return nil, err
	}
	res := &pb.PreviewIntegrationResponse{Base: cmp.result.Base, Inputs: in, Checkouts: cmp.result.Checkouts, ObjectFormat: cmp.format}
	for _, row := range res.Checkouts {
		if !in.Committed && !in.Working && len(row.Staged)+len(row.Unstaged)+len(row.Untracked) > 0 {
			res.Refusal = fmt.Sprintf("%s has local changes. Choose --committed or --working and explicitly include new files", row.Path)
			return res, nil
		}
	}
	head := res.Base
	for i, tip := range cmp.tips {
		step := &pb.MergeCheck{State: "skipped"}
		if head != "" {
			head, step, err = cmp.merge(ctx, head, tip)
			if err != nil {
				return nil, err
			}
		}
		step.Sources = []string{res.Checkouts[i].Path}
		res.Steps = append(res.Steps, step)
	}
	if head == "" {
		return res, nil
	}
	tree, err := cmp.git(ctx, nil, "rev-parse", head+"^{tree}")
	if err != nil {
		return nil, err
	}
	res.Candidate, err = cmp.commit(ctx, tree)
	if err != nil {
		return nil, err
	}
	manifest, err := cmp.manifest(ctx, res.Candidate, in)
	if err != nil {
		return nil, err
	}
	staging, err := os.MkdirTemp(dir, "sealing-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if err = os.Mkdir(filepath.Join(staging, "manifest"), 0700); err != nil {
		return nil, err
	}
	if err = save(filepath.Join(staging, "manifest"), manifest); err != nil {
		return nil, err
	}
	f, err := os.Create(filepath.Join(staging, packName))
	if err != nil {
		return nil, err
	}
	out := &packWriter{file: f}
	err = cmp.pipe(ctx, strings.NewReader(res.Candidate+"\n"), out, "pack-objects", "--revs", "--stdout", "--no-reuse-delta")
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	res.Size = out.size
	res.Id = "s_" + rand.Text()
	res.Expires = m.clock.Now().Add(retention).Unix()
	if proto.Size(res)+128 > int(budget) {
		return nil, errors.New("snapshot metadata exceeds channel budget")
	}
	if freshness(ctx, res) != "current" {
		return nil, fmt.Errorf("%w: inputs changed during capture", ErrRefused)
	}
	if err = save(staging, res); err != nil {
		return nil, err
	}
	return res, atomicfile.RenameNoReplace(staging, filepath.Join(dir, res.Id))
}

func materialize(ctx context.Context, dir string, run *pb.VerificationRun) error {
	f, err := os.Open(filepath.Join(dir, packName))
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	stat, err := f.Stat()
	if err != nil {
		return err
	}
	if stat.Size() != run.Size {
		return io.ErrUnexpectedEOF
	}
	g := gitSpace{dir: filepath.Join(dir, "checkout"), format: run.ObjectFormat}
	if err = g.init(ctx); err != nil {
		return err
	}
	if _, err = g.git(ctx, f, "index-pack", "--stdin", "--strict"); err != nil {
		return err
	}
	head := run.Candidate
	if _, err = g.git(ctx, nil, "fsck", "--no-reflogs", "--strict", head); err != nil {
		return err
	}
	if _, err = g.manifest(ctx, head, &pb.WorktreeInputs{}); err != nil {
		return err
	}
	if _, err = g.git(ctx, nil, "update-ref", "--no-deref", "HEAD", head); err != nil {
		return err
	}
	if _, err = g.git(ctx, nil, "read-tree", head); err != nil {
		return err
	}
	// checkout-index reads the private attribute override. Refuse a platform
	// that cannot represent the snapshot without changing its contents.
	if _, err = g.git(ctx, nil, "checkout-index", "--all"); err != nil {
		return err
	}
	var diff bytes.Buffer
	if err = g.pipe(ctx, nil, &diff, "diff", "--no-ext-diff", "--no-textconv", "--name-only", "-z", head, "--"); err != nil {
		return err
	}
	if len(gitutil.SplitNUL(diff.Bytes())) != 0 {
		return errors.New("checkout differs from the captured candidate")
	}
	return nil
}
