package developertools

import (
	"context"
	"debug/buildinfo"
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
)

// An existing LeapMux executable can be supplied by a native package or by a
// separately installed release. Inspect its Go build record without running it.
func externalLeapMux(path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !commandIsExecutable(resolved) {
		return false
	}
	dir, err := inspectParent(resolved)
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

func commandIsExecutable(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	executable, err := exec.LookPath(path)
	if err != nil || !samePath(executable, path) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(executable)
	return err == nil && regularCommand(resolved) && hasCommandExecuteAccess(resolved)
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
func manualLinkRevision(path, parent, source, sourceProof string) string {
	return digestParts("expected-manual-link-v2", path, parent, source, sourceProof)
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
	if err := confirmManualEntry(ctx, step, item); err != nil {
		return err
	}
	if !systemSourceTrusted(step.StableSource) || !systemSourceTrusted(filepath.Dir(step.Path)) {
		return ErrReviewChanged
	}
	return nil
}

func confirmManualEntry(ctx context.Context, step *pb.SetupJournalStep, item *pb.SetupResultItem) error {
	dst, err := openReviewedDirectory(step.Path, step.ParentIdentity)
	if err != nil {
		return errors.Join(ErrReviewChanged, err)
	}
	defer dst.parent.close()
	if manualLinkRevision(step.Path, step.ParentIdentity, step.StableSource, step.SourceRevision) != item.ExpectedRevision {
		return ErrReviewChanged
	}
	source, err := observeCommandSource(ctx, step)
	if err != nil {
		return err
	}
	current, err := observedEntry(ctx, dst.parent.dir, filepath.Base(step.Path), dst.parent.ancestry)
	if err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		if current.missing != "" || !current.mode.IsRegular() || current.identity.object != source.identity.object {
			return errors.New("the expected native hard link is missing")
		}
	} else if !matchesReviewedSymlink(current.link, step.StableSource) {
		return errors.New("the command link does not point to the reviewed CLI")
	}
	return dst.check()
}

func observeCommandSource(ctx context.Context, step *pb.SetupJournalStep) (observedFile, error) {
	source, err := observeRegular(ctx, step.StableSource, false)
	if err != nil {
		return observedFile{}, errors.Join(ErrReviewChanged, err)
	}
	if source.missing != "" || source.commandSourceRevision() != step.SourceRevision {
		return observedFile{}, ErrReviewChanged
	}
	return source, nil
}

type systemDirectoryReview struct {
	writable bool
	readOnly bool
	missing  bool
	volume   string
}

func inspectSystemCommandDirectory(path string, trusted func(string) bool) (systemDirectoryReview, error) {
	var status systemDirectoryReview
	dir, err := inspectParent(path)
	if err != nil {
		return status, err
	}
	defer dir.close()
	status.missing = len(dir.remaining) > 1
	if status.missing && runtime.GOOS != "darwin" {
		return status, errors.New("the reviewed system directory does not exist")
	}
	// For a missing directory, only its nearest existing ancestor can be
	// reviewed. A link gets a separate review after the directory exists.
	if !trusted(dir.dir.Name()) {
		return status, errors.New("the system command directory could be replaced by a less trusted account")
	}
	identity, err := inspectIdentity(dir.dir)
	if err != nil {
		return status, err
	}
	status.volume = filesystemVolume(identity.object)
	status.writable, status.readOnly, err = checkDirectoryWrite(dir.dir)
	return status, err
}
