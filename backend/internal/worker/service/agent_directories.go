package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/validate"
)

const maxAdditionalDirs = 32

type agentDirectories struct {
	guards         *directoryGuards
	WorkingDir     string
	AdditionalDirs []string
	ScratchID      string
	Selection      agentDirectorySelection
}

// A saved launch selection records the resolved path. Startup holds live guards separately.
type launchDirectorySelection struct {
	Path string
}

func captureLaunchDirectory(path string) (launchDirectorySelection, error) {
	return (*directoryGuards)(nil).captureLaunchDirectory(path)
}

func (g *directoryGuards) captureLaunchDirectory(path string) (launchDirectorySelection, error) {
	canonical, err := g.hold(path)
	if err != nil {
		return launchDirectorySelection{}, err
	}
	canonical, err = validate.ResolveLiteralPath(canonical, "")
	if err != nil {
		return launchDirectorySelection{}, err
	}
	_, err = verifyWorktreeDirectory(canonical)
	if err != nil {
		return launchDirectorySelection{}, err
	}
	return launchDirectorySelection{Path: canonical}, nil
}

func (selected launchDirectorySelection) verify(path string) error {
	current, err := captureLaunchDirectory(path)
	if err != nil {
		return fmt.Errorf("the selected launch directory changed: %w", err)
	}
	if selected.Path != current.Path {
		return fmt.Errorf("the selected launch directory changed: %s", path)
	}
	return nil
}

type agentDirectorySelection struct {
	Primary    *launchDirectorySelection  `json:",omitempty"`
	Additional []launchDirectorySelection `json:",omitempty"`
}

func (selection agentDirectorySelection) verify(primary string, additional []string) error {
	if selection.Primary != nil {
		if err := selection.Primary.verify(primary); err != nil {
			return err
		}
	}
	if len(selection.Additional) != len(additional) {
		return errors.New("the selected additional agent directories changed")
	}
	for i, selected := range selection.Additional {
		if err := selected.verify(additional[i]); err != nil {
			return err
		}
	}
	return nil
}

func decodeAdditionalDirs(raw string) ([]string, error) {
	var paths []string
	if err := json.Unmarshal([]byte(raw), &paths); err != nil || paths == nil || len(paths) > maxAdditionalDirs {
		return nil, errors.New("invalid stored agent directory list")
	}
	for _, path := range paths {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.IndexByte(path, 0) >= 0 {
			return nil, errors.New("invalid stored agent directory")
		}
	}
	return paths, nil
}

func storedAgentDirectories(row db.Agent) (agentDirectories, error) {
	dirs, err := decodeAdditionalDirs(row.AdditionalDirs)
	if err != nil {
		return agentDirectories{}, err
	}
	return agentDirectories{WorkingDir: row.WorkingDir, AdditionalDirs: dirs, ScratchID: row.ScratchID}, nil
}

func validateAdditionalDirs(primary launchDirectorySelection, dirs []string) ([]launchDirectorySelection, error) {
	return (*directoryGuards)(nil).validateAdditionalDirs(primary, dirs)
}

func (g *directoryGuards) validateAdditionalDirs(primary launchDirectorySelection, dirs []string) ([]launchDirectorySelection, error) {
	if len(dirs) > maxAdditionalDirs {
		return nil, fmt.Errorf("choose at most %d additional directories", maxAdditionalDirs)
	}
	if len(dirs) == 0 {
		return nil, nil
	}
	selected := make([]launchDirectorySelection, 0, len(dirs))
	for _, dir := range dirs {
		literal, err := validate.ResolveLiteralPath(dir, "")
		if err != nil {
			return nil, err
		}
		root, err := g.captureLaunchDirectory(literal)
		if err != nil {
			return nil, err
		}
		f, err := os.Open(root.Path) //nolint:forbidigo // captureLaunchDirectory accepted only a directory.
		if err != nil {
			return nil, err
		}
		_ = f.Close()
		matches := func(prior launchDirectorySelection) bool {
			return root.Path == prior.Path
		}
		if matches(primary) || slices.ContainsFunc(selected, matches) {
			return nil, fmt.Errorf("directory selected more than once: %s", dir)
		}
		selected = append(selected, root)
	}
	return selected, nil
}

