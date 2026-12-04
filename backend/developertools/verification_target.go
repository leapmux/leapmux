package developertools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
)

type shellVerification struct {
	profile           *shellProfile
	revision          string
	publishedRevision string
	winners           map[string]string
	path              []string
	extensions        []string
	executable        verificationExecutable
	inputs            []verificationProbeInput
}

type verificationProbeInput struct {
	path       string
	revision   string
	executable bool
}

func (v shellVerification) recheck(ctx context.Context) error {
	observations := &inventory{}
	for _, input := range v.inputs {
		var current string
		var err error
		if input.executable {
			var executable verificationExecutable
			executable, err = executableEvidence(ctx, observations, input.path)
			current = executable.revision
		} else {
			var file verificationInputEvidence
			file, err = verificationFileEvidence(ctx, input.path, nil, nil)
			current = file.observed
		}
		if err != nil || current != input.revision {
			return errors.Join(ErrReviewChanged, err)
		}
	}
	return ctx.Err()
}

func (h *Host) verificationTarget(ctx context.Context, scan *inventory, id string, projected map[string]*pb.SetupJournalStep) (shellVerification, error) {
	return h.shellEvidence(ctx, scan, id, projected, nil)
}

func (h *Host) shellEvidence(ctx context.Context, scan *inventory, id string, projected map[string]*pb.SetupJournalStep, journal *pb.SetupJournal) (shellVerification, error) {
	published := journal != nil
	var p *shellProfile
	if f := scan.files[id]; f != nil {
		p = f.shell
	}
	if p == nil {
		i := slices.IndexFunc(scan.profiles, func(p shellProfile) bool { return p.installation.ProfileId == id })
		if i < 0 {
			return shellVerification{}, errors.New("no shell installation matches this verification")
		}
		p = &scan.profiles[i]
	}
	inst := p.installation
	target := shellVerification{profile: p, winners: map[string]string{}, path: append([]string{}, scan.path.directories...), extensions: scan.path.extensions}
	parts := []string{"shell-verification-v2", scan.account.destinationID(), inst.ProfileId, inst.Executable, inst.Edition,
		inst.ProfileScope, inst.InteractiveProfile, p.contextRevision, strings.Join(target.path, string(os.PathListSeparator)), strings.Join(target.extensions, ";")}
	exe, err := executableEvidence(ctx, scan, inst.Executable)
	if err != nil {
		return target, err
	}
	target.executable = exe
	target.inputs = append(target.inputs, verificationProbeInput{path: inst.Executable, revision: exe.revision, executable: true})
	parts = append(parts, exe.revision)
	var publishedParts []string
	if published {
		publishedParts = slices.Clone(parts)
	}
	addEvidence := func(pathParts []string, input verificationInputEvidence) {
		parts = append(parts, pathParts...)
		parts = append(parts, input.projected)
		if published {
			publishedParts = append(publishedParts, pathParts...)
			publishedParts = append(publishedParts, input.observed)
		}
	}
	var startupAndScripts []string
	if inst.Shell == pb.SetupShell_SETUP_SHELL_ZSH && p.confirmedProfile == nil && filepath.IsAbs(inst.InteractiveProfile) {
		startupAndScripts = append(startupAndScripts, filepath.Join(filepath.Dir(inst.InteractiveProfile), ".zshenv"))
	}
	for _, row := range scan.reply.Resources {
		f := scan.files[row.Id]
		if f == nil || f.shell == nil {
			continue
		}
		matches := f.shell.installation.Shell == inst.Shell && sameDirectory(filepath.Dir(row.Path), p.scriptDir)
		if len(f.profiles) > 0 {
			matches = slices.ContainsFunc(f.profiles, func(linked *shellProfile) bool { return linked.installation.ProfileId == inst.ProfileId })
		}
		if matches {
			startupAndScripts = append(startupAndScripts, row.Path)
			if len(f.profiles) > 0 && p.installation.InteractiveProfile != row.Path {
				startupAndScripts = append(startupAndScripts, p.installation.InteractiveProfile)
			}
		}
	}
	if p.loginFile != "" && !slices.Contains(startupAndScripts, p.loginFile) {
		startupAndScripts = append(startupAndScripts, p.loginFile)
	}
	slices.Sort(startupAndScripts)
	for _, path := range slices.Compact(startupAndScripts) {
		evidence, err := verificationFileEvidence(ctx, path, projected[path], journal)
		if err != nil {
			return target, err
		}
		if published && h.afterVerificationObservation != nil {
			h.afterVerificationObservation(path)
		}
		addEvidence([]string{path}, evidence)
		if evidence.observed != "" {
			target.inputs = append(target.inputs, verificationProbeInput{path: path, revision: evidence.observed})
		}
	}
	var projectedCommands []*pb.SetupJournalStep
	for _, step := range projected {
		if step.StableSource != "" {
			projectedCommands = append(projectedCommands, step)
		}
	}
	for _, name := range []string{"leapmux", "lmx"} {
		var command *pb.SetupJournalStep
		winner := scan.path.winningCommand(name, target.path, func(path string) bool {
			for _, step := range projectedCommands {
				if sameCommandEntry(path, step.Path) {
					command = step
					return true
				}
			}
			return false
		})
		if winner == "" && !scan.path.precedenceKnown {
			for _, directory := range scan.directories {
				candidate := joinUnder(directory.path, commandFilename(name))
				if candidate == "" {
					continue
				}
				for _, step := range projectedCommands {
					if sameCommandEntry(candidate, step.Path) {
						winner, command = candidate, step
						break
					}
				}
				if winner != "" {
					break
				}
				id := digestParts("command", directory.kind.String(), name)
				if f := scan.files[id]; f != nil && f.observed && f.managed.GetInstalledObjectId() == f.file.identity.object &&
					f.file.identity.object != "" && commandIsExecutable(candidate) {
					winner = candidate
					break
				}
			}
		}
		target.winners[name] = winner
		evidence, err := verificationCommandEvidence(ctx, scan, winner, command, journal)
		if err != nil {
			return target, err
		}
		addEvidence([]string{name, winner}, evidence)
		if winner != "" && evidence.observed != "" {
			target.inputs = append(target.inputs, verificationProbeInput{path: winner, revision: evidence.observed, executable: true})
		}
	}
	target.revision = digestParts(parts...)
	if published {
		target.publishedRevision = digestParts(publishedParts...)
	}
	return target, nil
}

