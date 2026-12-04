package developertools

import (
	"path/filepath"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const unknownPATHPrecedence = "Setup cannot establish interactive PATH precedence without loading your shell settings. Check which command your shell uses after installation."

type accountSearchPath struct {
	directories     []string
	discovery       []string
	extensions      []string
	precedenceKnown bool
}

func (h *Host) searchPath(account Account) accountSearchPath {
	runtimeDir := tabDirectory(h.config.Getenv)
	launcher := commandSearchPath(h.config.Getenv, runtimeDir)
	if !h.nativeEnvironment {
		return accountSearchPath{
			directories: launcher, discovery: launcher, precedenceKnown: true,
			extensions: commandPathExtensions(h.config.Getenv("PATHEXT")),
		}
	}
	return platformAccountSearchPath(account, launcher, runtimeDir)
}

func (s *inventory) updateCommandEligibility() {
	for _, directory := range s.directories {
		if !directory.onPath {
			continue
		}
		blocked := 0
		for _, row := range s.reply.Resources {
			if row.GetKey().GetCliDirectory() == directory.kind && row.State == pb.SetupState_SETUP_STATE_SHADOWED {
				blocked++
			}
		}
		if blocked != 2 {
			continue
		}
		for _, option := range s.reply.Options {
			if option.GetKey().GetCliDirectory() == directory.kind && option.Applicable {
				option.Applicable = false
				option.SelectedByDefault = false
				option.Reason = "Other executables take precedence for both commands."
			}
		}
	}
}

func (s *inventory) commandShadowsDestination(winner, proposed, spelling string) bool {
	if !s.path.precedenceKnown || winner == "" || proposed == "" || sameCommandEntry(winner, proposed) {
		return false
	}
	destination := filepath.Dir(proposed)
	if !slices.ContainsFunc(s.directories, func(dir commandDirectory) bool {
		return dir.onPath && sameDirectory(dir.path, destination)
	}) {
		return false
	}
	// Use the same lookup for observed and projected commands. In Windows,
	// an earlier extension can win within the destination directory.
	projected := s.path.winningCommand(spelling, s.path.directories, func(path string) bool {
		return sameCommandEntry(path, proposed)
	})
	return sameCommandEntry(winner, projected)
}
