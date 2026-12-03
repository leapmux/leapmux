package developertools

import (
	"context"
	"debug/buildinfo"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
)

// An existing LeapMux executable can be supplied by a native package or by a
// separately installed release. Inspect its Go build record without running it.
func externalLeapMux(path string) bool {
	dir, err := inspectParent(path)
	if err != nil {
		return false
	}
	defer dir.close()
	if len(dir.remaining) != 1 {
		return false
	}
	file, err := setupfs.OpenEntry(dir.dir, dir.remaining[0], false)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	build, err := buildinfo.Read(file)
	return err == nil && build.Path == "github.com/leapmux/leapmux/cmd/leapmux"
}

func manualLinkCommand(source, dest string) string {
	if runtime.GOOS == "windows" {
		return "New-Item -ItemType HardLink -Path " + quotePowerShell(dest) + " -Target " + quotePowerShell(source) + " -ErrorAction Stop"
	}
	return "sudo ln -s " + quoteSh(source) + " " + quoteSh(dest)
}

// The reviewed ln command writes its source argument verbatim into the
// symlink. Path cleanup would accept a target the command did not create.
func matchesReviewedSymlink(target, source string) bool { return target != "" && target == source }
func manualLinkRevision(path, source, sourceProof string) string {
	return digestParts("expected-manual-link-v1", path, source, sourceProof)
}

func confirmManualLink(ctx context.Context, parent *pb.SetupJournal, item *pb.SetupResultItem) error {
	var step *pb.SetupJournalStep
	for _, st := range parent.Steps {
		if st.ChangeId == item.ChangeId {
			step = st
			break
		}
	}
	if step == nil || step.StableSource == "" || !systemSourceTrusted(step.StableSource) || !systemSourceTrusted(filepath.Dir(step.Path)) {
		return ErrReviewChanged
	}
	return confirmManualEntry(ctx, step, item)
}

func confirmManualEntry(ctx context.Context, step *pb.SetupJournalStep, item *pb.SetupResultItem) error {
	source, err := observeRegular(ctx, step.StableSource, false)
	if err != nil {
		return err
	}
	if source.commandSourceRevision() != step.SourceRevision || manualLinkRevision(step.Path, step.StableSource, step.SourceRevision) != item.ExpectedRevision {
		return ErrReviewChanged
	}
	if runtime.GOOS == "windows" {
		src, e := os.Stat(step.StableSource)
		if e != nil {
			return e
		}
		dst, e := os.Lstat(step.Path)
		if e != nil {
			return e
		}
		if !dst.Mode().IsRegular() || !os.SameFile(src, dst) {
			return errors.New("the expected native hard link is missing")
		}
		return nil
	}
	current, err := observeCommand(ctx, step.Path)
	if err != nil {
		return err
	}
	if !matchesReviewedSymlink(current.link, step.StableSource) {
		return errors.New("the command link does not point to the reviewed CLI")
	}
	return nil
}

func writableSystemDirectory(path string) (writable, readOnly bool, err error) {
	dir, err := inspectParent(path)
	if err != nil {
		return false, false, err
	}
	defer dir.close()
	if len(dir.remaining) > 1 {
		return false, false, errors.New("the reviewed system directory does not exist")
	}
	if !systemSourceTrusted(filepath.Dir(path)) {
		return false, false, errors.New("the system command directory could be replaced by a less trusted account")
	}
	return checkDirectoryWrite(dir.dir)
}

func packageLocation(path string) bool {
	p := strings.ToLower(filepath.ToSlash(path))
	return strings.Contains(p, "/cellar/") || strings.HasPrefix(p, "/nix/store/") || strings.Contains(p, "/windowsapps/")
}