type verificationInputEvidence struct {
	projected string
	observed  string
}

func verificationFileEvidence(ctx context.Context, path string, step *pb.SetupJournalStep, journal *pb.SetupJournal) (verificationInputEvidence, error) {
	var input verificationInputEvidence
	if step != nil {
		input.projected = digestParts("projected-file", step.ChangeId, step.ExpectedDigest)
		if journal == nil {
			return input, nil
		}
	}
	observation, err := observeRegular(ctx, path, false)
	if err != nil {
		return input, err
	}
	if step != nil && !committedFileMatches(path, observation, journal, step) {
		return input, ErrReviewChanged
	}
	if observation.missing != "" {
		// Verification observes what the shell can load at this exact path.
		// Creating a parent of an absent script does not change that input.
		input.observed = digestParts("absent-shell-input", path)
	} else {
		input.observed = observation.revision()
	}
	if step == nil {
		input.projected = input.observed
	}
	return input, nil
}

func verificationCommandEvidence(ctx context.Context, scan *inventory, path string, step *pb.SetupJournalStep, journal *pb.SetupJournal) (verificationInputEvidence, error) {
	var input verificationInputEvidence
	if path == "" {
		return input, nil
	}
	if step == nil || step.StableSource == "" {
		current, err := executableEvidence(ctx, scan, path)
		return verificationInputEvidence{projected: current.revision, observed: current.revision}, err
	}
	input.projected = digestParts("projected-command", step.ChangeId, step.SourceRevision)
	if journal == nil {
		return input, nil
	}
	current, err := executableEvidence(ctx, scan, path)
	if err != nil || !committedFileMatches(path, current.entry, journal, step) {
		return input, ErrReviewChanged
	}
	source, err := scan.executable(ctx, step.StableSource)
	if err != nil || source.commandSourceRevision() != step.SourceRevision {
		return input, ErrReviewChanged
	}
	input.observed = current.revision
	return input, nil
}

func projectFile(projected map[string]*pb.SetupJournalStep, step *pb.SetupJournalStep) {
	projected[step.Path] = step
	for _, path := range step.ProfilePaths {
		projected[path.Path] = step
	}
}

