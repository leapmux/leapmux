package development

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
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
	revision, err := cmp.policyRevision(ctx, s.Inputs.Dir)
	if err != nil {
		return "unknown"
	}
	if revision != s.MergePolicyRevision || cmp.result.Base != s.Base || len(s.Checkouts) != len(cmp.result.Checkouts) {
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

type candidateFile struct {
	path                string
	size                int64
	symlink, executable bool
}

func (g gitSpace) candidateFiles(ctx context.Context, candidate string) ([]candidateFile, error) {
	data, err := g.git(ctx, nil, "ls-tree", "-rlz", candidate)
	if err != nil {
		return nil, err
	}
	var files []candidateFile
	remaining := transfer.MaxBytes
	for _, entry := range gitutil.SplitNUL([]byte(data)) {
		header, path, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(header)
		if !ok || !utf8.ValidString(path) || len(fields) != 4 || fields[1] != "blob" || !filepath.IsLocal(path) {
			return nil, errors.New("unsupported submodule or invalid candidate path")
		}
		switch fields[0] {
		case "100644", "100755", "120000":
		default:
			return nil, errors.New("unsupported candidate file mode")
		}
		size, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil || size < 0 || size > remaining {
			return nil, errors.New("candidate exceeds size limit")
		}
		remaining -= size
		files = append(files, candidateFile{path: path, size: size, symlink: fields[0] == "120000", executable: fields[0] == "100755"})
	}
	return files, nil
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
	tmp, removeCapture, err := m.previewStaging(dir, capturePrefix)
	if err != nil {
		return nil, err
	}
	defer removeCapture()
	cmp, err := inspect(ctx, tmp, in, "", true)
	if err != nil {
		return nil, err
	}
	res := &pb.PreviewIntegrationResponse{Base: cmp.result.Base, Inputs: in, Checkouts: cmp.result.Checkouts, ObjectFormat: cmp.format}
	for _, row := range res.Checkouts {
		if in.Committed {
			cmp.describeExclusions(ctx, row)
		}
		if !in.Committed && !in.Working && len(row.Staged)+len(row.Unstaged)+len(row.Untracked) > 0 {
			res.Refusal = fmt.Sprintf("%s has local changes. Choose --committed or --working and explicitly include new files", row.Path)
			return res, checkBudget(res, budget)
		}
	}
	res.MergePolicyRevision, err = cmp.policyRevision(ctx, in.Dir)
	if err != nil {
		return nil, err
	}
	head := res.Base
	for _, input := range cmp.inputs {
		tip := input.tip
		step := &pb.MergeCheck{State: "skipped"}
		if head != "" {
			head, step, err = cmp.merge(ctx, head, tip)
			if err != nil {
				return nil, err
			}
		}
		step.Sources = []string{input.checkout.Path}
		res.Steps = append(res.Steps, step)
	}
	if head == "" {
		return res, checkBudget(res, budget)
	}
	tree, err := cmp.git(ctx, nil, "rev-parse", head+"^{tree}")
	if err != nil {
		return nil, err
	}
	res.Candidate, err = cmp.commit(ctx, tree)
	if err != nil {
		return nil, err
	}
	files, err := cmp.candidateFiles(ctx, res.Candidate)
	if err != nil {
		return nil, err
	}
	manifest := &pb.InspectIntegrationResponse{}
	included := map[string]bool{}
	for _, file := range in.IncludeUntracked {
		included[file] = true
	}
	for _, file := range files {
		reason := "tracked"
		if included[file.path] {
			reason = "explicitly included"
		}
		manifest.Files = append(manifest.Files, &pb.CandidateFile{Path: file.path, Size: file.size, Reason: reason})
	}
	staging, removeStaging, err := m.previewStaging(dir, sealingPrefix)
	if err != nil {
		return nil, err
	}
	defer removeStaging()
	if err = saveManifest(staging, manifest.Files); err != nil {
		return nil, err
	}
	f, err := os.Create(filepath.Join(staging, packName))
	if err != nil {
		return nil, err
	}
	out := &packWriter{file: f}
	err = cmp.pipe(ctx, strings.NewReader(res.Candidate+"\n"), out, "pack-objects", "--revs", "--stdout", "--no-reuse-delta")
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	res.Size = out.size
	res.Id = "s_" + rand.Text()
	res.Expires = m.clock.Now().Add(retention).Unix()
	if err = checkBudget(&pb.InspectIntegrationResponse{Snapshot: res, Freshness: "current"}, budget); err != nil {
		return nil, err
	}
	if freshness(ctx, res) != "current" {
		return nil, fmt.Errorf("%w: inputs changed during capture", ErrRefused)
	}
	if err = save(staging, res); err != nil {
		return nil, err
	}
	return res, publishDirectory(staging, filepath.Join(dir, res.Id))
}

// The candidate and its freshness depend only on the committed tips.
// A failed inspection of excluded local edits cannot invalidate them.
func (c *comparison) describeExclusions(ctx context.Context, row *pb.CheckoutChanges) {
	entry := gitutil.WorktreeEntry{Path: row.Path, Branch: row.Branch}
	capture, err := c.capture(ctx, entry, filepath.Dir(c.objects), nil, false)
	if err == nil && capture.head == row.Head {
		if view, err := c.checkoutChanges(ctx, entry, c.result.Base, capture, nil); err == nil {
			row.Staged, row.Unstaged, row.Untracked = view.Staged, view.Unstaged, view.Untracked
			row.ExcludedUntracked = view.ExcludedUntracked
			return
		}
	}
	row.Error = "local edits were excluded and could not be listed"
}

func sealIncomingPack(dir string) error {
	sealed := filepath.Join(dir, packName)
	if _, err := os.Stat(sealed); errors.Is(err, fs.ErrNotExist) {
		incoming := filepath.Join(dir, incomingPackName)
		file, err := os.OpenFile(incoming, os.O_RDWR, 0)
		if err != nil {
			return err
		}
		if err = errors.Join(file.Sync(), file.Close()); err != nil {
			return err
		}
		if err = atomicfile.RenameNoReplace(incoming, sealed); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	// A crash can leave the pack published while the receipt is still preparing.
	return atomicfile.SyncDirectory(dir)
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
	// The pack header includes the count of all entries, including deltas.
	// index-pack verifies the header before we use the count.
	var header [12]byte
	if _, err = f.ReadAt(header[:], 0); err != nil {
		return err
	}
	objects := int64(binary.BigEndian.Uint32(header[8:]))
	g := gitSpace{dir: filepath.Join(dir, "checkout"), format: run.ObjectFormat}
	// A crash during ready can leave a checkout behind while the job is
	// still preparing. Import into an empty repository on every attempt.
	if err = os.RemoveAll(g.dir); err != nil {
		return err
	}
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
	if roots, err := g.git(ctx, nil, "rev-list", "--parents", "--max-count=1", head); err != nil || roots != head {
		return errors.Join(errors.New("candidate must be a parentless commit"), err)
	}
	var reachable gitObjectCount
	if err = g.pipe(ctx, nil, &reachable, "rev-list", "--objects", "--no-object-names", head); err != nil {
		return err
	}
	if int64(reachable) != objects {
		return errors.New("pack contains objects outside the candidate tree")
	}
	files, err := g.candidateFiles(ctx, head)
	if err != nil {
		return err
	}
	return g.checkoutCandidate(ctx, head, files)
}

func (g gitSpace) checkoutCandidate(ctx context.Context, head string, files []candidateFile) error {
	if _, err := g.git(ctx, nil, "update-ref", "--no-deref", "HEAD", head); err != nil {
		return err
	}
	if _, err := g.git(ctx, nil, "read-tree", head); err != nil {
		return err
	}
	// checkout-index reads the private attribute override. Refuse a platform
	// that cannot represent the snapshot without changing its contents.
	if _, err := g.git(ctx, nil, "checkout-index", "--all"); err != nil {
		return err
	}
	// With core.symlinks=false, Git treats a regular file containing a
	// symlink's destination as clean. Check the filesystem type directly.
	for _, file := range files {
		info, err := os.Lstat(filepath.Join(g.dir, file.path))
		if err != nil {
			return err
		}
		mode := info.Mode()
		if runtime.GOOS != "windows" && mode.IsRegular() && !file.symlink && (mode&0100 != 0) != file.executable {
			return fmt.Errorf("%w: checkout cannot represent executable bit at %q", ErrRefused, file.path)
		}
		if file.symlink && mode&os.ModeSymlink == 0 || !file.symlink && !mode.IsRegular() {
			return fmt.Errorf("%w: checkout cannot represent candidate file type at %q", ErrRefused, file.path)
		}
	}
	var diff bytes.Buffer
	if err := g.pipe(ctx, nil, &diff, "diff", "--no-ext-diff", "--no-textconv", "--name-only", "-z", head, "--"); err != nil {
		return err
	}
	if len(gitutil.SplitNUL(diff.Bytes())) != 0 {
		return errors.New("checkout differs from the captured candidate")
	}
	return nil
}

// rev-list emits one object ID per line when called with --no-object-names.
type gitObjectCount int64

func (n *gitObjectCount) Write(p []byte) (int, error) {
	*n += gitObjectCount(bytes.Count(p, []byte{'\n'}))
	return len(p), nil
}
