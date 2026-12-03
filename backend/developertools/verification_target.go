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
	profile  *shellProfile
	revision string
	winners  map[string]string
}

func (h *Host) verificationTarget(ctx context.Context, scan *inventory, id string, projected map[string]*pb.SetupJournalStep) (shellVerification, error) {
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
	target := shellVerification{profile: p, winners: map[string]string{}}
	parts := []string{"shell-verification-v1", scan.account.destinationID(), inst.ProfileId, inst.Executable, inst.ProfileScope}
	// Resolve the executable's identity without running it. Launch only after
	// a separately admitted verification with the same revision.
	exeID, err := observedExecutableID(inst.Executable)
	if err != nil {
		return target, err
	}
	parts = append(parts, exeID)
	for _, r := range scan.reply.Resources {
		f := scan.files[r.Id]
		if f == nil || f.shell == nil {
			continue
		}
		matches := samePath(f.shell.installation.Executable, inst.Executable) && f.shell.installation.ProfileScope == inst.ProfileScope
		if len(f.profiles) > 0 {
			matches = slices.ContainsFunc(f.profiles, func(linked *shellProfile) bool { return linked.installation.ProfileId == inst.ProfileId })
		} else if !matches && f.shell.installation.Shell == inst.Shell {
			matches = sameDirectory(filepath.Dir(r.Path), p.scriptDir)
		}
		if !matches {
			continue
		}
		digest := f.file.digest
		if planned := projected[r.Path]; planned != nil {
			digest = planned.ExpectedDigest
		}
		parts = append(parts, r.Path, digest)
	}
	dirs := commandSearchPath(h.config.Getenv, tabDirectory(h.config.Getenv))
	for _, name := range []string{"leapmux", "lmx"} {
		winner := winningCommand(name, dirs)
		for _, dir := range dirs {
			candidate := filepath.Join(dir, commandFilename(name))
			if step := projected[candidate]; step != nil && step.StableSource != "" {
				winner = candidate
				break
			}
			if sameDirectory(filepath.Dir(winner), dir) {
				break
			}
		}
		target.winners[name] = winner
		digest := ""
		if winner != "" {
			if step := projected[winner]; step != nil && step.StableSource != "" {
				digest = step.ManagedAfter.GetInstalledDigest()
			} else {
				resolved, err := filepath.EvalSymlinks(winner)
				if err != nil {
					return target, err
				}
				o, err := scan.executable(ctx, resolved)
				if err != nil {
					return target, err
				}
				digest = o.digest
			}
		}
		parts = append(parts, name, winner, digest)
	}
	target.revision = digestParts(parts...)
	return target, nil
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
		if k == "PATH" || k == "HOME" || k == "USERPROFILE" || strings.HasPrefix(k, "LEAPMUX_CONTROL_") || strings.HasPrefix(k, "LEAPMUX_SETUP_CHECK_") {
			continue
		}
		env = append(env, pair)
	}
	return append(env, "HOME="+a.Home, "USERPROFILE="+a.Home, "PATH="+strings.Join(commandSearchPath(h.config.Getenv, tabDirectory(h.config.Getenv)), string(os.PathListSeparator)), "LEAPMUX_SETUP_CHECK_NAME="+name, "LEAPMUX_SETUP_CHECK_EXE="+v.winners[name], "LEAPMUX_SETUP_CHECK_MARK="+marker)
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