func (dirs agentDirectories) checkPlannedPrimary(plannedDir string) error {
	if err := dirs.Selection.verify(dirs.WorkingDir, dirs.AdditionalDirs); err != nil {
		return err
	}
	if len(dirs.AdditionalDirs) == 0 {
		return nil
	}
	planned, err := nativeDirectory(plannedDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if slices.Contains(dirs.AdditionalDirs, planned) {
		return errors.New("an additional agent directory overlaps the planned working directory")
	}
	return nil
}

func (svc *Service) resolveAgentDirectories(ctx context.Context, caller channel.Caller, req *leapmuxv1.OpenAgentRequest, provider leapmuxv1.AgentProvider, pin *pinnedLocation) (agentDirectories, error) {
	var roots agentDirectories
	launch := req.GetLaunch()
	if launch.GetScratch() {
		return agentDirectories{AdditionalDirs: []string{}}, nil
	}
	var err error
	if pin != nil && launch.GetGitSetup().GetUseWorktree() == nil {
		roots.WorkingDir = pin.Path
	} else {
		roots.WorkingDir, err = svc.openGitWorkingDir(launch.GetWorkingDir(), launch.GetGitSetup(), caller)
	}
	if err != nil {
		return roots, err
	}
	if len(launch.GetAdditionalDirs()) > 0 {
		if strings.TrimSpace(launch.GetWorkingDir()) == "" {
			return roots, errors.New("choose a primary directory first")
		}
		reg, _ := svc.Agents.Registry().Registration(provider)
		kind := agent.SessionInitFresh
		if req.GetResumeSessionId() != "" {
			kind = agent.SessionInitResume
		}
		if req.GetForkSource() != nil {
			kind = agent.SessionInitFork
		}
		if err := reg.Directories.Validate(kind, launch.GetAdditionalDirs()); err != nil {
			return roots, err
		}
	}
	guards := &directoryGuards{}
	defer func() { guards.close() }()
	explicitPrimary := launch.GetGitSetup().GetUseWorktree() == nil && pin == nil && launch.GetWorkingDir() != ""
	roots.AdditionalDirs = []string{}
	if explicitPrimary || len(launch.GetAdditionalDirs()) > 0 {
		primary, err := guards.captureLaunchDirectory(roots.WorkingDir)
		if err != nil {
			return roots, err
		}
		roots.Selection.Primary = &primary
		if len(launch.GetAdditionalDirs()) > 0 {
			roots.WorkingDir = primary.Path
			roots.Selection.Additional, err = guards.validateAdditionalDirs(primary, launch.GetAdditionalDirs())
			if err != nil {
				return roots, err
			}
			for _, selected := range roots.Selection.Additional {
				roots.AdditionalDirs = append(roots.AdditionalDirs, selected.Path)
			}
		}
	}
	if scratchID, selected, isRoot, inScratch := svc.scratchFolderOf(roots.WorkingDir); inScratch {
		if scratchID == "" {
			return roots, errors.New("the selected Scratch folder was replaced")
		}
		roots.WorkingDir = selected
		roots.ScratchID = scratchID
		if isRoot && (launch.GetGitSetup() != nil || len(launch.GetAdditionalDirs()) > 0) {
			return roots, errors.New("a retained Scratch folder cannot use Git setup or additional directories")
		}
		scratchGuards, err := svc.guardScratchFolder(ctx, caller.UserID, roots.ScratchID, selected)
		if err != nil {
			return roots, err
		}
		if err := scratchGuards.add(roots.AdditionalDirs...); err != nil {
			scratchGuards.close()
			return roots, err
		}
		roots.guards = scratchGuards
		return roots, nil
	}
	roots.guards = guards
	guards = nil
	return roots, nil
}

func (svc *Service) guardSavedAgentDestination(ctx context.Context, owner userid.UserID, row db.Agent) (*directoryGuards, error) {
	if row.ScratchID != "" {
		guards, err := svc.guardScratchFolder(ctx, owner, row.ScratchID, row.WorkingDir)
		if err != nil {
			return nil, err
		}
		extras, err := decodeAdditionalDirs(row.AdditionalDirs)
		if err != nil {
			guards.close()
			return nil, err
		}
		if err := guards.add(extras...); err != nil {
			guards.close()
			return nil, err
		}
		return guards, nil
	}
	extras, err := decodeAdditionalDirs(row.AdditionalDirs)
	if err != nil {
		return nil, err
	}
	guards, err := svc.guardTabWorktreeForRestart(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, row.ID, row.WorkingDir)
	if err != nil {
		return nil, err
	}
	if err := guards.add(extras...); err != nil {
		guards.close()
		return nil, err
	}
	return guards, nil
}

func (svc *Service) verifyAgentDirectories(ctx context.Context, roots agentDirectories) error {
	if roots.ScratchID != "" {
		if err := svc.verifyScratchFolder(ctx, svc.RegisteredBy(), roots.ScratchID, roots.WorkingDir); err != nil {
			return err
		}
		if len(roots.AdditionalDirs) == 0 {
			return nil
		}
	}
	if len(roots.AdditionalDirs) == 0 {
		_, err := canonicalGitDirectory(roots.WorkingDir)
		return err
	}
	primary, err := captureLaunchDirectory(roots.WorkingDir)
	if err != nil {
		return err
	}
	selected, err := validateAdditionalDirs(primary, roots.AdditionalDirs)
	if err != nil {
		return err
	}
	for i, dir := range selected {
		if dir.Path != roots.AdditionalDirs[i] {
			return errors.New("an additional agent directory changed")
		}
	}
	return nil
}

func (svc *Service) launchOptionsForAgent(row db.Agent, roots agentDirectories) agent.Options {
	opts := svc.baseAgentOptions(row.ID, roots.WorkingDir, row.AgentProvider)
	opts.AdditionalDirs = slices.Clone(roots.AdditionalDirs)
	opts.ScratchID = roots.ScratchID
	return opts
}
