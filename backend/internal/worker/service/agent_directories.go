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

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
	"google.golang.org/protobuf/proto"
)

const maxAdditionalDirs = 32

type agentDirectories struct {
	WorkingDir     string
	AdditionalDirs []string
	ScratchID      string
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

func validateAdditionalDirs(primary string, dirs []string) ([]string, error) {
	if len(dirs) > maxAdditionalDirs {
		return nil, fmt.Errorf("choose at most %d additional directories", maxAdditionalDirs)
	}
	if len(dirs) == 0 {
		return []string{}, nil
	}
	if strings.TrimSpace(primary) == "" {
		return nil, errors.New("additional directories require a primary directory")
	}
	primaryInfo, err := os.Stat(primary)
	if err != nil {
		return nil, err
	}
	if !primaryInfo.IsDir() {
		return nil, errors.New("the primary path is not a directory")
	}
	seen := []os.FileInfo{primaryInfo}
	paths := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		literal, err := validate.ResolveLiteralPath(dir, "")
		if err != nil {
			return nil, err
		}
		canonical, err := canonicalGitDirectory(literal)
		if err != nil {
			return nil, err
		}
		f, err := os.Open(canonical)
		if err != nil {
			return nil, err
		}
		info, err := f.Stat()
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		for i, prior := range seen {
			other := primary
			if i > 0 {
				other = paths[i-1]
			}
			if pathutil.SamePath(canonical, other) || os.SameFile(info, prior) {
				return nil, fmt.Errorf("directory selected more than once: %s", dir)
			}
		}
		seen = append(seen, info)
		paths = append(paths, canonical)
	}
	return paths, nil
}

func (dirs agentDirectories) checkPlannedPrimary() error {
	for _, path := range dirs.AdditionalDirs {
		current, err := canonicalGitDirectory(path)
		if err != nil {
			return err
		}
		if !pathutil.SamePath(current, path) || pathutil.SamePath(current, dirs.WorkingDir) {
			return errors.New("the selected agent directories changed or overlap the planned working directory")
		}
	}
	return nil
}

func (svc *Service) resolveAgentDirectories(ctx context.Context, caller channel.Caller, req *leapmuxv1.OpenAgentRequest, pin *pinnedLocation) (agentDirectories, error) {
	var roots agentDirectories
	if req.Scratch {
		return agentDirectories{AdditionalDirs: []string{}}, nil
	}
	if proto.Size(req) > channelwire.ResolveMaxMessageSize(svc.MaxMessageSize) {
		return roots, errors.New("the launch request exceeds the Worker message size limit")
	}
	var err error
	if pin != nil && req.GetGitSetup().GetUseWorktree() == nil {
		roots.WorkingDir = pin.Path
	} else if len(req.AdditionalDirs) > 0 && req.GetGitSetup().GetUseWorktree() == nil {
		roots.WorkingDir, err = validate.ResolveLiteralPath(req.WorkingDir, svc.HomeDir)
	} else {
		roots.WorkingDir, err = svc.openGitWorkingDir(req.WorkingDir, req.GitSetup, caller)
	}
	if err != nil {
		return roots, err
	}
	if len(req.AdditionalDirs) > 0 {
		if strings.TrimSpace(req.WorkingDir) == "" {
			return roots, errors.New("choose a primary directory first")
		}
		reg, _ := svc.Agents.Registry().Registration(agent.ProviderOrDefault(req.AgentProvider))
		kind := agent.SessionInitFresh
		if req.GetResumeSessionId() != "" {
			kind = agent.SessionInitResume
		}
		if req.GetForkSource() != nil {
			kind = agent.SessionInitFork
		}
		if err := reg.Directories.Validate(kind, req.AdditionalDirs); err != nil {
			return roots, err
		}
		roots.WorkingDir, err = canonicalGitDirectory(roots.WorkingDir)
		if err != nil {
			return roots, err
		}
	}
	roots.AdditionalDirs, err = validateAdditionalDirs(roots.WorkingDir, req.AdditionalDirs)
	if err != nil {
		return roots, err
	}
	if roots.WorkingDir != "" && svc.DataDir != "" {
		base := filepath.Join(pathutil.Canonicalize(svc.DataDir), "scratch")
		selected := pathutil.Canonicalize(roots.WorkingDir)
		if pathutil.SamePath(filepath.Dir(selected), base) || pathutil.SamePath(filepath.Dir(roots.WorkingDir), base) || pathutil.SamePath(filepath.Dir(roots.WorkingDir), filepath.Join(svc.DataDir, "scratch")) {
			if !pathutil.SamePath(filepath.Dir(selected), base) {
				return roots, errors.New("the selected Scratch folder was replaced")
			}
			roots.WorkingDir = selected
			roots.ScratchID = filepath.Base(selected)
			if req.GitSetup != nil || len(req.AdditionalDirs) > 0 {
				return roots, errors.New("a retained Scratch folder cannot use Git setup or additional directories")
			}
			err = svc.verifyScratchFolder(ctx, caller.UserID, roots.ScratchID, selected)
		}
	}
	return roots, err
}

func (svc *Service) verifyAgentDirectories(ctx context.Context, roots agentDirectories) error {
	if roots.ScratchID != "" {
		return svc.verifyScratchFolder(ctx, svc.RegisteredBy(), roots.ScratchID, roots.WorkingDir)
	}
	if _, err := canonicalGitDirectory(roots.WorkingDir); err != nil {
		return err
	}
	paths, err := validateAdditionalDirs(roots.WorkingDir, roots.AdditionalDirs)
	if err != nil {
		return err
	}
	if !slices.Equal(paths, roots.AdditionalDirs) {
		return errors.New("an additional agent directory changed")
	}
	return nil
}

func (svc *Service) launchOptionsForAgent(row db.Agent, roots agentDirectories) agent.Options {
	opts := svc.baseAgentOptions(row.ID, roots.WorkingDir, row.AgentProvider)
	opts.AdditionalDirs = slices.Clone(roots.AdditionalDirs)
	opts.ScratchID = roots.ScratchID
	return opts
}