// Record a receipt revision only when every projected input matches the
// reviewed postcondition. Capture the published object IDs at this point.
func (h *Host) finalizeVerificationEvidence(ctx context.Context, s journalStore, j *pb.SetupJournal) {
	projected := make(map[string]*pb.SetupJournalStep)
	steps := make(map[string]*pb.SetupJournalStep)
	for _, step := range j.Steps {
		steps[step.ChangeId] = step
	}
	hasVerification := false
	for _, item := range j.Receipt.Items {
		step := steps[item.ChangeId]
		if step == nil {
			continue
		}
		if writesSetupFile(step, item.Action) {
			projectFile(projected, step)
		}
		hasVerification = hasVerification || item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_VERIFY &&
			item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_APPLIED && step.GetVerificationProjection() != ""
	}
	if !hasVerification {
		return
	}
	state, err := readAccountState(s.account)
	var scan *inventory
	if err == nil {
		scan, err = h.newInventory(ctx, s.account, state)
	}
	for _, item := range j.Receipt.Items {
		if item.NextAction != pb.SetupRecovery_SETUP_RECOVERY_VERIFY || item.Outcome != pb.SetupOutcome_SETUP_OUTCOME_APPLIED {
			continue
		}
		pin := steps[item.ChangeId].GetVerificationProjection()
		if err == nil && pin != "" {
			actual, e := h.shellEvidence(ctx, scan, item.ResourceId, projected, j)
			if e == nil && actual.revision == pin {
				item.ExpectedRevision = actual.publishedRevision
				continue
			}
		}
		item.ExpectedRevision = ""
		item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
	}
}

type verificationExecutable struct {
	entry    observedFile
	object   fileIdentity
	resolved string
	revision string
}

// Bind both the directory entry selected by PATH and its executable target.
func executableEvidence(ctx context.Context, scan *inventory, path string) (verificationExecutable, error) {
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return verificationExecutable{}, err
	}
	lexicalPath := filepath.Join(parent, filepath.Base(path))
	resolved, err := filepath.EvalSymlinks(lexicalPath)
	if err != nil {
		return verificationExecutable{}, err
	}
	entry, err := observeVerificationEntry(ctx, lexicalPath)
	if err != nil || entry.missing != "" {
		return verificationExecutable{}, ErrReviewChanged
	}
	object, err := scan.executable(ctx, resolved)
	if err != nil || object.missing != "" {
		return verificationExecutable{}, ErrReviewChanged
	}
	current, err := filepath.EvalSymlinks(path)
	if err != nil || current != resolved {
		return verificationExecutable{}, ErrReviewChanged
	}
	return verificationExecutable{
		entry: entry, object: object.identity, resolved: resolved,
		revision: digestParts(lexicalPath, entry.revision(), resolved, object.revision()),
	}, nil
}

func tabDirectory(getenv func(string) string) string {
	cli := getenv("LEAPMUX_CONTROL_CLI")
	if filepath.IsAbs(cli) {
		return filepath.Dir(cli)
	}
	return ""
}

// Installation and profile paths may contain shell metacharacters. A probe
// receives the account-specific values only as environment data.
func (v shellVerification) probeEnv(h *Host, a Account, name, marker string) []string {
	env := make([]string, 0)
	for _, pair := range os.Environ() {
		k, _, _ := strings.Cut(pair, "=")
		if strings.EqualFold(k, "PATH") || strings.EqualFold(k, "PATHEXT") || k == "HOME" || k == "USERPROFILE" || strings.HasPrefix(k, "LEAPMUX_CONTROL_") || strings.HasPrefix(k, "LEAPMUX_SETUP_CHECK_") {
			continue
		}
		env = append(env, pair)
	}
	path, extensions := v.path, v.extensions
	if path == nil {
		search := h.searchPath(a)
		path, extensions = search.directories, search.extensions
	}
	if extensions != nil {
		env = append(env, "PATHEXT="+strings.ToUpper(strings.Join(extensions, ";")))
	}
	return append(env, "HOME="+a.Home, "USERPROFILE="+a.Home, "PATH="+strings.Join(path, string(os.PathListSeparator)), "LEAPMUX_SETUP_CHECK_NAME="+name, "LEAPMUX_SETUP_CHECK_EXE="+v.winners[name], "LEAPMUX_SETUP_CHECK_MARK="+marker)
}

func (s *inventory) executable(ctx context.Context, path string) (observedFile, error) {
	if o, ok := s.executables[path]; ok {
		return o, nil
	}
	o, err := observeRegular(ctx, path, false)
	if err != nil {
		return o, err
	}
	if s.executables == nil {
		s.executables = make(map[string]observedFile)
	}
	s.executables[path] = o
	return o, nil
}

func observedExecutableID(path string) (string, error) {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	p, err := inspectParent(path)
	if err != nil {
		return "", err
	}
	defer p.close()
	if len(p.remaining) != 1 {
		return "", os.ErrNotExist
	}
	f, err := setupfs.OpenEntry(p.dir, p.remaining[0], false)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("the selected shell is not a regular executable")
	}
	id, err := inspectIdentity(f)
	return id.object, err
}
